// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"context"

	"github.com/argoproj/argo-cd/gitops-engine/pkg/health"
	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/codesphere-cloud/oms/internal/installer/argocd"
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var _ = Describe("in-cluster Rook storage readiness", func() {
	It("waits for the updated pc-applications before accepting a healthy Rook child from the previous sync", func() {
		scheme := runtime.NewScheme()
		Expect(argov1alpha1.AddToScheme(scheme)).To(Succeed())

		rookSource := argov1alpha1.ApplicationSource{Chart: pcapps.RookCephCluster, TargetRevision: "1.0.0"}
		rook := &argov1alpha1.Application{
			ObjectMeta: metav1.ObjectMeta{Name: pcapps.RookCephCluster, Namespace: argocd.DefaultNamespace},
			Spec:       argov1alpha1.ApplicationSpec{Source: &rookSource},
			Status: argov1alpha1.ApplicationStatus{
				Health: argov1alpha1.AppHealthStatus{Status: health.HealthStatusHealthy},
				Sync: argov1alpha1.SyncStatus{
					Status:     argov1alpha1.SyncStatusCodeSynced,
					ComparedTo: argov1alpha1.ComparedTo{Source: rookSource},
				},
			},
		}
		oldSource := argov1alpha1.ApplicationSource{Chart: argocd.PCAppsApplicationName, TargetRevision: "1.0.0"}
		newSource := oldSource
		newSource.TargetRevision = "1.1.0"
		parent := &argov1alpha1.Application{
			ObjectMeta: metav1.ObjectMeta{Name: argocd.PCAppsApplicationName, Namespace: argocd.DefaultNamespace},
			Spec:       argov1alpha1.ApplicationSpec{Source: &newSource},
			Status: argov1alpha1.ApplicationStatus{
				Health: argov1alpha1.AppHealthStatus{Status: health.HealthStatusHealthy},
				Sync: argov1alpha1.SyncStatus{
					Status:     argov1alpha1.SyncStatusCodeSynced,
					ComparedTo: argov1alpha1.ComparedTo{Source: oldSource},
				},
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var reads []string

		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(parent, rook).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, kube client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					reads = append(reads, key.Name)
					Expect(kube.Get(ctx, key, obj, opts...)).To(Succeed())
					cancel()

					return nil
				},
			}).Build()

		_, err := waitForInClusterStorage(ctx, kube, files.DeploymentConfig{
			Storage: files.DeploymentStorageConfig{Engine: files.StorageRookCeph},
		})
		Expect(err).To(MatchError(ContainSubstring("current source deployed: false")))
		Expect(reads).To(Equal([]string{argocd.PCAppsApplicationName}))
	})
})
