// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd_test

import (
	"context"
	"fmt"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("Rook CRD readiness", func() {
	var (
		helm *installer.MockHelmClient
		cfg  argocd.AppInstallerConfig
	)

	BeforeEach(func() {
		helm = installer.NewMockHelmClient(GinkgoT())
		cfg = argocd.AppInstallerConfig{HelmClient: helm}
	})

	expectWait := func(err error) {
		helm.EXPECT().WaitForResources(mock.Anything, "apiextensions.k8s.io/v1", "CustomResourceDefinition",
			[]string{"cephclusters.ceph.rook.io"}, 30*time.Minute).Return(err).Once()
	}

	It("waits for the CephCluster CRD with an external Ceph cluster", func() {
		expectWait(nil)
		Expect(argocd.NewAppInstaller(cfg).WaitForExternalRookCRDs(context.Background())).To(Succeed())
	})
	It("skips waiting when rookExternalCluster is disabled", func() {
		cfg.Config.Cluster.RookExternalCluster = &files.RookExternalClusterConfig{Enabled: false}
		Expect(argocd.NewAppInstaller(cfg).WaitForExternalRookCRDs(context.Background())).To(Succeed())
	})
	It("skips waiting for a Kubernetes-only install", func() {
		cfg.Config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}
		Expect(argocd.NewAppInstaller(cfg).WaitForExternalRookCRDs(context.Background())).To(Succeed())
	})
	It("propagates Helm readiness failures", func() {
		expectWait(fmt.Errorf("timed out"))
		Expect(argocd.NewAppInstaller(cfg).WaitForExternalRookCRDs(context.Background())).To(MatchError(ContainSubstring("timed out")))
	})
})
