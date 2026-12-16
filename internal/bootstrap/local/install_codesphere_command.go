// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"
	"path/filepath"

	"github.com/codesphere-cloud/oms/cli/cmd/codesphere"
	cmdutil "github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
)

// RunInstallCodesphereCommand runs the dependency and platform phases after
// preparing the local cluster and its vault.
func (b *LocalBootstrapper) RunInstallCodesphereCommand() error {
	if b.Env.InstallVersion == "" && b.Env.InstallLocal == "" {
		return nil
	}

	if b.installerBundleDir == "" {
		return fmt.Errorf("installer bundle is not prepared")
	}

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

	// The bootstrap also keeps a user-facing vault alongside the installer vault.
	// Carry the credential selected by the dependencies phase into that copy.
	installerVault, err := vault.New(vault.TypeSOPS, vault.Options{Path: vaultPath, AgeKey: privKeyPath})
	if err != nil {
		return fmt.Errorf("open installer vault: %w", err)
	}

	updatedVault, err := installerVault.Load()
	if err != nil {
		return fmt.Errorf("read updated installer vault: %w", err)
	}

	if entry := updatedVault.GetSecret(files.SecretPostgresPassword); entry != nil {
		b.Env.Vault.SetSecret(*entry)

		if err := b.icg.WriteVault(b.Env.SecretsFilePath, true); err != nil {
			return fmt.Errorf("update bootstrap vault: %w", err)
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
