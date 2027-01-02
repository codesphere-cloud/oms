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
	var problems []string
	if config.Registry == nil || config.Registry.Server == "" {
		problems = append(problems, "registry.server is required: every Helm chart and container image is pulled from it")
	}

	for _, name := range []string{files.SecretRegistryUsername, files.SecretRegistryPassword} {
		if vault.Password(name) == "" {
			problems = append(problems, fmt.Sprintf("vault secret %s for registry.server is missing or empty", name))
		}
	}

	return problems
}
