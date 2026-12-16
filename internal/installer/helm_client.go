// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/release"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// maxReleaseHistory caps how many revisions Helm keeps per release. The Helm
// SDK defaults to 0 (unlimited), unlike the CLI which defaults to 10. Every
// upgrade stores the full chart in a Secret, so an uncapped release grows
// without bound and eventually makes listing releases too large to transfer.
const maxReleaseHistory = 10

// ReleaseInfo holds the details of an existing Helm release that the rest of
// the application cares about — completely decoupled from the Helm SDK types.
type ReleaseInfo struct {
	Name             string
	ChartName        string // name from the installed chart metadata
	InstalledVersion string // chart version recorded by Helm
	Failed           bool
	Pending          bool
}

// ChartConfig describes *what* to install/upgrade and *where*.
type ChartConfig struct {
	ReleaseName     string
	ChartName       string
	RepoURL         string
	Namespace       string
	Version         string // "" means latest
	Values          map[string]interface{}
	CreateNamespace bool
	WaitStrategy    kube.WaitStrategy // "" defaults to kube.StatusWatcherStrategy
	Timeout         time.Duration     // zero uses the default Helm timeout
	// ClientSideApply patches chart changes without requiring server-side field ownership.
	ClientSideApply bool

	PostRender ManifestPostRenderer
}

// ManifestPostRenderer updates rendered chart manifests before Helm applies them.
type ManifestPostRenderer func(*bytes.Buffer) (*bytes.Buffer, error)

// Run implements Helm's post-renderer interface.
func (f ManifestPostRenderer) Run(manifests *bytes.Buffer) (*bytes.Buffer, error) {
	return f(manifests)
}

// InstallChartOptions controls how Helm creates the release.
type InstallChartOptions struct {
	ForceConflicts bool
}

// UpgradeChartOptions controls how Helm updates an existing release.
type UpgradeChartOptions struct {
	InstallIfNotExist bool
	ForceConflicts    bool
	TakeOwnership     bool
}

// HelmClient is the seam that makes the Helm SDK mockable.
// Every method receives only plain Go types so that test doubles never need to
// import any helm.sh package.
//
//mockery:generate: true
type HelmClient interface {
	// FindRelease returns info about an existing release, or nil if none exists.
	FindRelease(namespace, releaseName string) (*ReleaseInfo, error)

	// InstallChart performs a fresh Helm install and returns an error on failure.
	InstallChart(ctx context.Context, cfg ChartConfig, opts InstallChartOptions) error

	// UpgradeChart upgrades an existing Helm release and returns an error on failure.
	UpgradeChart(ctx context.Context, cfg ChartConfig, opts UpgradeChartOptions) error

	// WaitForResources waits for named resources using Helm's status watcher.
	WaitForResources(ctx context.Context, apiVersion, kind string, names []string, timeout time.Duration) error

	// ConfigureRegistryCA adds a PEM certificate authority for login and chart downloads.
	ConfigureRegistryCA(caPEM []byte) error

	// LoginRegistry authenticates against an OCI registry for private chart pulls.
	LoginRegistry(ctx context.Context, host, username, password string) error
}

// ---------------------------------------------------------------------------
// Concrete implementation backed by the Helm Go SDK v4
// ---------------------------------------------------------------------------

type helmClient struct {
	defaultNamespace string
	driver           string
	restConfig       *rest.Config
	registryClient   *registry.Client
}

// NewHelmClient uses the default Kubernetes configuration.
func NewHelmClient(namespace string) (HelmClient, error) {
	return &helmClient{
		defaultNamespace: namespace,
		driver:           os.Getenv("HELM_DRIVER"),
	}, nil
}

// NewHelmClientWithRESTConfig uses an explicit Kubernetes connection.
func NewHelmClientWithRESTConfig(namespace string, restConfig *rest.Config) (HelmClient, error) {
	h, err := newHelmClientWithRESTConfig(namespace, restConfig)
	if err != nil {
		return nil, err
	}

	return h, nil
}

func newHelmClientWithRESTConfig(namespace string, restConfig *rest.Config) (*helmClient, error) {
	if restConfig == nil {
		return nil, fmt.Errorf("rest config is required")
	}

	return &helmClient{
		defaultNamespace: namespace,
		driver:           os.Getenv("HELM_DRIVER"),
		restConfig:       rest.CopyConfig(restConfig),
	}, nil
}

// ConfigureRegistryCA configures registry trust independently of authentication.
func (h *helmClient) ConfigureRegistryCA(caPEM []byte) error {
	roots, err := x509.SystemCertPool()
	if err != nil {
		return fmt.Errorf("loading system certificate authorities: %w", err)
	}

	if !roots.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("registry certificate authority contains no valid PEM certificates")
	}

	transport := registry.NewTransport(false)
	base := http.DefaultTransport.(*http.Transport).Clone()

	tlsConfig := base.TLSClientConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{}
	} else {
		tlsConfig = tlsConfig.Clone()
	}

	tlsConfig.RootCAs = roots
	tlsConfig.MinVersion = tls.VersionTLS12
	base.TLSClientConfig = tlsConfig
	transport.Base = base

	client, err := registry.NewClient(registry.ClientOptHTTPClient(&http.Client{Transport: transport}))
	if err != nil {
		return fmt.Errorf("creating trusted registry client: %w", err)
	}

	h.registryClient = client

	return nil
}

// LoginRegistry reuses the configured registry client so private CA trust survives login.
// Helm's registry login does not accept a context.
func (h *helmClient) LoginRegistry(_ context.Context, host, username, password string) error {
	if h.registryClient == nil {
		client, err := registry.NewClient()
		if err != nil {
			return fmt.Errorf("creating registry client: %w", err)
		}

		h.registryClient = client
	}

	if err := h.registryClient.Login(host, registry.LoginOptBasicAuth(username, password)); err != nil {
		return fmt.Errorf("registry login to %q failed: %w", host, err)
	}

	return nil
}

// helmEnv holds the per-call Helm action configuration and CLI settings.
// Both are scoped to the same namespace so that the RESTClientGetter, Helm
// storage driver, and LocateChart all operate in the intended namespace.
type helmEnv struct {
	actionConfig *action.Configuration
	settings     *cli.EnvSettings
}

func (h *helmClient) newHelmEnv(namespace string) (*helmEnv, error) {
	if namespace == "" {
		namespace = h.defaultNamespace
	}

	if namespace == "" {
		return nil, fmt.Errorf("helm namespace is required")
	}

	// Create per-call settings so the RESTClientGetter uses the correct
	// namespace for Kubernetes operations (resource deployment), not just
	// Helm storage. Without this, resources land in the kubeconfig context's
	// default namespace instead of the requested one.
	settings := cli.New()
	settings.SetNamespace(namespace)

	restClientGetter := settings.RESTClientGetter()
	if h.restConfig != nil {
		restClientGetter = newRESTConfigGetter(h.restConfig, namespace)
	}

	actionConfig := new(action.Configuration)
	if err := actionConfig.Init(
		restClientGetter,
		namespace,
		h.driver,
	); err != nil {
		return nil, fmt.Errorf("helm action config init failed: %w", err)
	}

	if h.registryClient != nil {
		// Reuse the registry client that was authenticated during LoginRegistry.
		actionConfig.RegistryClient = h.registryClient
	} else {
		registryClient, err := registry.NewClient()
		if err != nil {
			return nil, fmt.Errorf("helm registry client init failed: %w", err)
		}

		actionConfig.RegistryClient = registryClient
	}

	return &helmEnv{actionConfig: actionConfig, settings: settings}, nil
}

type restConfigGetter struct {
	config    *rest.Config
	namespace string
}

// restConfigGetter adapts an in-memory rest.Config to Helm's expected
// RESTClientGetter interface. Helm cannot use rest.Config directly because the
// SDK also asks the getter for discovery, REST mapping, and namespace
// resolution while installing/upgrading resources. Providing those wrappers
// lets callers reuse a parsed kubeconfig without writing it to disk just so
// Helm's default EnvSettings can read it back.
func newRESTConfigGetter(config *rest.Config, namespace string) *restConfigGetter {
	return &restConfigGetter{
		config:    rest.CopyConfig(config),
		namespace: namespace,
	}
}

func (g *restConfigGetter) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(g.config), nil
}

func (g *restConfigGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	clientset, err := kubernetes.NewForConfig(rest.CopyConfig(g.config))
	if err != nil {
		return nil, fmt.Errorf("create discovery client: %w", err)
	}

	return memory.NewMemCacheClient(clientset.Discovery()), nil
}

func (g *restConfigGetter) ToRESTMapper() (meta.RESTMapper, error) {
	discoveryClient, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}

	return restmapper.NewDeferredDiscoveryRESTMapper(discoveryClient), nil
}

func (g *restConfigGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	config := clientcmdapi.NewConfig()
	config.CurrentContext = "in-memory"
	config.Contexts[config.CurrentContext] = &clientcmdapi.Context{
		Cluster:   "in-memory",
		AuthInfo:  "in-memory",
		Namespace: g.namespace,
	}
	config.Clusters["in-memory"] = &clientcmdapi.Cluster{Server: g.config.Host}
	config.AuthInfos["in-memory"] = &clientcmdapi.AuthInfo{}

	return clientcmd.NewDefaultClientConfig(*config, &clientcmd.ConfigOverrides{})
}

func waitStrategy(s kube.WaitStrategy) kube.WaitStrategy {
	if s == "" {
		return kube.StatusWatcherStrategy
	}

	return s
}

func chartTimeout(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}

	return 5 * time.Minute
}

func (h *helmClient) FindRelease(namespace, releaseName string) (*ReleaseInfo, error) {
	return h.findRelease(namespace, releaseName, false)
}

// FindHelmReleaseIncludingPending checks for a release even during an install or upgrade.
func FindHelmReleaseIncludingPending(restConfig *rest.Config, namespace, releaseName string) (*ReleaseInfo, error) {
	h, err := newHelmClientWithRESTConfig(namespace, restConfig)
	if err != nil {
		return nil, err
	}

	return h.findRelease(namespace, releaseName, true)
}

func (h *helmClient) findRelease(namespace, releaseName string, includePending bool) (*ReleaseInfo, error) {
	env, err := h.newHelmEnv(namespace)
	if err != nil {
		return nil, err
	}

	listClient := action.NewList(env.actionConfig)
	listClient.Filter = "^" + releaseName + "$"
	listClient.Deployed = true
	// Also include failed releases in the search, since a failed release with the same name would block installation of a new release with that name.
	// We want to detect that case and be able to update the failed release.
	listClient.Failed = true
	listClient.Pending = includePending
	listClient.SetStateMask()

	releases, err := listClient.Run()
	if err != nil {
		return nil, fmt.Errorf("list releases failed: %w", err)
	}

	for _, r := range releases {
		acc, err := release.NewAccessor(r)
		if err != nil {
			continue
		}

		if acc.Name() != releaseName {
			continue
		}

		chartAcc, err := chart.NewAccessor(acc.Chart())
		if err != nil {
			return nil, fmt.Errorf("failed to access chart metadata: %w", err)
		}

		metadata := chartAcc.MetadataAsMap()
		chartName, _ := metadata["Name"].(string)
		version, _ := metadata["Version"].(string)
		status := releasecommon.Status(acc.Status())

		return &ReleaseInfo{
			Name:             acc.Name(),
			ChartName:        chartName,
			InstalledVersion: version,
			Failed:           status == releasecommon.StatusFailed,
			Pending:          status.IsPending(),
		}, nil
	}

	return nil, nil // no release found
}

func (h *helmClient) InstallChart(ctx context.Context, cfg ChartConfig, opts InstallChartOptions) error {
	env, err := h.newHelmEnv(cfg.Namespace)
	if err != nil {
		return err
	}

	installClient := action.NewInstall(env.actionConfig)
	installClient.ReleaseName = cfg.ReleaseName
	installClient.Namespace = cfg.Namespace
	installClient.CreateNamespace = cfg.CreateNamespace
	installClient.DryRunStrategy = "none"
	installClient.WaitStrategy = waitStrategy(cfg.WaitStrategy)
	installClient.Version = cfg.Version
	installClient.RepoURL = cfg.RepoURL

	installClient.Timeout = chartTimeout(cfg.Timeout)
	installClient.ForceConflicts = opts.ForceConflicts
	installClient.ServerSideApply = !cfg.ClientSideApply

	if cfg.PostRender != nil {
		installClient.PostRenderer = cfg.PostRender
	}

	chartPath, err := installClient.LocateChart(cfg.ChartName, env.settings)
	if err != nil {
		return fmt.Errorf("LocateChart failed: %w", err)
	}

	chartRequested, err := loader.Load(chartPath)
	if err != nil {
		return fmt.Errorf("load chart failed: %w", err)
	}

	_, err = installClient.RunWithContext(ctx, chartRequested, cfg.Values)
	if err != nil {
		return fmt.Errorf("install failed: %w", err)
	}

	return nil
}

func (h *helmClient) UpgradeChart(ctx context.Context, cfg ChartConfig, opts UpgradeChartOptions) error {
	if opts.InstallIfNotExist {
		rel, err := h.FindRelease(cfg.Namespace, cfg.ReleaseName)
		if err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
			return err
		}

		if rel == nil {
			return h.InstallChart(ctx, cfg, InstallChartOptions{ForceConflicts: opts.ForceConflicts})
		}
	}

	env, err := h.newHelmEnv(cfg.Namespace)
	if err != nil {
		return err
	}

	upgradeClient := action.NewUpgrade(env.actionConfig)
	upgradeClient.Namespace = cfg.Namespace
	upgradeClient.WaitStrategy = waitStrategy(cfg.WaitStrategy)
	upgradeClient.Version = cfg.Version
	upgradeClient.RepoURL = cfg.RepoURL

	upgradeClient.Timeout = chartTimeout(cfg.Timeout)
	upgradeClient.MaxHistory = maxReleaseHistory
	upgradeClient.ForceConflicts = opts.ForceConflicts
	upgradeClient.TakeOwnership = opts.TakeOwnership

	if cfg.PostRender != nil {
		upgradeClient.PostRenderer = cfg.PostRender
	}

	if cfg.ClientSideApply {
		upgradeClient.ServerSideApply = "false"
	}

	chartPath, err := upgradeClient.LocateChart(cfg.ChartName, env.settings)
	if err != nil {
		return fmt.Errorf("LocateChart failed: %w", err)
	}

	chartRequested, err := loader.Load(chartPath)
	if err != nil {
		return fmt.Errorf("load chart failed: %w", err)
	}

	_, err = upgradeClient.RunWithContext(ctx, cfg.ReleaseName, chartRequested, cfg.Values)
	if err != nil {
		return fmt.Errorf("upgrade failed: %w", err)
	}

	return nil
}

// WaitForResources delegates existence, readiness, retries, and timeout handling
// to Helm's watcher. Resources may be created asynchronously by another controller.
func (h *helmClient) WaitForResources(ctx context.Context, apiVersion, kind string, names []string, timeout time.Duration) error {
	items := make([]map[string]any, 0, len(names))
	for _, name := range names {
		items = append(items, map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": name}})
	}

	manifest, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
	if err != nil {
		return fmt.Errorf("encoding resources to wait for: %w", err)
	}

	settings := cli.New()
	settings.SetNamespace(h.defaultNamespace)

	getter := settings.RESTClientGetter()
	if h.restConfig != nil {
		getter = newRESTConfigGetter(h.restConfig, h.defaultNamespace)
	}

	kubeClient := kube.New(getter)

	resources, err := kubeClient.Build(bytes.NewReader(manifest), false)
	if err != nil {
		return fmt.Errorf("building resources to wait for: %w", err)
	}

	waiter, err := kubeClient.GetWaiterWithOptions(kube.StatusWatcherStrategy, kube.WithWaitContext(ctx))
	if err != nil {
		return fmt.Errorf("initializing Helm resource waiter: %w", err)
	}

	if err := waiter.Wait(resources, timeout); err != nil {
		return fmt.Errorf("waiting for %s resources %v: %w", kind, names, err)
	}

	return nil
}
