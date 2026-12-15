// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd_test

import (
	"context"
	"fmt"
	"time"

	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Gateway CRD readiness", func() {
	var (
		helm *installer.MockHelmClient
		cfg  argocd.AppInstallerConfig
	)

	BeforeEach(func() {
		helm = installer.NewMockHelmClient(GinkgoT())
		cfg = argocd.AppInstallerConfig{HelmClient: helm}
	})

	expectWait := func(err error) {
		helm.EXPECT().WaitForResources(mock.Anything, "apiextensions.k8s.io/v1", "CustomResourceDefinition", []string{
			"gatewayclasses.gateway.networking.k8s.io", "gateways.gateway.networking.k8s.io",
			"httproutes.gateway.networking.k8s.io", "envoyproxies.gateway.envoyproxy.io",
		}, 30*time.Minute).Return(err).Once()
	}

	It("delegates the required CRDs to the Helm waiter", func() {
		expectWait(nil)
		Expect(argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())).To(Succeed())
	})
	It("skips waiting when both gateways disable Gateway API", func() {
		cfg.Config.Cluster.Gateway.GatewayAPI = &files.GatewayAPIConfig{Enabled: false}
		cfg.Config.Cluster.PublicGateway.GatewayAPI = &files.GatewayAPIConfig{Enabled: false}
		Expect(argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())).To(Succeed())
	})
	It("waits when only the public gateway uses Gateway API", func() {
		cfg.Config.Cluster.Gateway.GatewayAPI = &files.GatewayAPIConfig{Enabled: false}

		expectWait(nil)
		Expect(argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())).To(Succeed())
	})
	It("propagates Helm readiness failures", func() {
		expectWait(fmt.Errorf("timed out"))
		Expect(argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())).To(MatchError(ContainSubstring("timed out")))
	})

	Context("when the CRDs do not become ready", func() {
		newKubeClient := func(objects ...client.Object) client.Client {
			scheme := runtime.NewScheme()
			Expect(argov1alpha1.AddToScheme(scheme)).To(Succeed())

			return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
		}

		It("names the state of the pc-applications Application that deploys them", func() {
			cfg.KubeClient = newKubeClient(&argov1alpha1.Application{
				ObjectMeta: metav1.ObjectMeta{Name: "pc-applications", Namespace: "argocd"},
				Status: argov1alpha1.ApplicationStatus{
					Sync:   argov1alpha1.SyncStatus{Status: argov1alpha1.SyncStatusCodeOutOfSync},
					Health: argov1alpha1.AppHealthStatus{Status: "Missing"},
					OperationState: &argov1alpha1.OperationState{
						Phase:   "Failed",
						Message: "one or more objects failed to apply",
					},
					Conditions: []argov1alpha1.ApplicationCondition{
						{Type: argov1alpha1.ApplicationConditionSyncError, Message: "no matches for kind ServiceMonitor"},
					},
				},
			})

			expectWait(fmt.Errorf("timed out"))

			err := argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())
			Expect(err).To(MatchError(ContainSubstring("timed out")))
			Expect(err).To(MatchError(ContainSubstring(`ArgoCD Application "pc-applications": sync="OutOfSync", health="Missing", operation="Failed", operation message="one or more objects failed to apply", SyncError="no matches for kind ServiceMonitor"`)))
		})

		It("still reports the timeout when the Application cannot be read", func() {
			cfg.KubeClient = newKubeClient()

			expectWait(fmt.Errorf("timed out"))

			err := argocd.NewAppInstaller(cfg).WaitForGatewayCRDs(context.Background())
			Expect(err).To(MatchError(ContainSubstring("timed out")))
			Expect(err).To(MatchError(ContainSubstring(`ArgoCD Application "pc-applications": state unknown: `)))
		})
	})
})
