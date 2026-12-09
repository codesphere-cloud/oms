// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("local bootstrap PostgreSQL credentials", func() {
	It("records the CA and password issued for masterdata before platform migrations", func() {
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
		config := files.NewRootConfig()
		vault := &files.InstallVault{}
		b := &LocalBootstrapper{ctx: context.Background(), kubeClient: kube, Env: &CodesphereEnvironment{
			InstallConfig: &config, Vault: vault,
		}}

		Expect(b.recordPostgresCredentials()).To(Succeed())

		Expect(config.Postgres.CACertPem).To(Equal("postgres-ca"))
		Expect(vault.GetSecret(files.SecretPostgresPassword)).To(Equal(&files.SecretEntry{
			Name: files.SecretPostgresPassword, Fields: &files.SecretFields{Password: "postgres-token"},
		}))
	})
})
