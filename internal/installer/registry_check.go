// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// RegistryErrors lists what an installation lacks to pull its charts and images: registry.server
// in config.yaml, and the registryUsername and registryPassword secrets in the vault.
func RegistryErrors(config *files.RootConfig, vault *files.InstallVault) []string {
	var errors []string
	if config.Registry == nil || config.Registry.Server == "" {
		errors = append(errors, "registry.server is required: every Helm chart and container image is pulled from it")
	}

	for _, name := range []string{files.SecretRegistryUsername, files.SecretRegistryPassword} {
		if secret := vault.GetSecret(name); secret == nil || secret.Fields == nil || secret.Fields.Password == "" {
			errors = append(errors, fmt.Sprintf("vault secret %s for registry.server is missing or empty", name))
		}
	}

	return errors
}
