// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/csapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/system"
	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// InstallCodespherePlatformCmd runs only the Codesphere platform step (Phase 3).
type InstallCodespherePlatformCmd struct {
	cmd  *cobra.Command
	Opts *InstallCodesphereOpts
	Env  env.Env
}

// Run installs the Codesphere platform phase; cancelling ctx stops the installation.
func (c *InstallCodespherePlatformCmd) Run(ctx context.Context) error {
	if err := validateInstallCodesphereVault(c.Opts); err != nil {
		return err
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

	return installCodespherePlatform(ctx, effectiveOpts, cfg, c.Env)
}

func installCodespherePlatform(ctx context.Context, opts *InstallCodesphereOpts, cfg files.RootConfig, env env.Env) error {
	if err := installer.EnsureClusterAdminSecret(ctx, opts.Vault, opts.PrivKey, opts.VaultType, cfg); err != nil {
		return fmt.Errorf("failed to set cluster admin email: %w", err)
	}

	// If the codesphere step is skipped we don't want to update the secret that is the source for ESO.
	// We use ESO with `refreshPolicy: OnChange` which would result in a long lived drift between source and target secret which might be confusing for debugging and could cause problems if we ever switch the refreshPolicy or trigger a manual sync.
	codesphereSkipped := installer.IsStepSkipped(cfg, opts.SkipSteps, installer.CodesphereStep)
	if !codesphereSkipped && !cfg.InCluster() {
		err := syncPlatformVault(ctx, opts, cfg)
		if err != nil {
			return err
		}
	}

	viaArgoCD := opts.CodesphereViaArgoCD && !codesphereSkipped

	workdir := env.GetOmsWorkdir()

	pm := installer.NewPackage(workdir, opts.Package)
	if opts.LocalComponents {
		pm = installer.NewPackage(filepath.Dir(opts.Package), opts.Package)
	}

	var (
		err              error
		kubeClient       client.Client
		installerBOM     *bom.Config
		installedVersion string
	)

	managedPostgres := cfg.Postgres.Mode == files.PostgresModeInCluster && !codesphereSkipped
	if viaArgoCD || managedPostgres || (cfg.InCluster() && !codesphereSkipped) {
		kubeClient, err = newKubeClient(opts, cfg)
		if err != nil {
			return err
		}
	}

	if cfg.InCluster() && !codesphereSkipped {
		err = prepareInClusterPlatform(ctx, opts, &cfg, kubeClient)
		if err != nil {
			return err
		}
	}

	if viaArgoCD {
		// ci.Install migrates the database before the ArgoCD deploy, so a BOM the deploy
		// cannot use must stop the install here.
		installerBOM, err = csapps.ReadBOM(pm, opts.Force, opts.Verbose)
		if err != nil {
			return fmt.Errorf("failed to read the BOM for the ArgoCD deploy: %w", err)
		}

		installedVersion, err = csapps.InstalledVersion(ctx, kubeClient, &cfg)
		if err != nil {
			return fmt.Errorf("failed to read the installed Codesphere version: %w", err)
		}
	}

	ci := &installer.CodesphereInstaller{
		ConfigPath:        opts.ConfigPath,
		VaultPath:         opts.Vault,
		PrivKey:           opts.PrivKey,
		VaultType:         opts.VaultType,
		Force:             opts.Force,
		Verbose:           opts.Verbose,
		SkipSteps:         opts.SkipSteps,
		AllowedSteps:      installer.PlatformSteps,
		CodesphereOnly:    true,
		DirectConnection:  opts.DirectConnection,
		AutoApprove:       opts.AutoApprove,
		LocalComponents:   opts.LocalComponents,
		LocalConfigDir:    opts.LocalConfigDir,
		SkipImageBuilding: opts.LocalComponents,
		SkipChartDeploy:   viaArgoCD,
		// The legacy installer picks the migrations to run from it. With ArgoCD there is no Helm
		// release it could read the version from.
		InstalledVersion: installedVersion,
	}
	if err := runPlatformInstaller(ctx, ci, pm, &cfg, kubeClient, managedPostgres); err != nil {
		return fmt.Errorf("failed to install platform: %w", err)
	}

	if viaArgoCD {
		if err := csapps.Install(ctx, kubeClient, &cfg, installerBOM, opts.VaultSecretName); err != nil {
			return fmt.Errorf("failed to deploy Codesphere through ArgoCD: %w", err)
		}
	}

	return nil
}

// runPlatformInstaller releases any temporary migration endpoint before the ArgoCD rollout.
func runPlatformInstaller(ctx context.Context, ci *installer.CodesphereInstaller, pm installer.PackageManager, cfg *files.RootConfig, kubeClient client.Client, managedPostgres bool) (platformErr error) {
	if managedPostgres {
		db := postgres.Database{Context: ctx, KubeClient: kubeClient}

		cleanup, err := db.PreparePlatform(ci.ConfigPath, cfg, pm, ci.Force, ci.Verbose)
		if err != nil {
			return fmt.Errorf("prepare PostgreSQL for platform installation: %w", err)
		}

		if cleanup != nil {
			defer func() { platformErr = errors.Join(platformErr, cleanup()) }()
		}
	}

	if err := ci.Install(ctx, pm, installer.NewConfig(), system.NewImage(ctx), runtime.GOOS, runtime.GOARCH); err != nil {
		return fmt.Errorf("run packaged platform installer: %w", err)
	}

	return nil
}

// newKubeClient connects to the cluster the config and vault describe.
func newKubeClient(opts *InstallCodesphereOpts, cfg files.RootConfig) (client.Client, error) {
	_, restConfig, err := installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to load the Kubernetes config: %w", err)
	}

	kubeClient, err := installer.NewKubeClient(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create Kubernetes client: %w", err)
	}

	return kubeClient, nil
}

// syncPlatformVault publishes the vault and tells the charts to refresh their ExternalSecrets.
// The platform phase can use a separate Secret from the one created by the dependencies phase.
func syncPlatformVault(ctx context.Context, opts *InstallCodesphereOpts, cfg files.RootConfig) error {
	installVault, restConfig, err := installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, cfg)
	if err != nil {
		return fmt.Errorf("failed to load vault and Kubernetes config: %w", err)
	}

	kubeClient, err := installer.NewKubeClient(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create Kubernetes client: %w", err)
	}

	if shouldProvisionMasterdata(cfg) {
		installVault, err = preparePlatformMasterdataVault(opts, cfg, postgres.Database{Context: ctx, KubeClient: kubeClient}, installVault)
		if err != nil {
			return err
		}
	}

	source := client.ObjectKey{Namespace: vault.VaultSecretNamespace, Name: opts.VaultSecretName}
	creator := vault.NewVaultSecretCreator(kubeClient)

	err = creator.CreateSecretFromVault(ctx, installVault, source.Namespace, source.Name)
	if err != nil {
		return fmt.Errorf("write vault Secret %s: %w", source, err)
	}

	err = installer.RefreshVaultExternalSecrets(ctx, kubeClient, source)
	if err != nil {
		return fmt.Errorf("sync vault consumers before platform installation: %w", err)
	}

	openFGAKey := installVault.Password(files.SecretOpenFgaPresharedKey)
	if openFGAKey != "" && cfg.Codesphere.OpenFga.DeploysOpenFga() {
		err = installer.WaitForOpenFGAKey(ctx, kubeClient, restConfig, source, openFGAKey)
		if err != nil {
			return fmt.Errorf("prepare OpenFGA before platform installation: %w", err)
		}
	}

	err = vault.WriteVaultValuesToConfig(opts.ConfigPath, opts.VaultSecretName, rand.Text())
	if err != nil {
		return fmt.Errorf("pass the vault Secret to the chart: %w", err)
	}

	return nil
}

func preparePlatformMasterdataVault(opts *InstallCodesphereOpts, cfg files.RootConfig, db postgres.Database, installVault *files.InstallVault) (*files.InstallVault, error) {
	if cfg.InCluster() {
		password, err := db.ReadSuperuserPassword()
		if err != nil {
			return nil, fmt.Errorf("read masterdata credentials before platform migrations: %w", err)
		}

		if installVault.Password(files.SecretPostgresPassword) != password {
			return nil, fmt.Errorf("vault postgresPassword does not match masterdata; run the dependencies phase before platform migrations")
		}

		return installVault, nil
	}

	path, err := installer.ResolveVaultPath(opts.Vault, cfg)
	if err != nil {
		return nil, fmt.Errorf("resolve vault for CNPG credential sync: %w", err)
	}

	err = db.SyncPassword(path, opts.PrivKey, cfg.Secrets.BaseDir, opts.VaultType)
	if err != nil {
		return nil, fmt.Errorf("sync CNPG superuser credential before platform installation: %w", err)
	}

	installVault, _, err = installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, cfg)
	if err != nil {
		return nil, fmt.Errorf("reload installer vault after CNPG credential sync: %w", err)
	}

	return installVault, nil
}

// AddInstallCodespherePlatformCmd registers the Codesphere platform phase.
func AddInstallCodespherePlatformCmd(codesphere *cobra.Command, opts *InstallCodesphereOpts) {
	platform := InstallCodespherePlatformCmd{
		cmd: &cobra.Command{
			Use:   "platform",
			Short: "Install the Codesphere platform (Phase 3)",
			Long: io.Long(`Install the Codesphere platform (Phase 3).
			Runs step: codesphere.
			Requires the infrastructure and dependencies phases to have completed successfully.`),
			Example: util.FormatExamples("install codesphere platform", []io.Example{
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml",
					Desc: "Install Codesphere platform only",
				},
			}),
		},
		Opts: opts,
		Env:  env.NewEnv(),
	}

	addCodesphereViaArgoCDFlag(platform.cmd, opts)

	util.AddCmd(codesphere, platform.cmd)
	platform.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return platform.Run(cmd.Context())
	}
}

// addCodesphereViaArgoCDFlag adds the flag only to the commands that deploy Codesphere.
func addCodesphereViaArgoCDFlag(cmd *cobra.Command, opts *InstallCodesphereOpts) {
	cmd.Flags().BoolVar(&opts.CodesphereViaArgoCD, "codesphere-via-argocd", false, "Deploy Codesphere through the cs-applications ArgoCD app of apps instead of Helm")
}
