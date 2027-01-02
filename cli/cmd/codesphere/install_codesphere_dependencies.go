// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	argocdinstaller "github.com/codesphere-cloud/oms/internal/installer/argocd"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/system"
	"github.com/spf13/cobra"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// InstallCodesphereDepenciesCmd runs the cluster dependency steps (Phase 2).
type InstallCodesphereDepenciesCmd struct {
	cmd  *cobra.Command
	Opts *InstallCodesphereOpts
	Env  env.Env
}

// Run installs the cluster dependencies selected by the command options.
func (c *InstallCodesphereDepenciesCmd) Run(ctx context.Context) error {
	if err := validateInstallCodesphereVault(c.Opts); err != nil {
		return err
	}

	if c.Opts.VaultSecretName != vault.VaultSecretName {
		return fmt.Errorf("at the moment --vault-secret-name is only supported by the platform phase, the dependencies phase hardcodes %q", vault.VaultSecretName)
	}

	if c.Opts.LocalComponents && c.Opts.LocalConfigDir == "" {
		return fmt.Errorf("--local-config-dir is required with --local-components")
	}

	effectiveOpts, cfg, cleanup, err := prepareInstallConfig(c.Opts, installer.NewConfig())
	if err != nil {
		return err
	}
	defer cleanup()

	if err := ensureCodespherePackageForVersion(ctx, effectiveOpts, cfg, c.Env); err != nil {
		return err
	}

	return installCodesphereDepencies(ctx, effectiveOpts, cfg, c.Env)
}

func installCodesphereDepencies(ctx context.Context, opts *InstallCodesphereOpts, cfg files.RootConfig, env env.Env) error {
	if cfg.InCluster() && installer.IsStepSkipped(cfg, opts.SkipSteps, installer.ArgoCDStep) {
		return fmt.Errorf("deployment.mode in-cluster requires the argocd step")
	}

	workdir := env.GetOmsWorkdir()

	pm := installer.NewPackage(workdir, opts.Package)
	if opts.LocalComponents {
		pm = installer.NewPackage(filepath.Dir(opts.Package), opts.Package)
	}

	stlog := bootstrap.NewStepLogger(false, bootstrap.WithTimer(opts.StepTimer))
	defer stlog.PrintSummary()

	cm := installer.NewConfig()
	im := system.NewImage(ctx)

	ci := &installer.CodesphereInstaller{
		ConfigPath:        opts.ConfigPath,
		VaultPath:         opts.Vault,
		PrivKey:           opts.PrivKey,
		Force:             opts.Force,
		Verbose:           opts.Verbose,
		SkipSteps:         opts.SkipSteps,
		AllowedSteps:      installer.DependenciesSteps,
		DirectConnection:  opts.DirectConnection,
		AutoApprove:       opts.AutoApprove,
		LocalComponents:   opts.LocalComponents,
		LocalConfigDir:    opts.LocalConfigDir,
		SkipImageBuilding: opts.LocalComponents,
	}

	installVault, restConfig, err := installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, cfg)
	if err != nil {
		return fmt.Errorf("failed to get vault and Kubernetes config: %w", err)
	}

	kubeClient, err := installer.NewKubeClient(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create Kubernetes client: %w", err)
	}

	registry := ""
	if cfg.Registry != nil {
		registry = cfg.Registry.Server
	}

	if err := stlog.Step("Configure Codesphere image registry", func() error {
		versionClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
		if err != nil {
			return fmt.Errorf("failed to create Kubernetes discovery client: %w", err)
		}

		return installer.EnsureRegistryPolicy(ctx, kubeClient, registry, versionClient)
	}); err != nil {
		return fmt.Errorf("failed to configure Codesphere image registry: %w", err)
	}

	err = stlog.Step("Ensure Codesphere prerequisites", func() error {
		return installer.EnsureCodespherePrerequisites(ctx, kubeClient)
	})
	if err != nil {
		return fmt.Errorf("failed to ensure Codesphere prerequisites: %w", err)
	}

	db := &postgres.Database{Context: ctx, KubeClient: kubeClient}

	if !installer.IsStepSkipped(cfg, opts.SkipSteps, installer.ArgoCDStep) {
		err = ci.ExtractAndValidatePackage(pm)
		if err != nil {
			return fmt.Errorf("failed to extract and validate package: %w", err)
		}

		if cfg.InCluster() && shouldProvisionMasterdata(cfg) {
			err = stlog.Step("Prepare masterdata PostgreSQL", func() error {
				return prepareMasterdata(opts, cfg, db, installVault, pm)
			})
			if err != nil {
				return fmt.Errorf("prepare masterdata: %w", err)
			}
		}

		err = stlog.Step("Install ArgoCD pre-step", func() error {
			return installArgoCDAndApps(ctx, opts, &cfg, pm, kubeClient, stlog)
		})
		if err != nil {
			return fmt.Errorf("install ArgoCD and dependencies: %w", err)
		}
	}

	if err := ci.Install(ctx, pm, cm, im, runtime.GOOS, runtime.GOARCH); err != nil {
		return fmt.Errorf("failed to install dependencies: %w", err)
	}

	if !shouldProvisionMasterdata(cfg) {
		return nil
	}

	err = stlog.Step("Provision masterdata PostgreSQL", func() error {
		return provisionMasterdata(opts, cfg, db)
	})
	if err != nil {
		return fmt.Errorf("provision masterdata: %w", err)
	}

	return nil
}

func shouldProvisionMasterdata(cfg files.RootConfig) bool {
	return cfg.Postgres.Mode == files.PostgresModeInCluster
}

func prepareMasterdata(opts *InstallCodesphereOpts, cfg files.RootConfig, db *postgres.Database, installVault *files.InstallVault, pm installer.PackageManager) error {
	version := ""
	if pg := cfg.Postgres.K8sManagedConfig; pg != nil {
		version = pg.Version
	}

	err := db.PreparePackagedImage(pm, cfg.Registry, version)
	if err != nil {
		return fmt.Errorf("resolve packaged masterdata image: %w", err)
	}

	vaultPath, err := installer.ResolveVaultPath(opts.Vault, cfg)
	if err != nil {
		return fmt.Errorf("resolve masterdata vault: %w", err)
	}

	err = db.PrepareVaultPassword(installVault, vaultPath, opts.PrivKey, opts.VaultType)
	if err != nil {
		return fmt.Errorf("prepare masterdata Secret and vault: %w", err)
	}

	return nil
}

func provisionMasterdata(opts *InstallCodesphereOpts, cfg files.RootConfig, db *postgres.Database) error {
	if cfg.Postgres.K8sManagedConfig != nil {
		db.Config = *cfg.Postgres.K8sManagedConfig
	}

	if cfg.InCluster() {
		db.Config.StorageClass = cfg.Deployment.Storage.PostgresStorageClass
		db.Config.PodAntiAffinityType = cmp.Or(db.Config.PodAntiAffinityType, "preferred")
	}

	err := db.DeployDatabase()
	if err != nil {
		return fmt.Errorf("deploy CNPG cluster: %w", err)
	}

	if cfg.InCluster() {
		return nil
	}

	vaultPath, err := installer.ResolveVaultPath(opts.Vault, cfg)
	if err != nil {
		return fmt.Errorf("resolve masterdata vault: %w", err)
	}

	err = db.SyncPassword(vaultPath, opts.PrivKey, cfg.Secrets.BaseDir, string(vault.TypeSOPS))
	if err != nil {
		return fmt.Errorf("sync masterdata credentials: %w", err)
	}

	return nil
}

// installArgoCDAndApps runs ArgoCD install, vault secret sync, and pc-apps install
// before the main dependency steps.
func installArgoCDAndApps(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig, pm installer.PackageManager, kubeClient ctrlclient.Client, stlog *bootstrap.StepLogger) error {
	bomConfig, err := bom.Parse(pm.GetDependencyPath(bom.Filename))
	if err != nil {
		return fmt.Errorf("failed to parse installer BOM: %w", err)
	}

	chartSelection, err := argocdinstaller.SelectChart(bomConfig, pm.GetDependencyPath("argocd/files/chart"), opts.ArgoCDVersion, opts.ArgoCDRepoURL)
	if err != nil {
		return fmt.Errorf("selecting ArgoCD chart: %w", err)
	}

	imageRegistry := ""
	if cfg.Registry != nil && cfg.Registry.ReplaceImagesInBom {
		imageRegistry = cfg.Registry.Server
	}

	registryServer := ""
	if cfg.Registry != nil {
		registryServer = cfg.Registry.Server
	}

	registryURL, err := installer.ChartRegistryURL(registryServer)
	if err != nil {
		return fmt.Errorf("resolving chart registry: %w", err)
	}

	if opts.ArgoCDRegistryURL != "" {
		registryURL = opts.ArgoCDRegistryURL
	}

	var (
		install      *argocdinstaller.AppInstaller
		installVault *files.InstallVault
		restConfig   *rest.Config
	)

	if err := stlog.Substep("Load vault data", func() error {
		var err error

		installVault, restConfig, err = installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, *cfg)
		if err != nil {
			return fmt.Errorf("failed to load vault data and REST config: %w", err)
		}

		registryPassword := installVault.Password(files.SecretRegistryPassword)
		if registryPassword == "" {
			return fmt.Errorf("registry password not found in vault (secret %q)", files.SecretRegistryPassword)
		}
		// A mirrored registry has a user of its own, so ArgoCD is given the same credentials the
		// rest of the installation pulls with instead of the GHCR default.
		registryUsername := installVault.Password(files.SecretRegistryUsername)

		if cfg.InCluster() && opts.ArgoCDRegistryURL == "" {
			registryURL, registryUsername, registryPassword, err = installer.PrerequisiteChartRegistry(*cfg, installVault)
			if err != nil {
				return fmt.Errorf("resolve prerequisite chart registry for ArgoCD: %w", err)
			}
		}

		argoCDInstall, err := argocdinstaller.NewInstaller(argocdinstaller.InstallerConfig{
			Version:           chartSelection.Version,
			PackageChart:      chartSelection.PackageChart,
			UseUpstream:       chartSelection.UseUpstream,
			RepoURL:           chartSelection.RepoURL,
			ImageRegistry:     imageRegistry,
			DatacenterID:      fmt.Sprintf("%d", cfg.Datacenter.ID),
			OciUsername:       registryUsername,
			OciPassword:       registryPassword,
			OciRegistryURL:    registryURL,
			OciRegistryCAFile: opts.ArgoCDRegistryCA,
			GitPassword:       os.Getenv("OMS_GIT_PASSWORD"),
			FullInstall:       true,
			ForceConflicts:    opts.ArgoCDForceConflicts,
			ValueFiles:        opts.ArgoCDValues,
			RESTConfig:        restConfig,
		}, bomConfig)
		if err != nil {
			return fmt.Errorf("failed to initialize ArgoCD installer: %w", err)
		}

		install = argocdinstaller.NewAppInstaller(argocdinstaller.AppInstallerConfig{
			Config:       *cfg,
			HelmClient:   argoCDInstall.Helm,
			Installer:    argoCDInstall,
			KubeClient:   kubeClient,
			PCAppsValues: opts.PCAppsValues,
			RESTConfig:   restConfig,
			Vault:        installVault,
		})

		return nil
	}); err != nil {
		return fmt.Errorf("load vault data for ArgoCD: %w", err)
	}

	if err := stlog.Substep("Install ArgoCD", func() error {
		return install.InstallArgoCD(ctx)
	}); err != nil {
		return fmt.Errorf("install ArgoCD: %w", err)
	}

	if err := stlog.Substep("Sync vault secret", func() error {
		return install.SyncVaultSecret(ctx)
	}); err != nil {
		return fmt.Errorf("sync vault secret: %w", err)
	}

	if cfg.InCluster() {
		err = stlog.Substep("Prepare in-cluster storage and CloudNativePG", func() error {
			return prepareInClusterDependencies(ctx, opts, cfg, bomConfig, kubeClient, restConfig, installVault)
		})
		if err != nil {
			return fmt.Errorf("prepare in-cluster storage and CloudNativePG: %w", err)
		}
	}

	appsConfig := *cfg
	if opts.LocalComponents {
		appsConfig.Codesphere.Migration = nil
	}

	if err := stlog.Substep("Install pc-apps", func() error {
		return install.InstallPCApps(ctx, bomConfig, appsConfig)
	}); err != nil {
		return fmt.Errorf("install pc-applications: %w", err)
	}

	if cfg.UsesInClusterRook() {
		err = stlog.Substep("Wait for in-cluster Rook storage", func() error {
			storage, waitErr := waitForInClusterStorage(ctx, kubeClient, *cfg.Deployment)
			if waitErr != nil {
				return waitErr
			}

			cfg.Deployment.Storage = storage

			return nil
		})
		if err != nil {
			return fmt.Errorf("wait for Rook storage after installing pc-applications: %w", err)
		}
	}

	if err := stlog.Substep("Wait for Gateway CRDs", func() error {
		return install.WaitForGatewayCRDs(ctx)
	}); err != nil {
		return fmt.Errorf("failed to wait for Gateway CRDs: %w", err)
	}

	if err := stlog.Substep("Wait for Rook CRDs", func() error {
		return install.WaitForExternalRookCRDs(ctx)
	}); err != nil {
		return fmt.Errorf("failed to wait for Rook CRDs: %w", err)
	}

	return nil
}

// AddInstallCodesphereDepenciesCmd registers the Codesphere dependencies phase.
func AddInstallCodesphereDepenciesCmd(codesphere *cobra.Command, opts *InstallCodesphereOpts) {
	deps := InstallCodesphereDepenciesCmd{
		cmd: &cobra.Command{
			Use:   "dependencies",
			Short: "Install Codesphere cluster dependencies (Phase 2)",
			Long: io.Long(`Install cluster dependencies for a Codesphere instance (Phase 2).
			Runs ArgoCD install, vault secret sync, and pc-apps deployment first, then steps: set-up-cluster, ms-backends.
			With postgres.mode in-cluster, provisions the CloudNativePG masterdata cluster after the dependency steps.
			Requires the infrastructure phase to have completed successfully.
			Pass --skip-steps argocd or add argocd to operations.skip to skip the ArgoCD pre-step.`),
			Example: util.FormatExamples("install codesphere dependencies", []io.Example{
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml",
					Desc: "Install cluster dependencies (including ArgoCD)",
				},
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml -s argocd",
					Desc: "Install cluster dependencies without the ArgoCD pre-step",
				},
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml --pc-apps-values base.yaml --pc-apps-values dc-overlay.yaml",
					Desc: "Install cluster dependencies with custom pc-apps values files",
				},
			}),
		},
		Opts: opts,
		Env:  env.NewEnv(),
	}

	util.AddCmd(codesphere, deps.cmd)
	deps.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return deps.Run(cmd.Context())
	}
}
