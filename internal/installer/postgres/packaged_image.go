// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const postGISImagePath = "/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis"

// PreparePackagedImage selects the package's PostGIS image before creating a new cluster.
func (b *Database) PreparePackagedImage(pm installer.PackageManager, registry *files.RegistryConfig, version string) error {
	cluster := &cnpgv1.Cluster{}

	err := b.KubeClient.Get(b.Context, client.ObjectKey{Name: ClusterName, Namespace: Namespace}, cluster)
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) && !apimeta.IsNoMatchError(err) {
		return fmt.Errorf("look up masterdata cluster: %w", err)
	}

	b.ImageName, err = PackagedImage(pm, registry, version)

	return err
}

// PackagedImage resolves the same PostGIS image from the configured registry or the default Codesphere registry.
func PackagedImage(pm installer.PackageManager, registry *files.RegistryConfig, version string) (string, error) {
	server := installer.CodesphereRegistryURL
	if registry != nil && registry.Server != "" {
		server = registry.Server
	}

	artifacts, err := installer.ReadPackageArtifacts(pm, server)
	if err != nil {
		return "", fmt.Errorf("read package images: %w", err)
	}

	return selectPackagedImage(artifacts, version)
}

func selectPackagedImage(artifacts []installer.PackageArtifact, version string) (string, error) {
	if version == "" {
		version = files.DefaultInClusterPostgresVersion
	}

	var latest *semver.Version

	var image string

	for _, artifact := range artifacts {
		source, digest, pinned := strings.Cut(artifact.Source, "@")

		repository, foundTag, ok := strings.Cut(source, postGISImagePath+":")
		if !ok || (repository != installer.DefaultRegistryURL && repository != installer.CodesphereRegistryURL) {
			continue
		}

		pgVersion, _, ok := strings.Cut(foundTag, "-")
		if !ok || (pgVersion != version && !strings.HasPrefix(pgVersion, version+".")) {
			continue
		}

		candidate, err := semver.NewVersion(foundTag)
		if err != nil || (latest != nil && !candidate.GreaterThan(latest)) {
			continue
		}

		latest = candidate

		image = artifact.Destination
		if pinned {
			image += "@" + digest
		}
	}

	if image == "" {
		return "", fmt.Errorf("installer package has no CNPG PostGIS image for PostgreSQL %s", version)
	}

	return image, nil
}
