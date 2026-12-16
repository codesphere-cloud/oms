// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"maps"
	"path"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
	"github.com/distribution/reference"
	rookcephv1 "github.com/rook/rook/pkg/apis/ceph.rook.io/v1"
	"helm.sh/helm/v4/pkg/action"
	chartutil "helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/loader"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	rookStorageNamespace = "rook-ceph"
	rookClusterSubchart  = "rook-ceph-cluster"
	rookFilesystemName   = "ceph-filesystem"
	rookReadyTimeout     = 30 * time.Minute
)

// LoadRookClusterValues reads the pools bundled with the chart pinned by the installer package.
func LoadRookClusterValues(ctx context.Context, cfg files.RootConfig, vault *files.InstallVault, chart reference.NamedTagged) (map[string]any, error) {
	repository, username, password, err := PrerequisiteChartRegistry(cfg, vault)
	if err != nil {
		return nil, err
	}

	defaults, err := loadRookChartDefaults(ctx, ChartConfig{
		ChartName: "oci://" + repository + "/" + path.Base(reference.Path(chart)),
		Namespace: rookStorageNamespace, Version: chart.Tag(),
	}, username, password)
	if err != nil {
		return nil, err
	}

	return RookClusterValues(cfg.Deployment.Storage, defaults)
}

func loadRookChartDefaults(ctx context.Context, chart ChartConfig, username, password string) (map[string]any, error) {
	helm := &helmClient{defaultNamespace: chart.Namespace}

	err := LoginChartRegistry(ctx, helm, chart.ChartName, username, password)
	if err != nil {
		return nil, err
	}

	helmEnv, err := helm.newHelmEnv(chart.Namespace)
	if err != nil {
		return nil, err
	}

	action := action.NewInstall(helmEnv.actionConfig)
	action.Version = chart.Version

	path, err := action.LocateChart(chart.ChartName, helmEnv.settings)
	if err != nil {
		return nil, fmt.Errorf("locate Codesphere Rook chart: %w", err)
	}

	loaded, err := loader.Load(path)
	if err != nil {
		return nil, fmt.Errorf("load Codesphere Rook chart: %w", err)
	}

	defaults, err := chartutil.MergeValues(loaded, nil)
	if err != nil {
		return nil, fmt.Errorf("merge bundled Rook chart defaults: %w", err)
	}

	return defaults, nil
}

// WaitForRookCluster waits for the cluster that serves the Rook CSI StorageClasses.
func WaitForRookCluster(ctx context.Context, kube client.Reader) error {
	key := client.ObjectKey{Namespace: rookStorageNamespace, Name: rookStorageNamespace}

	var status rookcephv1.ClusterStatus

	err := wait.PollUntilContextTimeout(ctx, 5*time.Second, rookReadyTimeout, true, func(ctx context.Context) (bool, error) {
		cluster := &rookcephv1.CephCluster{}

		err := kube.Get(ctx, key, cluster)
		if err != nil {
			if apimeta.IsNoMatchError(err) {
				return false, nil
			}

			return false, client.IgnoreNotFound(err)
		}

		status = cluster.Status

		if !isRookCephClusterReady(cluster) {
			return false, nil
		}

		filesystem := &rookcephv1.CephFilesystem{}
		fsKey := client.ObjectKey{Namespace: rookStorageNamespace, Name: rookFilesystemName}

		err = kube.Get(ctx, fsKey, filesystem)
		if err != nil {
			return false, client.IgnoreNotFound(err)
		}

		return filesystem.Status != nil && filesystem.Status.Phase == rookcephv1.ConditionReady, nil
	})
	if err != nil {
		return fmt.Errorf("wait for Rook cluster %s (phase=%q, state=%q, message=%q): %w", key, status.Phase, status.State, status.Message, err)
	}

	return nil
}

// RookClusterValues keeps the bundled pool definitions, replication, and CSI parameters.
// Helm replaces lists, so change the StorageClass settings on copies of the pool entries.
func RookClusterValues(storage files.DeploymentStorageConfig, defaults map[string]any) (map[string]any, error) {
	clusterDefaults, _ := defaults[rookClusterSubchart].(map[string]any)

	block, err := rookPoolValues(clusterDefaults, "cephBlockPools", "replicapool", files.RookPostgresClass)
	if err != nil {
		return nil, err
	}

	filesystem, err := rookPoolValues(clusterDefaults, "cephFileSystems", rookFilesystemName, files.RookWorkspaceClass)
	if err != nil {
		return nil, err
	}

	return map[string]any{rookClusterSubchart: map[string]any{
		"cephClusterSpec": map[string]any{"storage": map[string]any{
			"useAllNodes": true, "useAllDevices": false, "devicePathFilter": storage.RookDevicePathFilter,
		}},
		"cephBlockPools":   []any{block},
		"cephFileSystems":  []any{filesystem},
		"cephObjectStores": []any{},
	}}, nil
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

func isRookCephClusterReady(cluster *rookcephv1.CephCluster) bool {
	if cluster == nil {
		return false
	}

	for _, condition := range cluster.Status.Conditions {
		if condition.Type == rookcephv1.ConditionReady && condition.Status == corev1.ConditionTrue {
			return true
		}
	}

	return cluster.Status.Phase == rookcephv1.ConditionReady
}
