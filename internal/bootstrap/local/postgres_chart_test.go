// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("CloudNativePG chart", func() {
	var (
		kube   client.Client
		config files.RootConfig
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		kube = fake.NewClientBuilder().WithScheme(scheme).Build()
		config = files.NewRootConfig()
	})

	It("configures and provisions a dedicated pull secret before installing the operator", func() {
		ctx := context.Background()
		helm := installer.NewMockHelmClient(GinkgoT())
		helm.EXPECT().LoginRegistry(ctx, "ghcr.io", "user", "provided-password").Return(nil)
		helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(nil, nil)
		helm.EXPECT().InstallChart(ctx, mock.Anything, installer.InstallChartOptions{}).
			Run(func(ctx context.Context, cfg installer.ChartConfig, _ installer.InstallChartOptions) {
				Expect(cfg.Values["cloudnative-pg"]).To(HaveKeyWithValue(
					"imagePullSecrets", []map[string]string{{"name": "cnpg-regcred"}},
				))
				Expect(cfg.Values["registryExternalSecret"]).To(HaveKeyWithValue("enabled", false))
				Expect(kube.Get(ctx, client.ObjectKey{Namespace: cfg.Namespace, Name: "cnpg-regcred"}, &corev1.Secret{})).
					To(Succeed())
			}).Return(nil)
		b := &LocalBootstrapper{
			ctx: ctx, helmClient: helm, kubeClient: kube,
			Env: &CodesphereEnvironment{InstallConfig: &config, RegistryUser: "user", RegistryPassword: "provided-password"},
			installerBOM: &bom.Config{Components: map[string]bom.ComponentConfig{
				cnpgBOMComponent: {Files: map[string]bom.FileRef{
					"chart": {OciRef: "oci://ghcr.io/codesphere-cloud/charts/postgres-operator:1.37.0"},
				}},
			}},
		}
		Expect(b.InstallCloudNativePGHelmChart()).To(Succeed())
	})

	Context("vault-managed registry credentials", func() {
		var (
			b    *LocalBootstrapper
			helm *installer.MockHelmClient
		)

		BeforeEach(func() {
			helm = installer.NewMockHelmClient(GinkgoT())
			b = &LocalBootstrapper{
				ctx: context.Background(), helmClient: helm, kubeClient: kube,
				Env: &CodesphereEnvironment{InstallConfig: &config, RegistryUser: "user", RegistryPassword: "password"},
				installerBOM: &bom.Config{Components: map[string]bom.ComponentConfig{
					cnpgBOMComponent: {Files: map[string]bom.FileRef{
						"chart": {OciRef: "oci://ghcr.io/codesphere-cloud/charts/postgres-operator:1.37.0"},
					}},
				}},
			}
		})

		It("keeps bootstrap credentials for chart versions without vault support", func() {
			component := b.installerBOM.Components[cnpgBOMComponent]
			component.Files["chart"] = bom.FileRef{OciRef: "oci://ghcr.io/codesphere-cloud/charts/postgres-operator:1.36.0"}

			Expect(b.reconcileCloudNativePGHelmChart(true)).To(Succeed())
		})

		It("enables vault sync in the chart after the External Secrets prerequisites are ready", func() {
			config.AdditionalRegistries = []files.AdditionalRegistryConfig{
				{Name: "codesphere", Registry: "registry.codesphere.com"},
			}
			mock.InOrder(
				helm.EXPECT().WaitForResources(b.ctx, "apiextensions.k8s.io/v1", "CustomResourceDefinition",
					[]string{"clustersecretstores.external-secrets.io", "externalsecrets.external-secrets.io"}, externalSecretsTimeout).Return(nil).Call,
				helm.EXPECT().WaitForResources(b.ctx, "external-secrets.io/v1", "ClusterSecretStore",
					[]string{"kubernetes-in-cluster"}, externalSecretsTimeout).Return(nil).Call,
				helm.EXPECT().LoginRegistry(b.ctx, "ghcr.io", "user", "password").Return(nil).Call,
				helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(&installer.ReleaseInfo{Name: cnpgReleaseName}, nil).Call,
				helm.EXPECT().UpgradeChart(b.ctx, mock.Anything, installer.UpgradeChartOptions{}).
					Run(func(_ context.Context, cfg installer.ChartConfig, _ installer.UpgradeChartOptions) {
						Expect(cfg.Values["registryExternalSecret"]).To(Equal(map[string]any{
							"enabled": true, "name": "cnpg-regcred", "vaultSecret": "cs-vault", "clusterSecretStore": "kubernetes-in-cluster",
							"registries": []map[string]string{
								{"registry": "ghcr.io", "usernameProperty": "registryUsername.password", "passwordProperty": "registryPassword.password"},
								{"registry": "registry.codesphere.com", "usernameProperty": "codesphereRegistryUsername.password", "passwordProperty": "codesphereRegistryPassword.password"},
							},
						}))
					}).Return(nil).Call,
				helm.EXPECT().WaitForResources(b.ctx, "external-secrets.io/v1", "ExternalSecret",
					[]string{"cnpg-regcred"}, externalSecretsTimeout).Return(nil).Call,
			)

			Expect(b.reconcileCloudNativePGHelmChart(true)).To(Succeed())
		})

		It("keeps ESO in charge of the pull Secret when rerunning bootstrap", func() {
			external := &unstructured.Unstructured{}
			external.SetAPIVersion("external-secrets.io/v1")
			external.SetKind("ExternalSecret")
			external.SetNamespace(codesphereNamespace)
			external.SetName("cnpg-regcred")
			Expect(kube.Create(b.ctx, external)).To(Succeed())

			seed := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "cnpg-regcred", Namespace: codesphereNamespace},
				Type:       corev1.SecretTypeDockerConfigJson,
				Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)},
			}
			Expect(kube.Create(b.ctx, seed)).To(Succeed())
			helm.EXPECT().LoginRegistry(b.ctx, "ghcr.io", "user", "password").Return(nil)
			helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(&installer.ReleaseInfo{Name: cnpgReleaseName}, nil)
			helm.EXPECT().UpgradeChart(b.ctx, mock.Anything, installer.UpgradeChartOptions{}).
				Run(func(_ context.Context, cfg installer.ChartConfig, _ installer.UpgradeChartOptions) {
					Expect(cfg.Values["registryExternalSecret"]).To(HaveKeyWithValue("enabled", true))
				}).Return(nil)

			Expect(b.InstallCloudNativePGHelmChart()).To(Succeed())

			var retained corev1.Secret
			Expect(kube.Get(b.ctx, client.ObjectKeyFromObject(seed), &retained)).To(Succeed())
			Expect(retained).To(Equal(*seed))
		})
	})

	It("uses the default registry and supplied password with the BOM chart name and version", func() {
		helm := installer.NewMockHelmClient(GinkgoT())
		helm.EXPECT().LoginRegistry(mock.Anything, "ghcr.io", "user", "provided-password").Return(nil)
		helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(nil, nil)
		helm.EXPECT().InstallChart(mock.Anything, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ChartName == "oci://ghcr.io/codesphere-cloud/charts/postgres-operator" && cfg.Version == "1.2.3"
		}), installer.InstallChartOptions{}).Return(nil)
		b := &LocalBootstrapper{
			ctx: context.Background(), helmClient: helm, kubeClient: kube,
			Env: &CodesphereEnvironment{InstallConfig: &config, RegistryUser: "user", RegistryPassword: "provided-password"},
			installerBOM: &bom.Config{Components: map[string]bom.ComponentConfig{
				cnpgBOMComponent: {Files: map[string]bom.FileRef{
					"chart": {OciRef: "oci://bom-registry.example.com/team/charts/postgres-operator:1.2.3"},
				}},
			}},
		}
		Expect(b.InstallCloudNativePGHelmChart()).To(Succeed())
	})

	It("uses the configured registry with the BOM chart name and version", func() {
		helm := installer.NewMockHelmClient(GinkgoT())
		helm.EXPECT().LoginRegistry(mock.Anything, "registry.example.com", "user", "password").Return(nil)
		helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(nil, nil)
		helm.EXPECT().InstallChart(mock.Anything, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ChartName == "oci://registry.example.com/team/codesphere-cloud/charts/postgres-operator" &&
				cfg.Version == "1.2.3" && cfg.Namespace == codesphereNamespace
		}), installer.InstallChartOptions{}).Return(nil)
		b := &LocalBootstrapper{
			ctx: context.Background(), helmClient: helm, kubeClient: kube,
			Env: &CodesphereEnvironment{
				InstallConfig: &config,
				RegistryUser:  "user", RegistryPassword: "password",
				RegistryURL: "registry.example.com/team/",
			},
			installerBOM: &bom.Config{Components: map[string]bom.ComponentConfig{
				cnpgBOMComponent: {Files: map[string]bom.FileRef{
					"chart": {OciRef: "oci://ghcr.io/codesphere-cloud/charts/postgres-operator:1.2.3"},
				}},
			}},
		}
		Expect(b.InstallCloudNativePGHelmChart()).To(Succeed())
	})

	It("upgrades from a registry URL without the OCI scheme", func() {
		helm := installer.NewMockHelmClient(GinkgoT())
		helm.EXPECT().LoginRegistry(mock.Anything, "registry.example.com", "user", "password").Return(nil)
		helm.EXPECT().FindRelease(codesphereNamespace, cnpgReleaseName).Return(&installer.ReleaseInfo{Name: cnpgReleaseName}, nil)
		helm.EXPECT().UpgradeChart(mock.Anything, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			return cfg.ChartName == "oci://registry.example.com/custom/codesphere-cloud/charts/postgres-operator" &&
				cfg.Version == "1.2.3" && cfg.Namespace == codesphereNamespace
		}), installer.UpgradeChartOptions{}).Return(nil)
		b := &LocalBootstrapper{
			ctx: context.Background(), helmClient: helm, kubeClient: kube,
			Env: &CodesphereEnvironment{
				InstallConfig: &config,
				RegistryUser:  "user", RegistryPassword: "password",
				RegistryURL: "registry.example.com/custom",
			},
			installerBOM: &bom.Config{Components: map[string]bom.ComponentConfig{
				cnpgBOMComponent: {Files: map[string]bom.FileRef{
					"chart": {OciRef: "oci://ghcr.io/codesphere-cloud/charts/postgres-operator:1.2.3"},
				}},
			}},
		}
		Expect(b.InstallCloudNativePGHelmChart()).To(Succeed())
	})
})
