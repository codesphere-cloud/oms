// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// DefaultRegistryURL is the registry base used by local bootstrap.
const DefaultRegistryURL = installer.DefaultRegistryURL

func (e *CodesphereEnvironment) registryURL() (string, error) {
	registry, err := installer.NormalizeRegistry(e.RegistryURL)
	if err != nil {
		return "", fmt.Errorf("invalid local image registry: %w", err)
	}

	return registry, nil
}

// registrySettings resolves the primary registry and its matching credentials.
func (e *CodesphereEnvironment) registrySettings() (server, username, password string, err error) {
	server, err = e.registryURL()
	if err != nil {
		return "", "", "", err
	}

	// An explicit mirror takes precedence. Single-node GCP provides the
	// Codesphere registry and portal credentials in the config and vault.
	if server != DefaultRegistryURL || e.InstallConfig == nil {
		return server, e.RegistryUser, e.RegistryPassword, nil
	}

	for _, registry := range e.InstallConfig.AdditionalRegistries {
		if registry.Name != files.CodesphereRegistryName {
			continue
		}

		if registry.Registry == "" {
			return "", "", "", fmt.Errorf("host of additional registry %s is required", registry.Name)
		}

		server, err = installer.NormalizeRegistry(registry.Registry)
		if err != nil {
			return "", "", "", fmt.Errorf("resolve Codesphere registry: %w", err)
		}

		username, password, err = registry.Credentials(e.Vault)
		if err != nil {
			return "", "", "", fmt.Errorf("read Codesphere registry credentials: %w", err)
		}

		return server, username, password, nil
	}

	return server, e.RegistryUser, e.RegistryPassword, nil
}

func (e *CodesphereEnvironment) chartsRegistryURL() (string, error) {
	repository, _, _, err := e.prerequisiteChartRegistry()
	return repository, err
}

func (e *CodesphereEnvironment) prerequisiteChartRegistry() (repository, username, password string, err error) {
	server, username, password, err := e.registrySettings()
	if err != nil {
		return "", "", "", err
	}

	repository, err = installer.ChartRegistryURL(server)
	if err != nil {
		return "", "", "", fmt.Errorf("resolving chart registry URL: %w", err)
	}

	return repository, username, password, nil
}
