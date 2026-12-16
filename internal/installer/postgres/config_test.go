// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var _ = Describe("Masterdata provisioning", func() {
	It("waits for all requested instances even while the old Ready condition is true", func() {
		cluster := &cnpgv1.Cluster{
			Spec: cnpgv1.ClusterSpec{Instances: 3},
			Status: cnpgv1.ClusterStatus{
				Instances: 1, ReadyInstances: 1,
				Conditions: []metav1.Condition{{Type: string(cnpgv1.ConditionClusterReady), Status: metav1.ConditionTrue}},
			},
		}
		Expect(isCNPGClusterReady(cluster)).To(BeFalse())
		cluster.Status.Instances = 3
		Expect(isCNPGClusterReady(cluster)).To(BeFalse())
		cluster.Status.ReadyInstances = 3
		Expect(isCNPGClusterReady(cluster)).To(BeTrue())
	})

	It("creates masterdata with the customer PostgreSQL major tag and registry credentials", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())
		kube := fake.NewClientBuilder().WithScheme(scheme).Build()
		db := Database{Context: context.Background(), KubeClient: kube}
		Expect(db.reconcileDatabase()).To(Succeed())

		cluster := &cnpgv1.Cluster{}
		Expect(kube.Get(db.Context, client.ObjectKey{Name: ClusterName, Namespace: Namespace}, cluster)).To(Succeed())
		Expect(cluster.Spec.ImageName).To(Equal("ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgresql:16"))
		Expect(cluster.Spec.ImagePullPolicy).To(Equal(corev1.PullAlways))
		Expect(cluster.Spec.ImagePullSecrets).To(Equal([]cnpgv1.LocalObjectReference{{Name: "docker-regcred"}}))
	})
	It("applies replication settings without shrinking existing storage or changing the image", func() {
		spec := cnpgv1.ClusterSpec{
			ImageName: "postgres:15", Instances: 3,
			StorageConfiguration: cnpgv1.StorageConfiguration{Size: "50Gi"},
		}
		config := files.K8sManagedPostgresConfig{SynchronousReplicas: new(1), Requests: map[string]string{"cpu": "500m"}}
		Expect(configureDatabase(&spec, config)).To(Succeed())
		Expect(spec.ImageName).To(Equal("postgres:15"))
		Expect(spec.StorageConfiguration.Size).To(Equal("50Gi"))
		Expect(spec.Instances).To(Equal(3))
		Expect(spec.PostgresConfiguration.Synchronous.Number).To(Equal(1))
		Expect(spec.Resources.Requests.Cpu().MilliValue()).To(Equal(int64(500)))
	})
})

var _ = Describe("PostgreSQL migration selection", func() {
	It("uses the internal Service when the release bundles the database-setup chart as a directory", func() {
		release, err := bom.ParseJSON([]byte(`{"components":{"database-setup":{"files":{"chart":{"glob":{"cwd":"helm/database-setup","include":"**/*"}}}}}}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(requiresExposure("", release)).To(BeFalse())
	})

	It("selects the temporary NodePort for legacy packages", func() {
		Expect(requiresExposure("", &bom.Config{})).To(BeTrue())
	})

	It("fails an explicit in-cluster migration when the release lacks the Job", func() {
		_, err := requiresExposure(files.MigrationModeInCluster, &bom.Config{})
		Expect(err).To(MatchError(ContainSubstring("requires a package with the database-setup chart")))
	})

	It("uses the exposed endpoint when explicitly requested", func() {
		Expect(useExposedEndpoint(files.MigrationModeExposed, nil, false, false)).To(BeTrue())
	})

	It("targets the primary through the allocated NodePort and cleans up even after cancellation", func() {
		primary := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: ServiceName, Namespace: Namespace},
			Spec:       corev1.ServiceSpec{Selector: map[string]string{"role": "primary"}, Ports: []corev1.ServicePort{{Port: files.PostgresPort}}},
		}
		node := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker"},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.1"}}},
		}
		// The controller-runtime client stores Services but has no API server to allocate their ports.
		kube := fake.NewClientBuilder().WithObjects(primary, node).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				svc := obj.(*corev1.Service)
				Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeNodePort))
				Expect(svc.Spec.Selector).To(Equal(primary.Spec.Selector))
				svc.Spec.Ports[0].NodePort = 31000

				return c.Create(ctx, obj, opts...)
			},
		}).Build()
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		db := Database{Context: ctx, KubeClient: kube}
		migration, cleanup, err := db.expose()
		Expect(err).NotTo(HaveOccurred())
		Expect(migration).To(Equal(&files.MigrationPostgresConfig{Host: "10.0.0.1", Port: 31000, Database: DatabaseName, AltName: ServiceAddress}))
		cancel()
		Expect(cleanup()).To(Succeed())

		remaining := &corev1.ServiceList{}
		Expect(kube.List(context.Background(), remaining)).To(Succeed())
		Expect(remaining.Items).To(HaveLen(1))
		Expect(remaining.Items[0].Name).To(Equal(ServiceName))
	})
})
