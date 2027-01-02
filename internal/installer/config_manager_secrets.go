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
