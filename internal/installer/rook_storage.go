// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"time"

	"github.com/codesphere-cloud/oms/internal/util"
)

const (
	rookStorageNamespace    = "rook-ceph"
	rookStorageChartRepo    = "https://charts.rook.io/release"
	rookStorageChartVersion = "v1.19.6"
)

// RookStorageConfig describes the disks and CSI classes for an in-cluster Ceph installation.
type RookStorageConfig struct {
	WorkspaceStorageClass string
	PostgresStorageClass  string
	DevicePathFilter      string
	KubeletDir            string
}

// Rook class names used when the caller leaves the names unset.
const (
	RookWorkspaceClass = "codesphere"
	RookPostgresClass  = "codesphere-rbd"
)

// InstallRookOperator reconciles the upstream operator for both bootstrap modes.
func InstallRookOperator(ctx context.Context, helm HelmClient, kubeletDir string, values map[string]any) error {
	if kubeletDir != "" {
		overrides := map[string]any{"csi": map[string]any{"kubeletDirPath": kubeletDir}}
		values = util.DeepMergeMaps(util.DeepMergeMaps(nil, values), overrides)
	}

	return installRookChart(ctx, helm, ChartConfig{ChartName: "rook-ceph", Values: values})
}

func installRookChart(ctx context.Context, helm HelmClient, chart ChartConfig) error {
	chart.ReleaseName = chart.ChartName
	chart.RepoURL = rookStorageChartRepo
	chart.Namespace = rookStorageNamespace
	chart.Version = rookStorageChartVersion
	chart.Timeout = 30 * time.Minute

	return InstallPrerequisiteChart(ctx, helm, chart, "", "")
}

// InstallRookStorage installs the operator and a cluster with dedicated OSD devices and no RGW.
func InstallRookStorage(ctx context.Context, helm HelmClient, storage RookStorageConfig) error {
	if storage.DevicePathFilter == "" {
		return fmt.Errorf("a Rook device path filter is required")
	}

	if _, err := regexp.Compile(storage.DevicePathFilter); err != nil {
		return fmt.Errorf("invalid Rook device path filter: %w", err)
	}

	storage.WorkspaceStorageClass = cmp.Or(storage.WorkspaceStorageClass, RookWorkspaceClass)

	storage.PostgresStorageClass = cmp.Or(storage.PostgresStorageClass, RookPostgresClass)
	if storage.WorkspaceStorageClass == storage.PostgresStorageClass {
		return fmt.Errorf("Rook-Ceph requires distinct CephFS and RBD StorageClass names")
	}

	if err := InstallRookOperator(ctx, helm, storage.KubeletDir, nil); err != nil {
		return err
	}

	return installRookChart(ctx, helm, ChartConfig{
		ChartName:          "rook-ceph-cluster",
		ValuesFromDefaults: rookStorageValues(storage),
	})
}

// Keep Rook's pinned pool definitions, replication, reclaim policy, and CSI
// parameters. Helm replaces lists, so patch the chart's pool entries in place
// on a copy instead of constructing a second copy of the upstream defaults.
func rookStorageValues(storage RookStorageConfig) func(map[string]any) (map[string]any, error) {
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
				"useAllNodes": true, "useAllDevices": false, "devicePathFilter": storage.DevicePathFilter,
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
