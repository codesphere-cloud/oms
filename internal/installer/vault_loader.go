// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
)

// ResolveVaultPath returns the explicit vault path or falls back to
// prod.vault.yaml in the config's secrets baseDir.
func ResolveVaultPath(vaultPath string, config files.RootConfig) (string, error) {
	if strings.TrimSpace(vaultPath) != "" {
		return vaultPath, nil
	}

	if strings.TrimSpace(config.Secrets.BaseDir) == "" {
		return "", fmt.Errorf("vault path is not set and config.yaml secrets.baseDir is empty")
	}

	return filepath.Join(config.Secrets.BaseDir, "prod.vault.yaml"), nil
}

// LoadInstallVault loads the selected vault implementation from vaultPath, or from
// prod.vault.yaml below config.yaml's secrets.baseDir when vaultPath is empty.
func LoadInstallVault(vaultPath, privKey, vaultType string, cfg files.RootConfig) (*files.InstallVault, error) {
	resolvedPath, err := ResolveVaultPath(vaultPath, cfg)
	if err != nil {
		return nil, err
	}

	store, err := vault.NewFromString(vaultType, vault.Options{Path: resolvedPath, AgeKey: privKey})
	if err != nil {
		return nil, fmt.Errorf("failed to initialize vault backend: %w", err)
	}

	data, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load vault %s: %w", resolvedPath, err)
	}

	return data, nil
}
