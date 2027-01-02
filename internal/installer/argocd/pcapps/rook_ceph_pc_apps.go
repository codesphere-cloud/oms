// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package pcapps provides app specific logic to configure apps that are part of the pc-applications.
package pcapps

import (
	"context"
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// RookCeph is the key of the published operator chart in pc-applications and the BOM.
const RookCeph = "rook-ceph"

// RookCephCluster is the chart key and the Application name used by OMS for internal Rook.
const RookCephCluster = "rook-ceph-cluster"

// RookClusterPcAppsValues opts into the disabled-by-default Rook cluster entry for internal Rook.
func RookClusterPcAppsValues(ctx context.Context, config files.RootConfig, vault *files.InstallVault, packageBOM *bom.Config) (files.ChartValues, error) {
	if !config.UsesInClusterRook() {
		return nil, nil
	}

	chart, ok := packageBOM.GetChart(RookCephCluster)
	if !ok {
		return nil, fmt.Errorf("in-cluster Rook requires an installer package with rook-ceph-cluster in pc-applications")
	}

	if _, ok := packageBOM.GetChart(RookCeph); !ok {
		return nil, fmt.Errorf("in-cluster Rook requires an installer package with the Rook operator chart in pc-applications")
	}

	clusterValues, err := installer.LoadRookClusterValues(ctx, config, vault, chart)
	if err != nil {
		return nil, fmt.Errorf("load Rook chart values: %w", err)
	}

	return files.ChartValues{"applications": files.ChartValues{
		RookCephCluster: files.ChartValues{
			"enabled": true,
			// Use the original name so retries can reuse the existing Application.
			"applicationName": RookCephCluster,
			"valuesObject":    clusterValues,
		},
	}}, nil
}

// RookCephPcAppsValues derives the pc-applications values for the Rook operator,
// so distributions with a non-default kubelet root get working CSI mounts.
// The Codesphere rook-ceph chart wraps upstream Rook as the `rook-ceph` sub-chart, so the CSI settings have to be
// nested below the chart values (`valuesObject`) of the application and the sub-chart name.
// They are the base of the pc-apps values: an explicit `pcApps` block in config.yaml and any --pc-apps-values file
// still override them.
// Returns nil when no related value is set, leaving the chart default's untouched.
func RookCephPcAppsValues(config *files.RootConfig) files.ChartValues {
	application := files.ChartValues{}

	kubeletDir := config.Ceph.CsiKubeletDir
	if config.UsesInClusterRook() {
		kubeletDir = config.Deployment.Storage.KubeletDir
		application["applicationName"] = RookCeph
		application["createNamespace"] = true
		// Create the operator and cluster-config in the same wave so the operator
		// can start when Reflector mirrors docker-regcred into rook-ceph.
		application["syncWave"] = 0
	}

	if kubeletDir != "" {
		application["valuesObject"] = files.ChartValues{
			RookCeph: files.ChartValues{
				"csi": files.ChartValues{"kubeletDirPath": kubeletDir},
			},
		}
	}

	if len(application) == 0 {
		return nil
	}

	return files.ChartValues{"applications": files.ChartValues{RookCeph: application}}
}
