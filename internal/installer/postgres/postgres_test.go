// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"path/filepath"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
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

	It("defaults to the Codesphere registry for the requested version on a fresh install", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())

		kube := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				cluster := obj.(*cnpgv1.Cluster)
				cluster.Status.Instances = 1
				cluster.Status.ReadyInstances = 1

				return c.Create(ctx, obj, opts...)
			},
		}).Build()
		db := postgres.Database{
			Context: context.Background(), KubeClient: kube,
			Config: files.K8sManagedPostgresConfig{Version: "18.7"},
		}
		Expect(db.DeployDatabase()).To(Succeed())

		cluster := &cnpgv1.Cluster{}
		Expect(kube.Get(db.Context, client.ObjectKey{Namespace: postgres.Namespace, Name: postgres.ClusterName}, cluster)).To(Succeed())
		Expect(cluster.Spec.ImageName).To(Equal("registry.codesphere.com/cloudnative-pg/postgresql:18.7-system-trixie"))
		Expect(cluster.Spec.ImagePullSecrets).To(Equal([]cnpgv1.LocalObjectReference{{Name: files.RegistryPullSecretName}}))
	})

	It("generates one password before provisioning and reuses it if the vault step is retried", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		kube := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if cluster, ok := obj.(*cnpgv1.Cluster); ok {
					cluster.Status.Instances = 1
					cluster.Status.ReadyInstances = 1
				}

				return c.Create(ctx, obj, opts...)
			},
		}).Build()

		path := filepath.Join(GinkgoT().TempDir(), "vault.yaml")
		store, err := vault.New(vault.TypePlain, vault.Options{Path: path})
		Expect(err).NotTo(HaveOccurred())

		empty := &files.InstallVault{}
		Expect(store.Save(empty)).To(Succeed())

		db := postgres.Database{Context: context.Background(), KubeClient: kube}
		Expect(db.PrepareVaultPassword(empty, path, "", string(vault.TypePlain))).To(Succeed())

		prepared, err := store.Load()
		Expect(err).NotTo(HaveOccurred())

		password := prepared.Password(files.SecretPostgresPassword)
		Expect(password).To(HaveLen(32))

		// A retry with the original vault reuses the already provisioned Secret.
		Expect(store.Save(empty)).To(Succeed())

		db = postgres.Database{Context: context.Background(), KubeClient: kube}
		Expect(db.PrepareVaultPassword(empty, path, "", string(vault.TypePlain))).To(Succeed())

		prepared, err = store.Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(prepared.Password(files.SecretPostgresPassword)).To(Equal(password))

		Expect(db.DeployDatabase()).To(Succeed())

		cluster := &cnpgv1.Cluster{}
		Expect(kube.Get(db.Context, client.ObjectKey{Namespace: postgres.Namespace, Name: postgres.ClusterName}, cluster)).To(Succeed())
		Expect(cluster.Spec.SuperuserSecret).NotTo(BeNil())

		secret := &corev1.Secret{}
		Expect(kube.Get(db.Context, client.ObjectKey{Namespace: cluster.Namespace, Name: cluster.Spec.SuperuserSecret.Name}, secret)).To(Succeed())
		Expect(secret.Type).To(Equal(corev1.SecretTypeBasicAuth))
		Expect(string(secret.Data[corev1.BasicAuthUsernameKey])).To(Equal("postgres"))
		Expect(string(secret.Data[corev1.BasicAuthPasswordKey])).To(Equal(password))
	})

	It("keeps the existing database credential when the provided vault password differs", func() {
		scheme := runtime.NewScheme()
		Expect(cnpgv1.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())

		cluster := &cnpgv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: postgres.ClusterName, Namespace: postgres.Namespace},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: cluster.GetSuperuserSecretName(), Namespace: cluster.Namespace},
			Data:       map[string][]byte{corev1.BasicAuthPasswordKey: []byte("existing")},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, secret).Build()

		configured := &files.InstallVault{}
		configured.SetSecret(files.SecretEntry{Name: files.SecretPostgresPassword, Fields: &files.SecretFields{Password: "different"}})

		db := postgres.Database{Context: context.Background(), KubeClient: kube}
		Expect(db.PrepareVaultPassword(configured, "", "", string(vault.TypePlain))).To(MatchError(ContainSubstring("differs from masterdata Secret")))
		Expect(db.ReadSuperuserPassword()).To(Equal("existing"))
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
		Expect(db.PreparePackagedImage(nil, nil, "18.7")).To(Succeed())
		Expect(db.DeployDatabase()).To(Succeed())
		Expect(kube.Get(db.Context, client.ObjectKeyFromObject(cluster), cluster)).To(Succeed())
		Expect(cluster.Spec.ImageName).To(ContainSubstring(":15.14-"))
	})
})
