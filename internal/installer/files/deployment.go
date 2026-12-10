// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package files

import "fmt"

// Deployment mode and storage provider names used by config.yaml.
const (
	DeploymentClassic               = "classic"
	DeploymentInCluster             = "in-cluster"
	StorageExistingCSI              = "existing-csi"
	DefaultInClusterPostgresVersion = "18.7"
)

// DeploymentConfig selects how Codesphere resources are provisioned.
type DeploymentConfig struct {
	Mode    string                  `yaml:"mode"`
	Storage DeploymentStorageConfig `yaml:"storage,omitempty"`
}

// DeploymentStorageConfig selects a provisioner and storage classes.
type DeploymentStorageConfig struct {
	Provider               string `yaml:"provider,omitempty"`
	WorkspaceStorageClass  string `yaml:"workspaceStorageClass,omitempty"`
	PostgresStorageClass   string `yaml:"postgresStorageClass,omitempty"`
	PrometheusStorageClass string `yaml:"prometheusStorageClass,omitempty"`
}

// K8sManagedPostgresConfig overrides the CNPG cluster defaults.
type K8sManagedPostgresConfig struct {
	Version             string            `yaml:"version,omitempty"`
	Instances           int               `yaml:"instances,omitempty"`
	StorageSize         string            `yaml:"storageSize,omitempty"`
	Requests            map[string]string `yaml:"requests,omitempty"`
	Limits              map[string]string `yaml:"limits,omitempty"`
	SynchronousReplicas *int              `yaml:"synchronousReplicas,omitempty"`
	PodAntiAffinityType string            `yaml:"podAntiAffinityType,omitempty"`
	StorageClass        string            `yaml:"storageClass,omitempty"`
}

// InCluster reports whether the install targets a prepared Kubernetes cluster.
func (c RootConfig) InCluster() bool {
	return c.Deployment != nil && c.Deployment.Mode == DeploymentInCluster
}

// StorageProvider defaults to existing CSI drivers.
func (d *DeploymentConfig) StorageProvider() string {
	if d.Storage.Provider == "" {
		return StorageExistingCSI
	}

	return d.Storage.Provider
}

// Validate checks that the selected deployment settings can be used together.
func (d *DeploymentConfig) Validate() error {
	if d == nil || d.Mode == "" || d.Mode == DeploymentClassic {
		return nil
	}

	if d.Mode != DeploymentInCluster {
		return fmt.Errorf("unknown deployment.mode %q", d.Mode)
	}

	if d.StorageProvider() != StorageExistingCSI {
		return fmt.Errorf("unknown deployment.storage.provider %q", d.Storage.Provider)
	}

	return nil
}
