// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package files

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
)

// Deployment modes, storage engines, and generated StorageClasses used by config.yaml.
const (
	DeploymentClassic               = "classic"
	DeploymentInCluster             = "in-cluster"
	StorageExistingCSI              = "existing-csi"
	StorageRookCeph                 = "rook-ceph"
	StorageLocal                    = "local"
	LocalStorageClass               = "local-rwx"
	RookWorkspaceClass              = "codesphere"
	RookPostgresClass               = "codesphere-rbd"
	DefaultInClusterPostgresVersion = "18"
)

// DeploymentConfig selects how Codesphere resources are provisioned.
type DeploymentConfig struct {
	Mode    string                  `yaml:"mode"`
	Storage DeploymentStorageConfig `yaml:"storage,omitempty"`
}

// DeploymentStorageConfig selects a storage engine and the classes its consumers use.
type DeploymentStorageConfig struct {
	Engine                 string `yaml:"engine,omitempty"`
	Provider               string `yaml:"provider,omitempty"` // Legacy spelling of Engine.
	LocalPath              string `yaml:"localPath,omitempty"`
	RWOStorageClass        string `yaml:"rwoStorageClass,omitempty"`
	WorkspaceStorageClass  string `yaml:"workspaceStorageClass,omitempty"`
	PostgresStorageClass   string `yaml:"postgresStorageClass,omitempty"`
	PrometheusStorageClass string `yaml:"prometheusStorageClass,omitempty"`
	RookDevicePathFilter   string `yaml:"rookDevicePathFilter,omitempty"`
	KubeletDir             string `yaml:"kubeletDir,omitempty"`
}

// InCluster reports whether the install targets a prepared Kubernetes cluster.
func (c RootConfig) InCluster() bool {
	return c.Deployment != nil && c.Deployment.Mode == DeploymentInCluster
}

// UsesInClusterRook reports whether the Kubernetes-only install provisions its own Ceph cluster.
func (c RootConfig) UsesInClusterRook() bool {
	return c.InCluster() && c.Deployment.Storage.StorageEngine(StorageExistingCSI) == StorageRookCeph
}

// UsesExternalRook reports whether the cluster connects to Ceph hosts outside Kubernetes through
// the Rook external-cluster chart, which stays on unless rookExternalCluster disables it.
func (c RootConfig) UsesExternalRook() bool {
	return !c.InCluster() && (c.Cluster.RookExternalCluster == nil || c.Cluster.RookExternalCluster.Enabled)
}

// StorageEngine returns the configured engine, or the caller's default.
func (s DeploymentStorageConfig) StorageEngine(defaultEngine string) string {
	return cmp.Or(s.Engine, s.Provider, defaultEngine)
}

// ValidateLocalPath checks the optional path exported by the local NFS server.
func (s DeploymentStorageConfig) ValidateLocalPath() error {
	if s.LocalPath != "" && (!path.IsAbs(s.LocalPath) || path.Clean(s.LocalPath) == "/") {
		return fmt.Errorf("deployment.storage.localPath must be an absolute path below /")
	}

	return nil
}

// Validate checks that the selected deployment settings can be used together.
func (d *DeploymentConfig) Validate() error {
	if d == nil || d.Mode == "" || d.Mode == DeploymentClassic {
		return nil
	}

	if d.Mode != DeploymentInCluster {
		return fmt.Errorf("unknown deployment.mode %q", d.Mode)
	}

	if d.Storage.Engine != "" && d.Storage.Provider != "" && d.Storage.Engine != d.Storage.Provider {
		return fmt.Errorf("deployment.storage.engine %q conflicts with the legacy provider %q", d.Storage.Engine, d.Storage.Provider)
	}

	engine := d.Storage.StorageEngine(StorageExistingCSI)
	if engine != StorageLocal && d.Storage.LocalPath != "" {
		return fmt.Errorf("deployment.storage.localPath requires the local storage engine")
	}

	switch engine {
	case StorageExistingCSI:
		return nil
	case StorageLocal:
		return d.Storage.ValidateLocalPath()
	case StorageRookCeph:
		if d.Storage.RookDevicePathFilter == "" {
			return fmt.Errorf("deployment.storage.rookDevicePathFilter is required for rook-ceph")
		}

		_, err := regexp.Compile(d.Storage.RookDevicePathFilter)
		if err != nil {
			return fmt.Errorf("invalid deployment.storage.rookDevicePathFilter: %w", err)
		}

		return nil
	default:
		return fmt.Errorf("unknown deployment.storage.engine %q", engine)
	}
}
