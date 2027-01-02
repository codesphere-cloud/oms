// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Rook storage", func() {
	It("keeps the bundled pools and generated classes independent of consumer overrides", func() {
		spec := map[string]any{"replicated": map[string]any{"size": 3}}
		pool := map[string]any{"name": "upstream", "spec": spec, "storageClass": map[string]any{"isDefault": true}}
		defaults := map[string]any{"rook-ceph-cluster": map[string]any{
			"cephBlockPools": []any{pool}, "cephFileSystems": []any{pool},
		}}

		storage := files.DeploymentStorageConfig{
			Provider: files.StorageRookCeph, WorkspaceStorageClass: "workspace", PostgresStorageClass: "database",
		}
		values, err := installer.RookClusterValues(storage, defaults)

		Expect(err).NotTo(HaveOccurred())

		cluster := values["rook-ceph-cluster"].(map[string]any)
		Expect(cluster["cephBlockPools"]).To(Equal([]any{map[string]any{
			"name": "replicapool", "spec": spec, "storageClass": map[string]any{"name": files.RookPostgresClass, "isDefault": false},
		}}))
		Expect(cluster["cephFileSystems"]).To(Equal([]any{map[string]any{
			"name": "ceph-filesystem", "spec": spec, "storageClass": map[string]any{"name": files.RookWorkspaceClass, "isDefault": false},
		}}))
		Expect(pool["storageClass"]).To(Equal(map[string]any{"isDefault": true}))

		resolved := installer.DeploymentStorageClasses(storage)
		Expect(resolved.WorkspaceStorageClass).To(Equal("workspace"))
		Expect(resolved.PostgresStorageClass).To(Equal("database"))
		Expect(resolved.PrometheusStorageClass).To(Equal(files.RookPostgresClass))
	})
})
