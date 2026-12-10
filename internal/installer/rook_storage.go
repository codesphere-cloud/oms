// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
)

const (
	rookStorageNamespace    = "rook-ceph"
	rookStorageChartRepo    = "https://charts.rook.io/release"
	rookStorageChartVersion = "v1.19.6"
)

// RookOperatorChart is the pinned operator shared by both bootstrap modes.
func RookOperatorChart(values map[string]any) ChartConfig {
	return ChartConfig{ReleaseName: "rook-ceph", ChartName: "rook-ceph", RepoURL: rookStorageChartRepo,
		Namespace: rookStorageNamespace, Version: rookStorageChartVersion, Values: values}
}

// InstallRookStorage installs the operator and a cluster with dedicated OSD devices and no RGW.
func InstallRookStorage(ctx context.Context, helm HelmClient, storage files.DeploymentStorageConfig) error {
	operatorValues := map[string]any{}
	if storage.KubeletDir != "" {
		operatorValues["csi"] = map[string]any{"kubeletDirPath": storage.KubeletDir}
	}

	for _, chart := range []ChartConfig{
		RookOperatorChart(operatorValues),
		{ReleaseName: "rook-ceph-cluster", ChartName: "rook-ceph-cluster", RepoURL: rookStorageChartRepo,
			Namespace: rookStorageNamespace, Version: rookStorageChartVersion, ValuesFromDefaults: rookStorageValues(storage)},
	} {
		chart.Timeout = 30 * time.Minute
		if err := InstallPrerequisiteChart(ctx, helm, chart, "", ""); err != nil {
			return err
		}
	}

	return nil
}

// Keep Rook's pinned pool definitions, replication, reclaim policy, and CSI
// parameters. Helm replaces lists, so patch the chart's pool entries in place
// on a copy instead of constructing a second copy of the upstream defaults.
func rookStorageValues(storage files.DeploymentStorageConfig) func(map[string]any) (map[string]any, error) {
	return func(defaults map[string]any) (map[string]any, error) {
		block, err := rookPoolValues(defaults, "cephBlockPools", "replicapool", storage.PostgresStorageClass)
		if err != nil {
			return nil, err
		}

		filesystem, err := rookPoolValues(defaults, "cephFileSystems", "ceph-filesystem", storage.WorkspaceStorageClass)
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"cephClusterSpec": map[string]any{"storage": map[string]any{
				"useAllNodes": true, "useAllDevices": false, "devicePathFilter": storage.RookDevicePathFilter,
			}},
			"cephBlockPools":   []any{block},
			"cephFileSystems":  []any{filesystem},
			"cephObjectStores": []any{},
		}, nil
	}
}

func rookPoolValues(defaults map[string]any, key, poolName, className string) (map[string]any, error) {
	pools, ok := defaults[key].([]any)
	if !ok || len(pools) != 1 {
		return nil, fmt.Errorf("expected one default Rook pool in %s", key)
	}

	pool, ok := pools[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid default Rook pool in %s", key)
	}

	class, ok := pool["storageClass"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing default Rook StorageClass in %s", key)
	}

	result := maps.Clone(pool)
	result["name"] = poolName
	result["storageClass"] = util.DeepMergeMaps(maps.Clone(class), map[string]any{
		"name": className, "isDefault": false,
	})

	return result, nil
}
