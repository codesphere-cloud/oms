// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
)

// FluxMinInstallVersion is the first release the bootstrap enables Flux for. It must not go below
// v1.114.0: older pc-applications charts don't define flux2, so enabling it there would create an
// ArgoCD Application without a chart.
const FluxMinInstallVersion = "v1.118.0"

// DefaultCodesphereDeployConfig returns a fresh copy of the default Codesphere
// deployConfig used by the wizard and bootstrap flows.
func DefaultCodesphereDeployConfig() files.DeployConfig {
	return files.DeployConfig{
		Images: map[string]files.ImageConfig{
			"ubuntu-24.04": {
				Name:           "Ubuntu 24.04",
				SupportedUntil: "2028-05-31",
				Flavors: map[string]files.FlavorConfig{
					"default": {
						Image: files.ImageRef{
							BomRef: "workspace-agent-24.04",
						},
						Pool: map[int]int{
							1: 0,
							2: 0,
							3: 0,
						},
					},
				},
			},
		},
	}
}

// DefaultCodespherePlans returns a fresh copy of the default Codesphere plans
// used by the wizard and bootstrap flows.
func DefaultCodespherePlans() files.PlansConfig {
	return files.PlansConfig{
		HostingPlans: map[int]files.HostingPlan{
			1: {
				CPUTenth:      20,
				GPUParts:      0,
				MemoryMb:      4096,
				StorageMb:     20480,
				TempStorageMb: 1024,
			},
			2: {
				CPUTenth:      40,
				GPUParts:      0,
				MemoryMb:      8192,
				StorageMb:     40960,
				TempStorageMb: 1024,
			},
			3: {
				CPUTenth:      80,
				GPUParts:      0,
				MemoryMb:      16384,
				StorageMb:     40960,
				TempStorageMb: 1024,
			},
		},
		WorkspacePlans: map[int]files.WorkspacePlan{
			1: {
				Name:          "Standard",
				HostingPlanID: 1,
				MaxReplicas:   3,
				OnDemand:      true,
			},
			2: {
				Name:          "Big",
				HostingPlanID: 2,
				MaxReplicas:   3,
				OnDemand:      true,
			},
			3: {
				Name:          "Pro",
				HostingPlanID: 3,
				MaxReplicas:   3,
				OnDemand:      true,
			},
		},
	}
}

const (
	urlShortenerMinInstallVersion = "v1.106.0"
	clickhouseMinInstallVersion   = "v1.119.0"
	documentDBMinInstallVersion   = "v1.119.0"
)

// Managed-service backend keys in pc-applications values.
const (
	MsBackendK8s        = "ms-backend-k8s"
	MsBackendClickHouse = "ms-backend-clickhouse"
	MsBackendPostgres   = "ms-backend-postgres"
)

// StandardManagedServiceFlags enables the workspace integrations used by the bootstrap catalog.
var StandardManagedServiceFlags = []string{
	"headless-services",
	"vcluster",
	"vcluster-helm-integration",
	"custom-service-image",
	"ms-in-ls",
}

// ApplyManagedServiceDefaults adds the bootstrap service catalog and backend settings.
// Explicit catalog and application overrides take precedence.
func ApplyManagedServiceDefaults(config *files.RootConfig, version string) {
	if config.Codesphere.ManagedServices == nil {
		config.Codesphere.ManagedServices = []files.ManagedServiceConfig{
			{Name: "postgres", SchemaVersion: "v1"},
			{Name: "babelfish", SchemaVersion: "v1"},
			{Name: "s3", SchemaVersion: "v1"},
			{Name: "virtual-k8s", SchemaVersion: "v1"},
			{Name: "ferretdb", SchemaVersion: "v0"},
			{Name: "opensearch", SchemaVersion: "v0"},
			{Name: "valkey", SchemaVersion: "v0"},
			{Name: "rabbitmq", SchemaVersion: "v0"},
		}
		if util.InstallVersionAtLeast(version, urlShortenerMinInstallVersion) {
			config.Codesphere.ManagedServices = append(config.Codesphere.ManagedServices, files.ManagedServiceConfig{Name: "url-shortener", SchemaVersion: "v0"})
		}

		if util.InstallVersionAtLeast(version, clickhouseMinInstallVersion) {
			config.Codesphere.ManagedServices = append(config.Codesphere.ManagedServices, files.ManagedServiceConfig{Name: "clickhouse", SchemaVersion: "v1beta1"})
		}

		if util.InstallVersionAtLeast(version, documentDBMinInstallVersion) {
			config.Codesphere.ManagedServices = append(config.Codesphere.ManagedServices, files.ManagedServiceConfig{Name: "documentdb", SchemaVersion: "v1beta1"})
		}
	}

	applications := map[string]any{}
	if util.InstallVersionAtLeast(version, documentDBMinInstallVersion) {
		applications[MsBackendPostgres] = map[string]any{"valuesObject": map[string]any{
			"documentdb": map[string]any{"enabled": true},
		}}
	}

	defaults := files.ChartValues{"applications": applications}

	if config.InCluster() {
		storage := DeploymentStorageClasses(config.Deployment.Storage)
		rwoClass := cmp.Or(storage.RWOStorageClass, storage.PostgresStorageClass)
		defaults = util.DeepMergeMaps(defaults, ManagedServiceStorageValues(rwoClass, storage.PostgresStorageClass))
	}

	config.PcApps = util.DeepMergeMaps(defaults, config.PcApps)
}

// PcAppsDependencyDefaults deploys the standard platform dependencies independently of feature flags.
func PcAppsDependencyDefaults(version string) files.ChartValues {
	applications := VirtualMachineAppDefaults()
	applications["rabbitmq-operator"] = map[string]any{"enabled": true}
	applications[MsBackendK8s] = map[string]any{"enabled": true}
	applications["ms-backend-opensearch"] = map[string]any{"enabled": true}

	if util.InstallVersionAtLeast(version, FluxMinInstallVersion) {
		applications["flux2"] = map[string]any{"enabled": true}
	}

	if util.InstallVersionAtLeast(version, clickhouseMinInstallVersion) {
		applications[MsBackendClickHouse] = map[string]any{"enabled": true}
	}

	return files.ChartValues{"applications": applications}
}

// VirtualMachineAppDefaults enables KubeVirt and CDI for VM image import and DataVolumes.
func VirtualMachineAppDefaults() map[string]any {
	return map[string]any{
		"kubevirt-operator": map[string]any{"enabled": true},
		"kubevirt-cr":       map[string]any{"enabled": true},
		"cdi-operator":      map[string]any{"enabled": true},
		"cdi-cr":            map[string]any{"enabled": true},
	}
}

// ManagedServiceStorageValues sets the in-cluster RWO defaults for managed service charts.
func ManagedServiceStorageValues(rwoClass, postgresClass string) map[string]any {
	applications := map[string]any{}
	if postgresClass != "" {
		applications[MsBackendPostgres] = map[string]any{"valuesObject": map[string]any{"storageClass": postgresClass}}
	}

	if rwoClass != "" {
		applications[MsBackendK8s] = map[string]any{"valuesObject": map[string]any{"storageClass": rwoClass}}
		applications[MsBackendClickHouse] = map[string]any{"valuesObject": map[string]any{
			"workload": map[string]any{"storageClass": rwoClass},
		}}
	}

	if len(applications) == 0 {
		return nil
	}

	return map[string]any{"applications": applications}
}
