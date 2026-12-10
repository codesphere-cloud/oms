// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"context"

	"github.com/codesphere-cloud/oms/internal/installer"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("Rook storage", func() {
	It("configures the CSI kubelet path alongside caller-provided operator tuning", func(ctx SpecContext) {
		helm := installer.NewMockHelmClient(GinkgoT())
		values := map[string]any{
			"priorityClassName": "system-cluster-critical",
			"csi":               map[string]any{"csiRBDPluginResource": "local-tuning"},
		}

		helm.EXPECT().FindRelease("rook-ceph", "rook-ceph").Return(nil, nil).Once()
		helm.EXPECT().InstallChart(ctx, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ReleaseName == "rook-ceph" && cfg.CreateNamespace
		}), installer.InstallChartOptions{}).Run(func(_ context.Context, cfg installer.ChartConfig, _ installer.InstallChartOptions) {
			Expect(cfg.Values).To(Equal(map[string]any{
				"priorityClassName": "system-cluster-critical",
				"csi": map[string]any{
					"csiRBDPluginResource": "local-tuning",
					"kubeletDirPath":       "/var/lib/k0s/kubelet",
				},
			}))
		}).Return(nil).Once()

		Expect(installer.InstallRookOperator(ctx, helm, "/var/lib/k0s/kubelet", values)).To(Succeed())
		Expect(values["csi"]).To(Equal(map[string]any{"csiRBDPluginResource": "local-tuning"}))
	})

	It("uses the pinned chart's pool settings and keeps the configured classes non-default", func(ctx SpecContext) {
		helm := installer.NewMockHelmClient(GinkgoT())
		options := installer.InstallChartOptions{}

		helm.EXPECT().FindRelease("rook-ceph", "rook-ceph").Return(nil, nil).Once()
		helm.EXPECT().FindRelease("rook-ceph", "rook-ceph-cluster").Return(nil, nil).Once()
		helm.EXPECT().InstallChart(ctx, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ReleaseName == "rook-ceph" && cfg.CreateNamespace && len(cfg.Values) == 0
		}), options).Return(nil).Once()
		helm.EXPECT().InstallChart(ctx, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ReleaseName == "rook-ceph-cluster" && cfg.ValuesFromDefaults != nil
		}), options).Run(func(_ context.Context, cfg installer.ChartConfig, _ installer.InstallChartOptions) {
			spec := map[string]any{"replicated": map[string]any{"size": 3}}
			pool := map[string]any{"name": "upstream", "spec": spec, "storageClass": map[string]any{"isDefault": true}}
			defaults := map[string]any{"cephBlockPools": []any{pool}, "cephFileSystems": []any{pool}}
			values, err := cfg.ValuesFromDefaults(defaults)
			Expect(err).NotTo(HaveOccurred())
			Expect(values["cephBlockPools"]).To(Equal([]any{map[string]any{
				"name": "replicapool", "spec": spec, "storageClass": map[string]any{"name": "database", "isDefault": false},
			}}))
			Expect(values["cephFileSystems"]).To(Equal([]any{map[string]any{
				"name": "ceph-filesystem", "spec": spec, "storageClass": map[string]any{"name": "workspace", "isDefault": false},
			}}))
			Expect(pool["storageClass"]).To(Equal(map[string]any{"isDefault": true}))
		}).Return(nil).Once()

		Expect(installer.InstallRookStorage(ctx, helm, installer.RookStorageConfig{
			WorkspaceStorageClass: "workspace", PostgresStorageClass: "database", DevicePathFilter: "^/dev/disk/by-id/osd$",
		})).To(Succeed())
	})
})
