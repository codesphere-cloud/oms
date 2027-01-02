// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	synccommon "github.com/argoproj/argo-cd/gitops-engine/pkg/sync/common"
	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/util"
	jsonpatch "github.com/evanphx/json-patch/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	applicationReadyTimeout      = 30 * time.Minute
	applicationReadyPollInterval = 5 * time.Second
	// PCAppsApplicationName is the name of the pc-applications chart, its BOM component, its Application and
	// its Helm release.
	PCAppsApplicationName = "pc-applications"
)

// WaitForAppFreshlySyncedAndHealthy waits until Argo CD has synced the Application's current
// source, values included, and reports it as healthy. A sync of an earlier source does not count.
// Resources that drift after a successful sync do not keep it waiting.
func WaitForAppFreshlySyncedAndHealthy(ctx context.Context, kubeClient client.Client, name string) error {
	log.Printf(
		"Waiting for ArgoCD Application %q to become freshly synced and healthy (timeout %s)",
		name,
		applicationReadyTimeout,
	)

	lastState := "not created"

	err := wait.PollUntilContextTimeout(
		ctx,
		applicationReadyPollInterval,
		applicationReadyTimeout,
		/* immediate */ true,
		func(ctx context.Context) (bool, error) {
			app := &argov1alpha1.Application{}
			if err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: DefaultNamespace}, app); err != nil {
				// The deadline can run out during the read, which the client reports as its own error.
				if ctx.Err() != nil {
					return false, ctx.Err()
				}

				if !apierrors.IsNotFound(err) {
					return false, fmt.Errorf("failed to read ArgoCD Application %q: %w", name, err)
				}

				log.Printf("Waiting for ArgoCD Application %q to be created", name)

				return false, nil
			}

			deployed, err := currentSourceDeployed(app)
			if err != nil {
				return false, fmt.Errorf("failed to compare the sources of ArgoCD Application %q: %w", name, err)
			}

			lastState = fmt.Sprintf(
				"current source deployed: %t, health=%q, sync=%q",
				deployed,
				app.Status.Health.Status,
				app.Status.Sync.Status,
			)

			if deployed && app.Status.Health.Status == "Healthy" {
				log.Printf("ArgoCD Application %q is freshly synced and healthy", name)
				return true, nil
			}

			log.Printf("Waiting for ArgoCD Application %q (%s)", name, lastState)

			return false, nil
		},
	)
	if wait.Interrupted(err) {
		return fmt.Errorf(
			"timed out waiting for ArgoCD Application %q to become freshly synced and healthy (%s): %w",
			name,
			lastState,
			err,
		)
	}

	if err != nil {
		return fmt.Errorf("failed waiting for ArgoCD Application %q: %w", name, err)
	}

	return nil
}

// WaitForSubAppsFreshlySyncedAndHealthy waits in parallel for every Application the parent deployed, so a failure
// reports all sub applications that did not come up.
func WaitForSubAppsFreshlySyncedAndHealthy(ctx context.Context, kubeClient client.Client, parentAppName string) error {
	names, err := subAppNames(ctx, kubeClient, parentAppName)
	if err != nil {
		return err
	}

	waitErrs := make([]error, len(names))

	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			if err := WaitForAppFreshlySyncedAndHealthy(ctx, kubeClient, name); err != nil {
				waitErrs[i] = fmt.Errorf("failed to wait for ArgoCD Application %q: %w", name, err)
			}
		})
	}

	wg.Wait()

	return errors.Join(waitErrs...)
}

func subAppNames(ctx context.Context, kubeClient client.Client, parentAppName string) ([]string, error) {
	parent := &argov1alpha1.Application{}
	if err := kubeClient.Get(ctx, client.ObjectKey{Name: parentAppName, Namespace: DefaultNamespace}, parent); err != nil {
		return nil, fmt.Errorf("failed to read ArgoCD Application %q: %w", parentAppName, err)
	}

	var names []string

	for _, resource := range parent.Status.Resources {
		if resource.Group == argov1alpha1.SchemeGroupVersion.Group && resource.Kind == argov1alpha1.ApplicationSchemaGroupVersionKind.Kind {
			names = append(names, resource.Name)
		}
	}

	return names, nil
}

// currentSourceDeployed reports whether Argo CD has deployed the Application's current source.
// The Application source or source list includes the chart, its version, and its values.
func currentSourceDeployed(app *argov1alpha1.Application) (bool, error) {
	// ComparedTo records the sources from the comparison with the cluster.
	compared := app.Status.Sync.ComparedTo

	freshlyCompared, err := sameApplicationSources(app.Spec, &compared.Source, compared.Sources)
	if err != nil {
		return false, err
	}

	if !freshlyCompared {
		return false, nil
	}

	// Happy case: Argo CD compared and synced (or a sync was not necessary).
	if app.Status.Sync.Status == argov1alpha1.SyncStatusCodeSynced {
		return true, nil
	}

	// Drift case: Argo CD compared and synced, but the resources in the cluster changed afterwards
	// (so app.Status.Sync.Status is not "Synced"). Example: an autoscaler changes replicas. The
	// deploy still worked, so this is fine. The sync must be of the current source: until the new
	// sync starts, OperationState still holds the previous deploy's succeeded sync.
	operation := app.Status.OperationState
	if operation == nil || operation.SyncResult == nil {
		return false, nil
	}

	result := operation.SyncResult

	freshlySynced, err := sameApplicationSources(app.Spec, &result.Source, result.Sources)
	if err != nil {
		return false, err
	}

	if !freshlySynced || operation.Phase != synccommon.OperationSucceeded {
		return false, nil
	}

	// Sync and Health status come from Argo CD's last comparison, done at ReconciledAt, not from the
	// sync. Until a comparison runs after the sync, they still describe the old resources, e.g. Healthy
	// for the pods being replaced.
	reconciledAt, finishedAt := app.Status.ReconciledAt, operation.FinishedAt

	return reconciledAt != nil && finishedAt != nil && reconciledAt.After(finishedAt.Time), nil
}

func sameApplicationSources(spec argov1alpha1.ApplicationSpec, source *argov1alpha1.ApplicationSource, sources argov1alpha1.ApplicationSources) (bool, error) {
	if !spec.HasMultipleSources() {
		return sameSource(spec.Source, source)
	}

	if len(spec.Sources) != len(sources) {
		return false, nil
	}

	for i := range spec.Sources {
		same, err := sameSource(&spec.Sources[i], &sources[i])
		if err != nil || !same {
			return false, err
		}
	}

	return true, nil
}

// sameSource compares two sources the way Argo CD may record them in the status. Argo CD writes the
// status as a JSON merge patch, in which null deletes a key, so spec values {"metrics": null} come
// back as {} in Status.Sync.ComparedTo. OperationState.SyncResult keeps them. Applying the same
// merge patch to both sides drops those keys before comparing, whichever copy it is. That
// misses a change in which a key only switches between null and missing. Callers that need it
// detected must change another value with it, as cs-applications does with its sync trigger on
// every deploy.
//
// Possible alternative: passing the values as a YAML string (helm.values) would keep the nulls,
// but makes them hard to read and diff in the Argo CD UI.
func sameSource(a, b *argov1alpha1.ApplicationSource) (bool, error) {
	a, err := asStoredInStatus(a)
	if err != nil {
		return false, err
	}

	b, err = asStoredInStatus(b)
	if err != nil {
		return false, err
	}

	return a.Equals(b), nil
}

func asStoredInStatus(source *argov1alpha1.ApplicationSource) (*argov1alpha1.ApplicationSource, error) {
	if source == nil || source.Helm == nil || source.Helm.ValuesObject == nil {
		return source, nil
	}

	raw, err := jsonpatch.MergePatch([]byte("{}"), source.Helm.ValuesObject.Raw)
	if err != nil {
		return nil, fmt.Errorf("failed to apply the Helm values as a merge patch: %w", err)
	}

	copied := source.DeepCopy()
	copied.Helm.ValuesObject = &runtime.RawExtension{Raw: raw}

	return copied, nil
}

// InstallerAPI is implemented by the concrete ArgoCD chart installer.
//
//mockery:generate: true
type InstallerAPI interface {
	Install(ctx context.Context) error
}

// AppInstallerConfig configures the shared ArgoCD, vault secret, and
// pc-applications app-of-apps workflow.
type AppInstallerConfig struct {
	Config       files.RootConfig
	HelmClient   installer.HelmClient
	Installer    InstallerAPI
	KubeClient   client.Client
	PCAppsValues []string
	RESTConfig   *rest.Config
	Vault        *files.InstallVault
}

// AppInstaller installs ArgoCD, syncs the vault secret, and registers the
// pc-applications app-of-apps from the installer BOM.
type AppInstaller struct {
	cfg AppInstallerConfig
}

// NewAppInstaller creates an ArgoCD-and-applications installer.
func NewAppInstaller(cfg AppInstallerConfig) *AppInstaller {
	return &AppInstaller{cfg: cfg}
}

// waitForCRDs waits until the named CustomResourceDefinitions are established; kind names them in
// logs and errors.
func (i *AppInstaller) waitForCRDs(ctx context.Context, kind string, names ...string) error {
	if i.cfg.HelmClient == nil {
		return fmt.Errorf("helm client is required to wait for %s CRDs", kind)
	}

	log.Printf("Waiting for %s CRDs to be ready: %v", kind, names)

	if err := i.cfg.HelmClient.WaitForResources(ctx, "apiextensions.k8s.io/v1", "CustomResourceDefinition", names, applicationReadyTimeout); err != nil {
		return fmt.Errorf("waiting for %s CRDs: %w", kind, err)
	}

	return nil
}

// InstallArgoCD installs or upgrades ArgoCD and waits for its Application CRD.
func (i *AppInstaller) InstallArgoCD(ctx context.Context) error {
	if i.cfg.Installer == nil {
		return fmt.Errorf("ArgoCD installer is required")
	}

	if i.cfg.HelmClient == nil {
		return fmt.Errorf("waiting for the ArgoCD Application CRD requires a Helm client")
	}

	if err := i.cfg.Installer.Install(ctx); err != nil {
		return fmt.Errorf("failed to install ArgoCD: %w", err)
	}

	if err := i.cfg.HelmClient.WaitForResources(ctx, "apiextensions.k8s.io/v1", "CustomResourceDefinition", []string{"applications.argoproj.io"}, time.Minute); err != nil {
		return fmt.Errorf("waiting for ArgoCD Application CRD: %w", err)
	}

	return nil
}

// SyncVaultSecret refreshes the service account tokens and creates or updates
// the Codesphere vault secret in Kubernetes.
func (i *AppInstaller) SyncVaultSecret(ctx context.Context) error {
	if _, err := secrets.ResolveTokenAlgorithm(i.cfg.Vault, &i.cfg.Config); err != nil {
		return fmt.Errorf("resolve token signing algorithm: %w", err)
	}

	creator := vault.NewVaultSecretCreator(i.cfg.KubeClient)
	if err := creator.CreateSecretFromVault(ctx, i.cfg.Vault, vault.VaultSecretNamespace, vault.VaultSecretName); err != nil {
		return fmt.Errorf("failed to sync vault secret: %w", err)
	}

	return nil
}

// InstallPCApps creates or updates the pc-applications app-of-apps ArgoCD
// Application using the chart version from the supplied installer BOM.
func (i *AppInstaller) InstallPCApps(ctx context.Context, bomConfig *bom.Config, cfg files.RootConfig) error {
	i.cfg.Config = cfg

	values, err := i.getPcAppsValues(ctx, bomConfig)
	if err != nil {
		return err
	}

	pcApps, err := installer.NewAppOfAppsFromBom(i.cfg.KubeClient, bomConfig, installer.AppOfAppsConfig{
		Component:      PCAppsApplicationName,
		Name:           PCAppsApplicationName,
		ReleaseName:    PCAppsApplicationName,
		Namespace:      DefaultNamespace,
		ValuesFiles:    i.cfg.PCAppsValues,
		ValuesOverride: values,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize pc-apps installer: %w", err)
	}

	if err := pcApps.Install(ctx); err != nil {
		return fmt.Errorf("failed to install pc-apps: %w", err)
	}

	return nil
}

// getPcAppsValues derives the pc-applications values from the config and the BOM (image pre-pull)
// and merges its pcApps block over them. The --pc-apps-values files are applied on top at install.
func (i *AppInstaller) getPcAppsValues(ctx context.Context, bomConfig *bom.Config) (files.ChartValues, error) {
	clusterConfigValues, err := pcapps.ClusterConfigPcAppsValues(&i.cfg.Config, i.cfg.Vault)
	if err != nil {
		return nil, fmt.Errorf("configuring cluster-config application: %w", err)
	}

	falcoValues, err := pcapps.FalcoPcAppsValues(&i.cfg.Config)
	if err != nil {
		return nil, fmt.Errorf("configuring falco-deployment application: %w", err)
	}

	internalRookValues, err := pcapps.RookClusterPcAppsValues(ctx, i.cfg.Config, i.cfg.Vault, bomConfig)
	if err != nil {
		return nil, fmt.Errorf("configuring rook-ceph-cluster application: %w", err)
	}

	publicGatewayValues := pcapps.PublicGatewayPcAppsValues(&i.cfg.Config)
	openFGAppValues := pcapps.OpenFgaPcAppsValues(&i.cfg.Config, i.cfg.Vault)
	rookCephAppValues := pcapps.RookCephPcAppsValues(&i.cfg.Config)
	installerChartValues := pcapps.InstallerChartsPcAppsValues(&i.cfg.Config)
	sshWorkspaceProxyValues := pcapps.SSHWorkspaceProxyPcAppsValues(&i.cfg.Config)
	errorPageServerValues := pcapps.ErrorPageServerPcAppsValues(&i.cfg.Config)

	values := util.DeepMergeMaps(openFGAppValues, rookCephAppValues)
	values = util.DeepMergeMaps(values, internalRookValues)
	values = util.DeepMergeMaps(values, sshWorkspaceProxyValues)
	values = util.DeepMergeMaps(values, clusterConfigValues)
	values = util.DeepMergeMaps(values, falcoValues)
	values = util.DeepMergeMaps(values, installerChartValues)
	values = util.DeepMergeMaps(values, pcapps.ImagePrePullPcAppsValues(&i.cfg.Config, bomConfig))
	values = util.DeepMergeMaps(values, errorPageServerValues)
	values = util.DeepMergeMaps(values, publicGatewayValues)
	values = util.DeepMergeMaps(values, i.cfg.Config.PcApps)

	return values, nil
}
