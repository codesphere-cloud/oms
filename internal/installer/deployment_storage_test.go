// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("ResolveDeploymentStorage", func() {
	It("uses the configured RWX class and defaults omitted classes to the cluster default", func(ctx SpecContext) {
		kube := fake.NewClientBuilder().WithObjects(
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
				Name: "block", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			}},
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "shared"}},
		).Build()

		storage, err := installer.ResolveDeploymentStorage(ctx, kube, files.DeploymentConfig{
			Mode:    files.DeploymentInCluster,
			Storage: files.DeploymentStorageConfig{WorkspaceStorageClass: "shared"},
		}, true)

		Expect(err).NotTo(HaveOccurred())
		Expect(storage.WorkspaceStorageClass).To(Equal("shared"))
		Expect(storage.PostgresStorageClass).To(Equal("block"))
		Expect(storage.PrometheusStorageClass).To(Equal("block"))
	})

	It("reports a missing cluster default when an existing CSI class is omitted", func(ctx SpecContext) {
		kube := fake.NewClientBuilder().Build()

		_, err := installer.ResolveDeploymentStorage(ctx, kube, files.DeploymentConfig{
			Mode: files.DeploymentInCluster,
		}, true)

		Expect(err).To(MatchError(ContainSubstring("cluster has no default StorageClass")))
	})

	It("chooses CephFS and RBD defaults before the Rook charts are installed", func(ctx SpecContext) {
		storage, err := installer.ResolveDeploymentStorage(ctx, nil, files.DeploymentConfig{
			Mode:    files.DeploymentInCluster,
			Storage: files.DeploymentStorageConfig{Provider: files.StorageRookCeph},
		}, false)

		Expect(err).NotTo(HaveOccurred())
		Expect(storage.WorkspaceStorageClass).To(Equal("codesphere"))
		Expect(storage.PostgresStorageClass).To(Equal("codesphere-rbd"))
		Expect(storage.PrometheusStorageClass).To(Equal("codesphere-rbd"))
	})
})
