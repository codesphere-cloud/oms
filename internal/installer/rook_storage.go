// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
)

const (
	rookStorageNamespace    = "rook-ceph"
	rookStorageChartRepo    = "https://charts.rook.io/release"
	rookStorageChartVersion = "v1.19.6"
)

// InstallRookStorage installs the operator and a cluster with dedicated OSD devices and no RGW.
func InstallRookStorage(ctx context.Context, helm HelmClient, storage files.DeploymentStorageConfig) error {
	operatorValues := map[string]any{}
	if storage.KubeletDir != "" {
		operatorValues["csi"] = map[string]any{"kubeletDirPath": storage.KubeletDir}
	}

	charts := []ChartConfig{
		{ReleaseName: "rook-ceph", ChartName: "rook-ceph", Values: operatorValues},
		{ReleaseName: "rook-ceph-cluster", ChartName: "rook-ceph-cluster", Values: rookStorageValues(storage)},
	}
	for _, chart := range charts {
		chart.RepoURL = rookStorageChartRepo
		chart.Namespace = rookStorageNamespace
		chart.Version = rookStorageChartVersion
		chart.Timeout = 30 * time.Minute

		chart.CreateNamespace = true
		if err := helm.UpgradeChart(ctx, chart, UpgradeChartOptions{InstallIfNotExist: true}); err != nil {
			return fmt.Errorf("install %s: %w", chart.ChartName, err)
		}
	}

	return nil
}

func rookStorageValues(storage files.DeploymentStorageConfig) map[string]any {
	return map[string]any{
		"cephClusterSpec": map[string]any{
			"storage": map[string]any{
				"useAllNodes": true, "useAllDevices": false, "devicePathFilter": storage.RookDevicePathFilter,
			},
		},
		"cephObjectStores": []any{},
		"cephBlockPools": []any{
			map[string]any{
				"name": "replicapool",
				"spec": map[string]any{"failureDomain": "host", "replicated": map[string]any{"size": 3}},
				"storageClass": rookStorageClass(storage.PostgresStorageClass, "rbd", map[string]any{
					"imageFormat": "2", "imageFeatures": "layering",
				}),
			},
		},
		"cephFileSystems": []any{
			map[string]any{
				"name": "ceph-filesystem",
				"spec": map[string]any{
					"metadataPool": map[string]any{"replicated": map[string]any{"size": 3}},
					"dataPools": []any{map[string]any{
						"name": "data0", "failureDomain": "host", "replicated": map[string]any{"size": 3},
					}},
					"metadataServer": map[string]any{"activeCount": 1, "activeStandby": true},
				},
				"storageClass": rookStorageClass(storage.WorkspaceStorageClass, "cephfs", map[string]any{"pool": "data0"}),
			},
		},
	}
}

func rookStorageClass(name, driver string, options map[string]any) map[string]any {
	class := map[string]any{
		"enabled": true, "isDefault": false, "name": name, "allowVolumeExpansion": true,
		"volumeBindingMode": "Immediate", "reclaimPolicy": "Delete",
	}
	if pool, ok := options["pool"]; ok {
		class["pool"] = pool

		delete(options, "pool")
	}

	for _, operation := range []string{"provisioner", "controller-expand", "controller-publish", "node-stage"} {
		suffix := "provisioner"
		if operation == "node-stage" {
			suffix = "node"
		}

		prefix := "csi.storage.k8s.io/" + operation + "-secret-"
		options[prefix+"name"] = "rook-csi-" + driver + "-" + suffix
		options[prefix+"namespace"] = rookStorageNamespace
	}

	options["csi.storage.k8s.io/fstype"] = "ext4"
	class["parameters"] = options

	return class
}
