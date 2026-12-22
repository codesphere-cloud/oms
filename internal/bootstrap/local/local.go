// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/installer/vault/sops"
	"github.com/codesphere-cloud/oms/internal/util"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	codesphereSystemNamespace = "codesphere-system"
	codesphereNamespace       = "codesphere"
	// StorageEngineRookCeph uses Rook Ceph for local bootstrap storage.
	StorageEngineRookCeph = files.StorageRookCeph
	// StorageEngineLocal uses PVC-backed local storage.
	StorageEngineLocal    = files.StorageLocal
	localStorageClassName = files.LocalStorageClass
)

type retryableWaitError struct {
	err error
}

func (e *retryableWaitError) Error() string {
	return e.err.Error()
}

func (e *retryableWaitError) Unwrap() error {
	return e.err
}

func isRetryableWaitError(err error) bool {
	var target *retryableWaitError
	return errors.As(err, &target)
}

// Bootstrapper installs Codesphere and its prerequisites into a local Kubernetes cluster.
type Bootstrapper struct {
	ctx        context.Context
	stlog      *bootstrap.StepLogger
	kubeClient client.Client
	restConfig *rest.Config
	fw         util.FileIO
	icg        installer.InstallConfigManager
	Verbose    bool
	// Environment
	Env *CodesphereEnvironment
	// cephCredentials holds the Ceph auth credentials read after setup.
	cephCredentials *CephCredentials
	// ageRecipient is the age public key used for SOPS vault encryption.
	ageRecipient string
	// ageKeyPath is the filesystem path to the age private key file.
	ageKeyPath string
	// envAgeKeyFile is the key file materialized from SOPS_AGE_KEY; removed when Bootstrap returns.
	envAgeKeyFile string
	// helmClient installs prerequisite operators before the dependencies phase.
	helmClient         installer.HelmClient
	installerBundleDir string
	installerBOM       *bom.Config
}

// CodesphereEnvironment holds the options and state of a local Codesphere installation.
type CodesphereEnvironment struct {
	BaseDomain    string   `json:"base_domain"`
	InternalFlags []string `json:"internal"`
	PreviewFlags  []string `json:"preview"`
	FeatureFlags  []string `json:"feature_flags"`
	Profile       string   `json:"profile"`
	StorageEngine string   `json:"storage_engine"`
	// Installer
	InstallVersion string `json:"install_version"`
	InstallHash    string `json:"install_hash"`
	InstallLocal   string `json:"install_local"`
	// Registry
	RegistryURL      string `json:"-"`
	RegistryUser     string `json:"-"`
	RegistryPassword string `json:"-"`
	// Config
	InstallDir           string              `json:"-"`
	ExistingConfigUsed   bool                `json:"-"`
	InstallConfigPath    string              `json:"-"`
	SecretsFilePath      string              `json:"-"`
	AgeKey               string              `json:"-"`
	InstallConfig        *files.RootConfig   `json:"-"`
	Vault                *files.InstallVault `json:"-"`
	K0s                  bool                `json:"-"`
	CodesphereViaArgoCD  bool                `json:"-"`
	MergedGateway        bool                `json:"-"`
	ExposeShared         bool                `json:"-"`
	PodCIDR              string              `json:"pod_cidr"`
	ServiceCIDR          string              `json:"service_cidr"`
	CephDeviceFilter     string              `json:"-"`
	CephDevicePathFilter string              `json:"-"`

	StorageEngineExplicit bool `json:"-"`
}

// NewBootstrapper creates a bootstrapper for a local Codesphere cluster.
func NewBootstrapper(ctx context.Context, stlog *bootstrap.StepLogger, kubeClient client.Client, restConfig *rest.Config, fw util.FileIO, icg installer.InstallConfigManager, helmClient installer.HelmClient, env *CodesphereEnvironment, verbose bool) *Bootstrapper {
	return &Bootstrapper{
		ctx:        ctx,
		stlog:      stlog,
		kubeClient: kubeClient,
		restConfig: restConfig,
		fw:         fw,
		icg:        icg,
		helmClient: helmClient,
		Env:        env,
		Verbose:    verbose,
	}
}

// Bootstrap prepares the local cluster and runs the Codesphere installer against it.
func (b *Bootstrapper) Bootstrap() (err error) {
	defer func() { err = errors.Join(err, b.removeEnvAgeKeyFile()) }()

	err = b.stlog.Step("Ensure install config", b.EnsureInstallConfig)
	if err != nil {
		return fmt.Errorf("failed to ensure install config: %w", err)
	}

	err = b.stlog.Step("Prepare installer bundle", b.PrepareInstaller)
	if err != nil {
		return fmt.Errorf("failed to prepare installer bundle: %w", err)
	}

	err = b.stlog.Step("Ensure secrets", b.EnsureSecrets)
	if err != nil {
		return fmt.Errorf("failed to ensure secrets: %w", err)
	}

	err = b.stlog.Step("Resolve age encryption key", b.ResolveAgeKey)
	if err != nil {
		return fmt.Errorf("failed to resolve age encryption key: %w", err)
	}

	err = b.stlog.Step("Ensure namespaces", b.EnsureNamespaces)
	if err != nil {
		return fmt.Errorf("failed to ensure namespaces: %w", err)
	}

	if b.Env.StorageEngine == StorageEngineLocal {
		err = b.stlog.Step("Install local CSI provisioner", b.InstallLocalCSIProvisioner)
		if err != nil {
			return fmt.Errorf("failed to install local CSI provisioner: %w", err)
		}
	} else {
		err = b.stlog.Step("Install Rook and test Ceph cluster", func() error {
			err := b.stlog.Substep("Install Rook operator", b.InstallRookHelmChart)
			if err != nil {
				return fmt.Errorf("failed to install Rook operator: %w", err)
			}

			err = b.stlog.Substep("Deploy test Ceph cluster (single OSD)", b.DeployTestCephCluster)
			if err != nil {
				return fmt.Errorf("failed to deploy test Ceph cluster: %w", err)
			}

			err = b.stlog.Substep("Create CephBlockPool and StorageClass", b.DeployCephBlockPoolAndStorageClass)
			if err != nil {
				return fmt.Errorf("failed to create CephBlockPool and StorageClass: %w", err)
			}

			err = b.stlog.Substep("Deploy CephFS filesystem", b.DeployCephFilesystem)
			if err != nil {
				return fmt.Errorf("failed to deploy CephFS filesystem: %w", err)
			}

			err = b.stlog.Substep("Create CephFS SubVolumeGroup", b.DeployCephFilesystemSubVolumeGroup)
			if err != nil {
				return fmt.Errorf("failed to create CephFS SubVolumeGroup: %w", err)
			}

			err = b.stlog.Substep("Bootstrap RGW gateway", b.DeployRGWGateway)
			if err != nil {
				return fmt.Errorf("failed to bootstrap RGW gateway: %w", err)
			}

			err = b.stlog.Substep("Ensure Ceph users", func() error {
				creds, err := b.EnsureCephUsers()
				if err != nil {
					return err
				}

				b.cephCredentials = creds

				return nil
			})
			if err != nil {
				return fmt.Errorf("failed to ensure Ceph users: %w", err)
			}

			err = b.stlog.Substep("Create Ceph admin credential secrets", b.CreateCephAdminSecrets)
			if err != nil {
				return fmt.Errorf("failed to create Ceph admin credential secrets: %w", err)
			}

			err = b.stlog.Substep("Sync ceph-mon-endpoints ConfigMap", b.SyncCephMonEndpoints)
			if err != nil {
				return fmt.Errorf("failed to sync ceph-mon-endpoints ConfigMap: %w", err)
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to install Rook and deploy test Ceph cluster: %w", err)
		}
	}

	err = b.stlog.Step("Update install config", b.UpdateInstallConfig)
	if err != nil {
		return fmt.Errorf("failed to update install config: %w", err)
	}

	err = b.stlog.Step("Run Codesphere installer", b.RunInstallCodesphereCommand)
	if err != nil {
		return fmt.Errorf("failed to run Codesphere installer: %w", err)
	}

	if b.Env.ExposeShared {
		if err := b.stlog.Step("Expose shared edge gateway", b.ExposeSharedGateway); err != nil {
			return fmt.Errorf("failed to expose shared edge gateway: %w", err)
		}
	}

	return nil
}

func (b *Bootstrapper) storageClassName() string {
	if b.Env.StorageEngine == StorageEngineLocal {
		return files.LocalBlockStorageClass
	}

	return cephStorageClassName
}

// EnsureNamespaces creates the Codesphere system, Codesphere and workspaces namespaces.
func (b *Bootstrapper) EnsureNamespaces() error {
	for _, ns := range []string{codesphereSystemNamespace, codesphereNamespace, files.WorkspacesNamespace} {
		namespace := &corev1.Namespace{
			Name: ns,
		}

		// Mark the workspaces namespace as owned by the cluster-config Helm
		// release so that the chart can manage it during install/upgrade.
		if ns == files.WorkspacesNamespace {
			namespace.Labels = map[string]string{
				"app.kubernetes.io/managed-by":   "Helm",
				"meta.helm.sh/release-name":      "cluster-config",
				"meta.helm.sh/release-namespace": codesphereNamespace,
			}
			namespace.Annotations = map[string]string{
				"meta.helm.sh/release-name":      "cluster-config",
				"meta.helm.sh/release-namespace": codesphereNamespace,
			}
		}

		if err := b.kubeClient.Create(b.ctx, namespace); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("failed to create namespace %q: %w", ns, err)
		}
	}

	// Create a dummy error-page-server Service in the codesphere namespace.
	// The nginx ingress controller references this service as a default backend;
	// without it the controller pods fail to start.
	errorPageSvc := &corev1.Service{
		Name:      "error-page-server",
		Namespace: codesphereNamespace,
		Labels: map[string]string{
			"app.kubernetes.io/managed-by":   "Helm",
			"meta.helm.sh/release-name":      "codesphere",
			"meta.helm.sh/release-namespace": codesphereNamespace,
		},
		Annotations: map[string]string{
			"meta.helm.sh/release-name":      "codesphere",
			"meta.helm.sh/release-namespace": codesphereNamespace,
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Ports: []corev1.ServicePort{{
				Name: "web",
				Port: 8083,
			}},
			Selector: map[string]string{"app": "error-page-server"},
		},
	}
	if err := b.kubeClient.Create(b.ctx, errorPageSvc); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("failed to create dummy error-page-server service: %w", err)
	}

	return nil
}

// CreateCephAdminSecrets creates the ceph-admin-credentials Secret in the
// codesphere and workspaces namespaces containing the CephFS admin credentials.
func (b *Bootstrapper) CreateCephAdminSecrets() error {
	if b.cephCredentials == nil {
		return fmt.Errorf("ceph credentials have not been read yet")
	}

	for _, ns := range []string{codesphereNamespace, files.WorkspacesNamespace} {
		secret := &corev1.Secret{
			Name:      "ceph-admin-credentials",
			Namespace: ns,
		}

		_, err := controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, secret, func() error {
			secret.Type = corev1.SecretTypeOpaque
			secret.StringData = map[string]string{
				"ceph-username": b.cephCredentials.CephfsAdmin.Entity,
				"ceph-secret":   b.cephCredentials.CephfsAdmin.Key,
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to create or update ceph-admin-credentials secret in namespace %q: %w", ns, err)
		}
	}

	return nil
}

// SyncCephMonEndpoints copies the rook-ceph-mon-endpoints ConfigMap from the
// rook-ceph namespace into the codesphere and workspaces namespaces so that
// CSI plugins and other consumers can discover the Ceph monitor addresses.
func (b *Bootstrapper) SyncCephMonEndpoints() error {
	source := &corev1.ConfigMap{}

	key := client.ObjectKey{Namespace: "rook-ceph", Name: "rook-ceph-mon-endpoints"}
	if err := b.kubeClient.Get(b.ctx, key, source); err != nil {
		return fmt.Errorf("failed to read rook-ceph-mon-endpoints ConfigMap from rook-ceph namespace: %w", err)
	}

	for _, ns := range []string{codesphereNamespace, files.WorkspacesNamespace} {
		cm := &corev1.ConfigMap{
			Name:      "ceph-mon-endpoints",
			Namespace: ns,
		}

		_, err := controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, cm, func() error {
			cm.Data = source.Data
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to sync ceph-mon-endpoints ConfigMap to namespace %q: %w", ns, err)
		}
	}

	return nil
}

// ReadClusterCIDRs reads the pod and service CIDRs.
// If specified, uses CIDRs from the input parameters.
// Else, pod CIDR is read from the first node's spec.podCIDR.
// Service CIDR is read from the kube-apiserver pod's --service-cluster-ip-range flag.
// If that fails, it tries to extract it from a local kube-apiserver process
func (b *Bootstrapper) ReadClusterCIDRs() (podCIDR string, serviceCIDR string, err error) {
	podCIDR = b.Env.PodCIDR
	if podCIDR == "" {
		podCIDR, err = b.readPodCIDR()
		if err != nil {
			return "", "", fmt.Errorf("failed to detect pod CIDR: %w", err)
		}
	}

	serviceCIDR = b.Env.ServiceCIDR
	if serviceCIDR == "" {
		serviceCIDR, err = b.readServiceCIDRFromK8s()
		if serviceCIDR != "" {
			return podCIDR, serviceCIDR, nil
		}

		log.Printf("can't read service CIDR from cluster, trying proc filesystem next: %s", err)

		serviceCIDR, err = b.readServiceCIDRFromProc()
		if err != nil {
			err = fmt.Errorf("failed to determine service CIDR: %w", err)
		}
	}

	return
}

// readPodCIDR reads the pod CIDR from the first node.
func (b *Bootstrapper) readPodCIDR() (string, error) {
	nodeList := &corev1.NodeList{}
	if err := b.kubeClient.List(b.ctx, nodeList); err != nil {
		return "", fmt.Errorf("failed to list nodes: %w", err)
	}

	if len(nodeList.Items) == 0 {
		return "", fmt.Errorf("no nodes found in cluster")
	}

	podCIDR := nodeList.Items[0].Spec.PodCIDR
	if podCIDR == "" {
		return "", fmt.Errorf("node %q does not have a podCIDR set", nodeList.Items[0].Name)
	}

	return podCIDR, nil
}

// readServiceCIDRFromK8s reads service CIDR from the kube-apiserver pod's --service-cluster-ip-range flag.
func (b *Bootstrapper) readServiceCIDRFromK8s() (serviceCIDR string, err error) {
	nodeList := &corev1.NodeList{}
	if err := b.kubeClient.List(b.ctx, nodeList); err != nil {
		return "", fmt.Errorf("failed to list nodes: %w", err)
	}

	if len(nodeList.Items) == 0 {
		return "", fmt.Errorf("no nodes found in cluster")
	}

	apiServerPod := &corev1.Pod{}

	key := client.ObjectKey{Name: "kube-apiserver-" + nodeList.Items[0].Name, Namespace: "kube-system"}
	if err = b.kubeClient.Get(b.ctx, key, apiServerPod); err != nil {
		return "", fmt.Errorf("failed to get kube-apiserver pod: %w", err)
	}

	for _, container := range apiServerPod.Spec.Containers {
		for _, arg := range container.Command {
			if after, ok := strings.CutPrefix(arg, "--service-cluster-ip-range="); ok {
				serviceCIDR = after
				break
			}
		}

		if serviceCIDR != "" {
			break
		}
	}

	if serviceCIDR == "" {
		return "", fmt.Errorf("could not determine service CIDR from kube-apiserver pod")
	}

	return serviceCIDR, nil
}

// readServiceCIDRFromProc reads the service CIDR from the api server process on the local machine
// this is necessary for single node k0s installations
func (b *Bootstrapper) readServiceCIDRFromProc() (serviceCIDR string, err error) {
	// Look for the kube-apiserver process arguments
	matches, _ := filepath.Glob("/proc/*/cmdline")
	for _, path := range matches {
		var content []byte

		content, err = os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("failed to read cmdline from proc FS: %w", err)
		}

		cmdline := string(content)

		if strings.Contains(cmdline, "kube-apiserver") {
			// Arguments in /proc/PID/cmdline are null-terminated
			args := strings.SplitSeq(cmdline, "\x00")
			for arg := range args {
				if strings.HasPrefix(arg, "--service-cluster-ip-range=") {
					serviceCIDR = strings.Split(arg, "=")[1]
					return
				}
			}
		}
	}

	return "", errors.New("can't find service CIDR")
}

// EnsureInstallConfig loads the install config from file if it exists, or creates a new one.
func (b *Bootstrapper) EnsureInstallConfig() error {
	if b.fw.Exists(b.Env.InstallConfigPath) {
		if err := b.loadVaultForConfigTemplating(); err != nil {
			return err
		}

		err := b.icg.LoadInstallConfigFromFile(b.Env.InstallConfigPath)
		if err != nil {
			return fmt.Errorf("failed to load config file: %w", err)
		}

		b.Env.ExistingConfigUsed = true

		config := b.icg.GetInstallConfig()
		if config.Codesphere.Domain == "" {
			config.Codesphere.Domain = b.Env.BaseDomain
		}

		if config.Codesphere.WorkspaceHostingBaseDomain == "" {
			config.Codesphere.WorkspaceHostingBaseDomain = "ws." + b.Env.BaseDomain
		}

		if config.Codesphere.CustomDomains.CNameBaseDomain == "" {
			config.Codesphere.CustomDomains.CNameBaseDomain = config.Codesphere.WorkspaceHostingBaseDomain
		}
	}
	// Has to run before the profile: profiles only set monitoring defaults for
	// components that aren't configured yet.
	disableLokiMonitoring(b.icg.GetInstallConfig())

	err := b.icg.ApplyProfile(b.Env.Profile)
	if err != nil {
		return fmt.Errorf("failed to apply profile: %w", err)
	}

	b.Env.InstallConfig = b.icg.GetInstallConfig()
	if b.Env.InstallConfig.Deployment != nil && !b.Env.StorageEngineExplicit {
		b.Env.StorageEngine = b.Env.InstallConfig.Deployment.Storage.StorageEngine(b.Env.StorageEngine)
	}

	if b.Env.StorageEngine != "" && b.Env.StorageEngine != StorageEngineLocal && b.Env.StorageEngine != StorageEngineRookCeph {
		return fmt.Errorf("unsupported local bootstrap storage engine %q", b.Env.StorageEngine)
	}

	if b.Env.InstallVersion == "" && b.Env.InstallLocal == "" && b.Env.InstallConfig.Operations != nil {
		b.Env.InstallVersion = b.Env.InstallConfig.Operations.Codesphere.Version
		if b.Env.InstallHash == "" {
			b.Env.InstallHash = b.Env.InstallConfig.Operations.Codesphere.Hash
		}
	}

	if b.Env.InstallVersion != "" {
		b.Env.InstallConfig.SetCodespherePackage(b.Env.InstallVersion, b.Env.InstallHash)
	}

	if b.Env.MergedGateway {
		if !b.Env.K0s {
			return fmt.Errorf("--merged-gateway requires --k0s")
		}

		return configureMergedGateway(b.Env.InstallConfig)
	}

	if b.Env.ExposeShared {
		if !b.Env.K0s {
			return fmt.Errorf("--expose-shared requires --k0s")
		}

		configureSharedExposure(b.Env.InstallConfig)
	}

	return nil
}

// disableLokiMonitoring turns off Loki, Grafana and Grafana Alloy unless the
// config already says otherwise. Loki stores its logs in a Ceph RGW bucket whose
// user and credentials the multi-host Ceph setup creates; bootstrap-local doesn't,
// so the installer fails with a missing "rgwLokiSecretKey" vault item. Grafana and
// Alloy can't be installed without Loki.
func disableLokiMonitoring(config *files.RootConfig) {
	if config.Cluster.Monitoring == nil {
		config.Cluster.Monitoring = &files.MonitoringConfig{}
	}

	monitoring := config.Cluster.Monitoring
	if monitoring.Loki == nil {
		monitoring.Loki = &files.LokiConfig{Enabled: false}
	}

	if monitoring.Grafana == nil {
		monitoring.Grafana = &files.GrafanaConfig{Enabled: false}
	}

	if monitoring.GrafanaAlloy == nil {
		monitoring.GrafanaAlloy = &files.GrafanaAlloyConfig{Enabled: false}
	}
}

func (b *Bootstrapper) loadVaultForConfigTemplating() error {
	if !b.fw.Exists(b.Env.SecretsFilePath) {
		return nil
	}

	if err := b.icg.LoadVaultFromFileOrCreate(b.Env.SecretsFilePath); err != nil {
		return fmt.Errorf("failed to load vault file for config templating: %w", err)
	}

	return nil
}

// EnsureSecrets loads the vault from the secrets file if it exists, or uses the vault of the install config manager.
func (b *Bootstrapper) EnsureSecrets() error {
	if !b.fw.Exists(b.Env.SecretsFilePath) {
		b.Env.Vault = b.icg.GetVault()
		return nil
	}

	if err := b.icg.LoadVaultFromFileOrCreate(b.Env.SecretsFilePath); err != nil {
		return fmt.Errorf("failed to load vault file: %w", err)
	}

	b.Env.Vault = b.icg.GetVault()

	return nil
}

// ResolveAgeKey resolves the age key used to encrypt the vault with SOPS and makes sure it is available as a file.
func (b *Bootstrapper) ResolveAgeKey() error {
	dir := filepath.Dir(b.Env.SecretsFilePath)

	recipient, keyPath, err := sops.ResolveAgeKey(b.Env.AgeKey, dir)
	if err != nil {
		return fmt.Errorf("failed to resolve age key: %w", err)
	}

	// An empty path means the key came from SOPS_AGE_KEY, but the installer needs a key file.
	if keyPath == "" {
		keyPath, err = sops.MaterializeEnvAgeKey(b.fw, dir)
		if err != nil {
			return fmt.Errorf("failed to write the age key for the installer: %w", err)
		}

		b.envAgeKeyFile = keyPath
	}

	b.ageRecipient = recipient

	b.ageKeyPath = keyPath
	fmt.Printf("Using age key: %s\n", keyPath)

	return nil
}

func (b *Bootstrapper) removeEnvAgeKeyFile() error {
	keyPath := b.envAgeKeyFile
	if keyPath == "" {
		return nil
	}

	b.envAgeKeyFile = ""

	if err := b.fw.Remove(keyPath); err != nil {
		return fmt.Errorf("failed to remove materialized age key file %s: %w", keyPath, err)
	}

	return nil
}

// UpdateInstallConfig writes the config and vault needed by the dependency installer.
func (b *Bootstrapper) UpdateInstallConfig() error {
	b.Env.InstallConfig.Secrets.BaseDir = filepath.Join(b.Env.InstallDir, "secrets")
	if err := os.MkdirAll(b.Env.InstallConfig.Secrets.BaseDir, 0700); err != nil {
		return fmt.Errorf("failed to create secrets base directory: %w", err)
	}

	if err := b.EnsureGitHubAccessConfigured(); err != nil {
		return fmt.Errorf("failed to ensure GitHub access is configured: %w", err)
	}

	pg := &b.Env.InstallConfig.Postgres
	pg.Mode = files.PostgresModeInCluster

	pg.Primary, pg.Replica = nil, nil
	if pg.K8sManagedConfig == nil {
		pg.K8sManagedConfig = &files.K8sManagedPostgresConfig{}
	}

	if pg.K8sManagedConfig.StorageClass == "" {
		pg.K8sManagedConfig.StorageClass = b.storageClassName()
	}

	// Store the active kubeconfig in the vault so that install-components.js
	// can retrieve it via SecretManagerSops when deploying Helm charts.
	kubeConfigContent, err := b.getKubeConfig()
	if err != nil {
		return fmt.Errorf("failed to read kubeconfig: %w", err)
	}

	b.Env.Vault.SetSecret(files.SecretEntry{
		Name: "kubeConfig",
		File: &files.SecretFile{
			Name:    "kubeConfig",
			Content: kubeConfigContent,
		},
	})

	b.Env.InstallConfig.Cluster.RookExternalCluster = &files.RookExternalClusterConfig{Enabled: false}

	b.Env.InstallConfig.Cluster.RgwLoadBalancer = &files.RgwLoadBalancerConfig{
		Enabled: new(b.Env.StorageEngine != StorageEngineLocal),
	}
	if b.Env.StorageEngine != StorageEngineLocal {
		cephMonHosts, err := b.ReadCephMonHosts()
		if err != nil {
			return fmt.Errorf("failed to read Ceph monitor hosts: %w", err)
		}

		b.Env.InstallConfig.Ceph = files.CephConfig{Hosts: cephMonHosts}
		if b.cephCredentials != nil {
			b.addCephSecretsToVault(b.Env.Vault)
		}
	} else {
		b.Env.InstallConfig.Ceph = files.CephConfig{}
	}

	b.Env.InstallConfig.Kubernetes = files.KubernetesConfig{
		ManagedByCodesphere: false,
	}

	podCIDR, serviceCIDR, err := b.ReadClusterCIDRs()
	if err != nil {
		return fmt.Errorf("failed to read cluster CIDRs: %w. Use --service-cidr and --pod-cidr to specify them", err)
	}

	b.Env.InstallConfig.Kubernetes.PodCIDR = podCIDR

	b.Env.InstallConfig.Kubernetes.ServiceCIDR = serviceCIDR
	switch {
	case b.Env.MergedGateway:
		if err := configureMergedGateway(b.Env.InstallConfig); err != nil {
			return err
		}
	case b.Env.ExposeShared:
		configureSharedExposure(b.Env.InstallConfig)
	default:
		b.Env.InstallConfig.Cluster.Gateway.ServiceType = "LoadBalancer"
		b.Env.InstallConfig.Cluster.PublicGateway.ServiceType = "LoadBalancer"
	}

	if b.Env.InstallConfig.Codesphere.CertIssuer == nil {
		b.Env.InstallConfig.Codesphere.CertIssuer = &files.CertIssuerConfig{
			Type: files.CertIssuerTypeSelfSigned,
		}
	}

	if !b.Env.ExistingConfigUsed {
		b.Env.InstallConfig.Codesphere.Domain = b.Env.BaseDomain
		b.Env.InstallConfig.Codesphere.WorkspaceHostingBaseDomain = "ws." + b.Env.BaseDomain
		b.Env.InstallConfig.Codesphere.CustomDomains.CNameBaseDomain = b.Env.InstallConfig.Codesphere.WorkspaceHostingBaseDomain
	}

	b.Env.InstallConfig.Codesphere.DNSServers = []string{"8.8.8.8"}

	defaultImages := bootstrap.DefaultCodesphereDeployConfig().Images
	if b.Env.InstallConfig.Codesphere.DeployConfig.Images == nil {
		b.Env.InstallConfig.Codesphere.DeployConfig.Images = defaultImages
	} else {
		for imageName, defaultImage := range defaultImages {
			if _, exists := b.Env.InstallConfig.Codesphere.DeployConfig.Images[imageName]; !exists {
				b.Env.InstallConfig.Codesphere.DeployConfig.Images[imageName] = defaultImage
			}
		}
	}

	b.Env.InstallConfig.Codesphere.Plans = bootstrap.DefaultCodespherePlans()

	b.configureStorageValues()
	b.Env.InstallConfig.Codesphere.Preview = util.StringSliceToBoolMap(b.Env.PreviewFlags)
	b.Env.InstallConfig.Codesphere.Features = util.StringSliceToBoolMap(b.Env.FeatureFlags)
	configureVirtualMachineApps(b.Env.InstallConfig)
	configureHelmIntegrationApps(b.Env.InstallConfig, b.Env.InstallVersion, b.Env.InstallLocal)
	disablePcAppsRookCeph(b.Env.InstallConfig)

	if err := b.icg.GenerateSecrets(secrets.DefaultSSHKeyType); err != nil {
		return fmt.Errorf("failed to generate secrets: %w", err)
	}

	return b.writeInstallInputs()
}

func (b *Bootstrapper) writeInstallInputs() error {
	if err := b.icg.WriteInstallConfig(b.Env.InstallConfigPath, true); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	if err := b.icg.WriteVault(b.Env.SecretsFilePath, true); err != nil {
		return fmt.Errorf("failed to write vault file: %w", err)
	}

	installerVault, err := vault.New(vault.TypeSOPS, vault.Options{
		Path:         filepath.Join(b.Env.InstallConfig.Secrets.BaseDir, "prod.vault.yaml"),
		AgeKey:       b.ageKeyPath,
		WithComments: true,
	})
	if err != nil {
		return fmt.Errorf("failed to load installer vault: %w", err)
	}

	if err := installerVault.Save(b.Env.Vault); err != nil {
		return fmt.Errorf("failed to save installer vault: %w", err)
	}

	return nil
}

func configureVirtualMachineApps(config *files.RootConfig) {
	if !config.Codesphere.IsEnabled("virtual-machines") {
		return
	}

	config.PcApps = util.DeepMergeMaps(config.PcApps, files.ChartValues{
		"applications": map[string]any{
			"kubevirt-operator": map[string]any{"enabled": true},
			"kubevirt-cr":       map[string]any{"enabled": true},
			"cdi-operator":      map[string]any{"enabled": true},
			"cdi-cr":            map[string]any{"enabled": true},
		},
	})
}

// configureHelmIntegrationApps enables Flux, which installs the Helm releases of the
// vcluster-helm-integration flag. A locally built package (installLocal) is taken to be recent
// enough; a released version must ship a pc-applications chart that defines flux2.
func configureHelmIntegrationApps(config *files.RootConfig, installVersion, installLocal string) {
	if !config.Codesphere.IsEnabled("vcluster-helm-integration") {
		return
	}

	if installLocal == "" && !util.InstallVersionAtLeast(installVersion, bootstrap.FluxMinInstallVersion) {
		return
	}

	config.PcApps = util.DeepMergeMaps(config.PcApps, files.ChartValues{
		"applications": map[string]any{
			"flux2": map[string]any{"enabled": true},
		},
	})
}

func disablePcAppsRookCeph(config *files.RootConfig) {
	config.PcApps = util.DeepMergeMaps(config.PcApps, files.ChartValues{
		"applications": map[string]any{
			"rook-ceph": map[string]any{"enabled": false},
		},
	})
}

func (b *Bootstrapper) configureStorageValues() {
	b.Env.InstallConfig.Codesphere.Internal = append([]string(nil), b.Env.InternalFlags...)
	// Bootstrap owns the Rook release, or uses local CSI instead.
	b.Env.InstallConfig.PcApps = util.DeepMergeMaps(b.Env.InstallConfig.PcApps, files.ChartValues{
		"applications": map[string]any{
			"rook-ceph": map[string]any{"enabled": false},
		},
	})
	if b.Env.StorageEngine != StorageEngineLocal {
		return
	}

	if b.Env.InstallConfig.ManagedServiceBackends == nil {
		b.Env.InstallConfig.ManagedServiceBackends = &files.ManagedServiceBackendsConfig{}
	}

	if b.Env.InstallConfig.ManagedServiceBackends.S3 == nil {
		b.Env.InstallConfig.ManagedServiceBackends.S3 = &files.S3ManagedServiceConfig{}
	}

	b.Env.InstallConfig.ManagedServiceBackends.S3.Enabled = new(false)

	b.Env.InstallConfig.Codesphere.ManagedServices = slices.DeleteFunc(b.Env.InstallConfig.Codesphere.ManagedServices, func(service files.ManagedServiceConfig) bool {
		return service.Name == "s3"
	})
	if !slices.Contains(b.Env.InstallConfig.Codesphere.Internal, files.WorkspacePVCStorageFlag) {
		b.Env.InstallConfig.Codesphere.Internal = append(b.Env.InstallConfig.Codesphere.Internal, files.WorkspacePVCStorageFlag)
	}

	b.Env.InstallConfig.Codesphere.Override = util.DeepMergeMaps(b.Env.InstallConfig.Codesphere.Override, map[string]any{
		"global": map[string]any{
			"ceph":                   map[string]any{"storageClass": localStorageClassName},
			"workspaceObservability": map[string]any{"openSearchStorageClass": files.LocalBlockStorageClass},
			"vcluster":               installer.LocalVClusterStorage(localStorageClassName, files.LocalBlockStorageClass),
		},
	})

	configureLocalBlockStorage(b.Env.InstallConfig)
}

// EnsureGitHubAccessConfigured sets the image and chart registries and stores the registry credentials in the vault.
func (b *Bootstrapper) EnsureGitHubAccessConfigured() error {
	server, username, password, err := b.Env.registrySettings()
	if err != nil {
		return err
	}

	if password == "" {
		return fmt.Errorf("registry password is not set")
	}

	chartsRegistry, err := installer.ChartRegistryURL(server)
	if err != nil {
		return fmt.Errorf("resolve local chart registry URL: %w", err)
	}

	registry := b.Env.InstallConfig.EnsureRegistry()

	registry.Server = server

	if b.Env.InstallConfig.PcApps == nil {
		b.Env.InstallConfig.PcApps = files.ChartValues{}
	}

	b.Env.InstallConfig.PcApps["chartsRegistry"] = chartsRegistry
	b.icg.GetVault().SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: username}})
	b.icg.GetVault().SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: password}})

	registry.ReplaceImagesInBom = false
	registry.LoadContainerImages = false

	return nil
}

// addCephSecretsToVault appends Ceph credentials to the vault as SecretEntry items.
// These mirror the secrets that the JS installer stores via SecretManagerSops:
//   - cephFsId (password = FSID)
//   - cephfsAdmin, cephfsAdminCodesphere (password = auth key)
//   - rgwAdminAccessKey, rgwAdminSecretKey (password = S3 access/secret keys)
//   - csiRbdNode, csiRbdProvisioner, csiCephfsNode, csiCephfsProvisioner, csiOperator (password = auth key)
func (b *Bootstrapper) addCephSecretsToVault(vault *files.InstallVault) {
	creds := b.cephCredentials

	vault.SetSecret(files.SecretEntry{Name: "cephFsId", Fields: &files.SecretFields{Password: creds.FSID}})
	vault.SetSecret(files.SecretEntry{Name: "cephfsAdmin", Fields: &files.SecretFields{Username: creds.CephfsAdmin.Entity, Password: creds.CephfsAdmin.Key}})
	vault.SetSecret(files.SecretEntry{Name: "cephfsAdminCodesphere", Fields: &files.SecretFields{Username: creds.CephfsAdminCodesphere.Entity, Password: creds.CephfsAdminCodesphere.Key}})
	vault.SetSecret(files.SecretEntry{Name: files.SecretRgwAdminAccessKey, Fields: &files.SecretFields{Password: creds.RGWAdmin.AccessKey}})
	vault.SetSecret(files.SecretEntry{Name: files.SecretRgwAdminSecretKey, Fields: &files.SecretFields{Password: creds.RGWAdmin.SecretKey}})
	vault.SetSecret(files.SecretEntry{Name: "csiRbdNode", Fields: &files.SecretFields{Username: creds.CSIRBDNode.Entity, Password: creds.CSIRBDNode.Key}})
	vault.SetSecret(files.SecretEntry{Name: "csiRbdProvisioner", Fields: &files.SecretFields{Username: creds.CSIRBDProvisioner.Entity, Password: creds.CSIRBDProvisioner.Key}})
	vault.SetSecret(files.SecretEntry{Name: "csiCephfsNode", Fields: &files.SecretFields{Username: creds.CSICephFSNode.Entity, Password: creds.CSICephFSNode.Key}})
	vault.SetSecret(files.SecretEntry{Name: "csiCephfsProvisioner", Fields: &files.SecretFields{Username: creds.CSICephFSProvisioner.Entity, Password: creds.CSICephFSProvisioner.Key}})
	// csiOperator is managed by Rook internally; provide a dummy value for vault compatibility.
	vault.SetSecret(files.SecretEntry{Name: "csiOperator", Fields: &files.SecretFields{Username: "client.csi-rbd-provisioner", Password: "dummy"}})
}

// getKubeConfig builds a kubeconfig YAML from the in-memory rest.Config so
// that install-components.js can use it to talk to the cluster.
func (b *Bootstrapper) getKubeConfig() (string, error) {
	cfg := b.restConfig

	cluster := clientcmdapi.NewCluster()
	cluster.Server = cfg.Host

	cluster.CertificateAuthorityData = cfg.CAData
	if cfg.CAFile != "" && len(cluster.CertificateAuthorityData) == 0 {
		cluster.CertificateAuthority = cfg.CAFile
	}

	cluster.InsecureSkipTLSVerify = cfg.Insecure

	authInfo := clientcmdapi.NewAuthInfo()

	authInfo.ClientCertificateData = cfg.CertData
	if cfg.CertFile != "" && len(authInfo.ClientCertificateData) == 0 {
		authInfo.ClientCertificate = cfg.CertFile
	}

	authInfo.ClientKeyData = cfg.KeyData
	if cfg.KeyFile != "" && len(authInfo.ClientKeyData) == 0 {
		authInfo.ClientKey = cfg.KeyFile
	}

	authInfo.Token = cfg.BearerToken
	if cfg.BearerTokenFile != "" && authInfo.Token == "" {
		authInfo.TokenFile = cfg.BearerTokenFile
	}

	if cfg.Username != "" {
		authInfo.Username = cfg.Username
		authInfo.Password = cfg.Password
	}

	kubeConfig := clientcmdapi.NewConfig()
	kubeConfig.Clusters["default"] = cluster
	kubeConfig.AuthInfos["default"] = authInfo
	kubeConfig.Contexts["default"] = &clientcmdapi.Context{
		Cluster:  "default",
		AuthInfo: "default",
	}
	kubeConfig.CurrentContext = "default"

	data, err := clientcmd.Write(*kubeConfig)
	if err != nil {
		return "", fmt.Errorf("failed to marshal kubeconfig from rest.Config: %w", err)
	}

	return string(data), nil
}
