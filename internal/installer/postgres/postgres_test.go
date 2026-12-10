// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("masterdata PostgreSQL", func() {
	It("reads the CA and superuser password issued by CloudNativePG", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		cluster := &cnpgv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "masterdata", Namespace: "codesphere"},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			cluster,
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "masterdata-ca", Namespace: "codesphere"},
				Data:       map[string][]byte{"ca.crt": []byte("postgres-ca")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: cluster.GetSuperuserSecretName(), Namespace: "codesphere"},
				Data:       map[string][]byte{"password": []byte("postgres-token")},
			},
		).Build()
		db := postgres.Database{Context: context.Background(), KubeClient: kube}
		Expect(db.ReadCA()).To(Equal("postgres-ca"))
		Expect(db.ReadSuperuserPassword()).To(Equal("postgres-token"))
	})

	It("configures storage, replication and resource requests on a ready cluster", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())

		cluster := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: postgres.ClusterName, Namespace: postgres.Namespace},
			Status: cnpgv1.ClusterStatus{Instances: 3, ReadyInstances: 3}}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
		db := postgres.Database{Context: context.Background(), KubeClient: kube, Config: files.K8sManagedPostgresConfig{
			Instances: 3, StorageClass: "ssd", StorageSize: "50Gi", SynchronousReplicas: new(1), Requests: map[string]string{"cpu": "250m"},
		}}
		Expect(db.DeployDatabase()).To(Succeed())
		Expect(kube.Get(db.Context, client.ObjectKeyFromObject(cluster), cluster)).To(Succeed())
		Expect(cluster.Spec.Instances).To(Equal(3))
		Expect(cluster.Spec.StorageConfiguration.Size).To(Equal("50Gi"))
		Expect(cluster.Spec.StorageConfiguration.StorageClass).To(HaveValue(Equal("ssd")))
		Expect(cluster.Spec.PostgresConfiguration.Synchronous.Number).To(Equal(1))
		Expect(cluster.Spec.Resources.Requests.Cpu().String()).To(Equal("250m"))
		cluster.Spec.ImageName = "ghcr.io/cloudnative-pg/postgresql:15.14-system-trixie"
		Expect(kube.Update(db.Context, cluster)).To(Succeed())
		Expect(db.DeployDatabase()).To(Succeed())
		Expect(kube.Get(db.Context, client.ObjectKeyFromObject(cluster), cluster)).To(Succeed())
		Expect(cluster.Spec.ImageName).To(ContainSubstring(":15.14-"))
	})
})
