// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
)

// GenerateSecrets fills in the secrets the vault does not have yet. sshKeyType selects the type
// of SSH keys generated for it.
func (g *InstallConfig) GenerateSecrets(sshKeyType secrets.SSHKeyType) error {
	if g.Vault == nil {
		g.Vault = &files.InstallVault{}
	}

	if err := secrets.EnsureSecrets(g.Vault, g.Config, sshKeyType); err != nil {
		return fmt.Errorf("ensure secrets: %w", err)
	}

	return nil
}

// PrepareProfileVault removes generation markers whose matching certificates or
// public keys are absent from a fresh profile. It returns saved PostgreSQL
// credentials to restore after generation, which writes passwords and keys together.
func PrepareProfileVault(vault *files.InstallVault, pg *files.PostgresConfig) []files.SecretEntry {
	vault.RemoveSecret(files.SecretSelfSignedCaKeyPem)
	vault.RemoveSecret(files.SecretCephSSHPrivateKey)

	if pg.Primary == nil || pg.Mode == files.PostgresModeInCluster {
		return nil
	}

	var passwords []files.SecretEntry

	for _, name := range []string{files.SecretPostgresPassword, files.SecretPostgresReplicaPassword} {
		if entry := vault.GetSecret(name); entry != nil {
			passwords = append(passwords, *entry)
		}
	}

	vault.RemoveSecret(files.SecretPostgresPassword)

	return passwords
}
