// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/codesphere-cloud/oms/cli/cmd/codesphere"
	cmdutil "github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// RunInstallCodesphereCommand runs the dependency and platform phases after
// preparing the local cluster and its vault.
func (b *LocalBootstrapper) RunInstallCodesphereCommand() (err error) {
	if b.Env.InstallVersion == "" && b.Env.InstallLocal == "" {
		return nil
	}

	if b.installerBundleDir == "" {
		return fmt.Errorf("installer bundle is not prepared")
	}

	dbHost, dbPort, cleanup, err := b.createTemporaryPostgresNodePortEndpoint()
	if err != nil {
		return err
	}
	defer cleanup()

	restore, err := b.configurePostgresForMigration(dbHost, dbPort)
	if err != nil {
		return err
	}

	defer func() { err = errors.Join(err, restore()) }()

	configPath, err := filepath.Abs(b.Env.InstallConfigPath)
	if err != nil {
		return fmt.Errorf("failed to resolve install config path: %w", err)
	}

	vaultPath, err := filepath.Abs(filepath.Join(b.Env.InstallConfig.Secrets.BaseDir, "prod.vault.yaml"))
	if err != nil {
		return fmt.Errorf("failed to resolve vault path: %w", err)
	}

	bundleDir, err := filepath.Abs(b.installerBundleDir)
	if err != nil {
		return fmt.Errorf("failed to resolve installer bundle path: %w", err)
	}

	if b.ageKeyPath == "" {
		return fmt.Errorf("age key path is not set; cannot pass private key to installer")
	}

	privKeyPath, err := filepath.Abs(b.ageKeyPath)
	if err != nil {
		return fmt.Errorf("failed to resolve age key path: %w", err)
	}

	configDir, err := filepath.Abs(filepath.Join(b.Env.InstallDir, "config"))
	if err != nil {
		return fmt.Errorf("failed to resolve local config directory: %w", err)
	}

	opts := b.localInstallCodesphereOptions(bundleDir, configPath, vaultPath, privKeyPath, configDir)
	commandEnv := env.NewEnv()

	dependencies := &codesphere.InstallCodesphereDepenciesCmd{Opts: opts, Env: commandEnv}

	if err := b.stlog.Substep("Install dependencies", func() error {
		return dependencies.Run(b.ctx)
	}); err != nil {
		return fmt.Errorf("oms install codesphere dependencies failed: %w", err)
	}

	// The dependencies phase installs ESO and publishes cs-vault. The operator
	// already uses the same Secret name, so it can keep pulling during handoff.
	if esoEnabled, configured, _ := unstructured.NestedBool(b.Env.InstallConfig.PcApps, "applications", "eso", "enabled"); (!configured || esoEnabled) &&
		!installer.IsStepSkipped(*b.Env.InstallConfig, opts.SkipSteps, installer.ArgoCDStep) {
		if err := b.stlog.Substep("Enable CloudNativePG vault-managed registry credentials", func() error {
			return b.reconcileCloudNativePGHelmChart(true)
		}); err != nil {
			return fmt.Errorf("enabling CloudNativePG vault-managed registry credentials: %w", err)
		}
	}

	platform := &codesphere.InstallCodespherePlatformCmd{Opts: opts, Env: commandEnv}

	if err := b.stlog.Substep("Install Codesphere", func() error {
		return platform.Run(b.ctx)
	}); err != nil {
		return fmt.Errorf("oms install codesphere platform failed: %w", err)
	}

	return nil
}

func (b *LocalBootstrapper) localInstallCodesphereOptions(bundleDir, configPath, vaultPath, privKeyPath, configDir string) *codesphere.InstallCodesphereOpts {
	return &codesphere.InstallCodesphereOpts{
		GlobalOptions:        &cmdutil.GlobalOptions{Verbose: b.Verbose},
		Package:              bundleDir,
		Configs:              []string{configPath},
		Vault:                vaultPath,
		PrivKey:              privKeyPath,
		VaultType:            string(vault.TypeSOPS),
		VaultSecretName:      vault.VaultSecretName,
		LocalComponents:      true,
		LocalConfigDir:       configDir,
		AutoApprove:          true,
		ArgoCDForceConflicts: true,
		CodesphereViaArgoCD:  b.Env.CodesphereViaArgoCD,
	}
}
