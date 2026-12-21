// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

// DefaultRegistryURL is the public registry base for Codesphere artifacts.
const DefaultRegistryURL = "ghcr.io"

// CodesphereRegistryURL is the Codesphere registry that Codesphere images are migrating to from GHCR.
const CodesphereRegistryURL = "registry.codesphere.com"

// CodesphereRegistryUsername is the registry username used with an OMS Portal API key.
const CodesphereRegistryUsername = "oms-gcp-bootstrap@codesphere.com"

// codesphereRepository is the repository path below which Codesphere images and charts live.
const codesphereRepository = "codesphere-cloud/"

// NormalizeRegistry resolves the default and validates a scheme-free registry base.
// Registry bases may include a port and repository path.
func NormalizeRegistry(base string) (string, error) {
	if base == "" {
		return DefaultRegistryURL, nil
	}

	if strings.Contains(base, "://") || strings.HasPrefix(base, "//") {
		return "", fmt.Errorf("registry URL must not include a scheme or leading //")
	}

	registry, err := url.Parse("//" + base)
	if err != nil {
		return "", fmt.Errorf("parse image registry: %w", err)
	}

	if registry.Host == "" || registry.User != nil || registry.RawQuery != "" || registry.Fragment != "" {
		return "", fmt.Errorf("registry must contain a host and optional port and repository path")
	}

	normalized := strings.TrimRight(strings.TrimPrefix(registry.JoinPath().String(), "//"), "/")
	if _, err := name.ParseReference(normalized+"/"+codesphereRepository+"registry-probe:admission", name.StrictValidation); err != nil {
		return "", fmt.Errorf("invalid image registry %q: %w", normalized, err)
	}

	return normalized, nil
}
