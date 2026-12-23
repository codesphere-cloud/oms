// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("local CSI storage", func() {
	It("installs the provisioner and makes its storage class the default", func() {
		scheme := runtime.NewScheme()
		Expect(storagev1.AddToScheme(scheme)).To(Succeed())
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: files.LocalBlockStorageClass}},
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "standard", Annotations: map[string]string{
				defaultStorageClassAnnotation: "true", "keep": "value",
			}}},
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "legacy", Annotations: map[string]string{
				legacyDefaultClassAnnotation: "TRUE",
			}}},
		).Build()
		helm := installer.NewMockHelmClient(GinkgoT())
		helm.EXPECT().LoginRegistry(mock.Anything, "ghcr.io", "user", "password").Return(nil)
		helm.EXPECT().FindRelease(installer.LocalCSINamespace, "local-csi-provisioner").Return(nil, nil)
		helm.EXPECT().InstallChart(mock.Anything, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
			storageClass, ok := cfg.Values["storageClass"].(map[string]interface{})
			rawfileClass, rawfileOK := cfg.Values["rawfileStorageClass"].(map[string]any)

			return ok && rawfileOK && cfg.ChartName == "oci://ghcr.io/codesphere-cloud/charts/local-csi-provisioner" &&
				cfg.Version == "0.5.0-svm.rawfile.b13de108" && cfg.Namespace == "local-csi" && cfg.CreateNamespace &&
				storageClass["name"] == "local-rwx" &&
				rawfileClass["name"] == files.LocalBlockStorageClass && rawfileClass["isDefault"] == true
		}), installer.InstallChartOptions{}).Return(nil)
		b := &Bootstrapper{
			ctx: context.Background(), helmClient: helm, kubeClient: kube,
			Env: &CodesphereEnvironment{RegistryUser: "user", RegistryPassword: "password"},
		}
		Expect(b.InstallLocalCSIProvisioner()).To(Succeed())
		Expect(b.setLocalStorageClassDefault()).To(Succeed())

		for _, tc := range []struct {
			name        string
			wantDefault bool
		}{
			{files.LocalBlockStorageClass, true}, {"standard", false}, {"legacy", false},
		} {
			class := &storagev1.StorageClass{}
			Expect(kube.Get(b.ctx, client.ObjectKey{Name: tc.name}, class)).To(Succeed())
			Expect(isDefaultStorageClass(class.Annotations)).To(Equal(tc.wantDefault), "StorageClass %q", tc.name)

			if tc.name == "standard" && class.Annotations["keep"] != "value" {
				Fail("unrelated StorageClass annotation was removed")
			}
		}
	})

	Context("with a Codesphere registry supplied by the single-node bootstrap", func() {
		var (
			b    *Bootstrapper
			helm *installer.MockHelmClient
		)

		BeforeEach(func() {
			config := files.NewRootConfig()
			config.SetAdditionalRegistry(files.AdditionalRegistryConfig{Name: "other", Registry: "other.example.com"})
			config.SetAdditionalRegistry(files.AdditionalRegistryConfig{Name: "codesphere", Registry: "mirror.example.com:5443/team/"})

			vault := &files.InstallVault{}
			vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryUsername", Fields: &files.SecretFields{Password: "portal-user"}})
			vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryPassword", Fields: &files.SecretFields{Password: "portal-key"}})

			helm = installer.NewMockHelmClient(GinkgoT())
			b = &Bootstrapper{
				ctx: context.Background(), helmClient: helm,
				kubeClient: fake.NewClientBuilder().WithObjects(&storagev1.StorageClass{
					ObjectMeta: metav1.ObjectMeta{Name: files.LocalBlockStorageClass},
				}).Build(),
				Env: &CodesphereEnvironment{
					RegistryURL: "ghcr.io", RegistryUser: "github-user", RegistryPassword: "github-token",
					InstallConfig: &config, Vault: vault,
				},
			}
		})

		It("authenticates to the configured host and pulls the CSI chart from its repository prefix", func() {
			helm.EXPECT().LoginRegistry(mock.Anything, "mirror.example.com:5443", "portal-user", "portal-key").Return(nil)
			helm.EXPECT().FindRelease(installer.LocalCSINamespace, "local-csi-provisioner").Return(nil, nil)
			helm.EXPECT().InstallChart(mock.Anything, mock.MatchedBy(func(cfg installer.ChartConfig) bool {
				return cfg.ChartName == "oci://mirror.example.com:5443/team/codesphere-cloud/charts/local-csi-provisioner" && cfg.RepoURL == ""
			}), installer.InstallChartOptions{}).Return(nil)
			Expect(b.InstallLocalCSIProvisioner()).To(Succeed())
		})

		It("reports missing Codesphere credentials before attempting a registry login", func() {
			b.Env.Vault.RemoveSecret("codesphereRegistryPassword")
			Expect(b.InstallLocalCSIProvisioner()).To(MatchError(ContainSubstring("password of additional registry codesphere is required")))
		})
	})

	It("registers Rawfile under the k0s kubelet directory", func() {
		b := &Bootstrapper{Env: &CodesphereEnvironment{K0s: true}}
		chart := installer.LocalCSIChart("example.com/charts", b.localCSIStorage(), true)
		Expect(chart.Values["rawfile"]).To(HaveKeyWithValue("node", HaveKeyWithValue("kubeletPath", "/var/lib/k0s/kubelet")))
	})

	It("registers the NFS CSI node plugin under the k0s kubelet directory", func() {
		b := &Bootstrapper{Env: &CodesphereEnvironment{K0s: true}}
		Expect(installer.LocalCSIChart("example.com/charts", b.localCSIStorage(), true).Values).To(HaveKeyWithValue("nfsCSI", map[string]interface{}{
			"kubeletDir": "/var/lib/k0s/kubelet",
		}))
	})

	It("uses the upstream kubelet directory on other Kubernetes distributions", func() {
		b := &Bootstrapper{Env: &CodesphereEnvironment{}}
		Expect(installer.LocalCSIChart("example.com/charts", b.localCSIStorage(), true).Values).NotTo(HaveKey("nfsCSI"))
	})

	It("configures local storage values idempotently", func() {
		b := &Bootstrapper{Env: &CodesphereEnvironment{
			StorageEngine: StorageEngineLocal,
			InternalFlags: []string{"existing"},
			InstallConfig: &files.RootConfig{Codesphere: files.CodesphereConfig{
				ManagedServices: []files.ManagedServiceConfig{{Name: "postgres"}, {Name: "s3"}},
				Override: files.ChartOverride{"global": map[string]any{
					"ceph": map[string]any{"other": "preserved"},
				}},
			}, ManagedServiceBackends: &files.ManagedServiceBackendsConfig{S3: &files.S3ManagedServiceConfig{}}},
		}}
		b.configureStorageValues()
		b.configureStorageValues()
		Expect(b.storageClassName()).To(Equal(files.LocalBlockStorageClass))
		apps := b.Env.InstallConfig.PcApps["applications"].(map[string]any)
		Expect(apps["ms-backend-opensearch"]).To(HaveKeyWithValue("valuesObject", HaveKeyWithValue("storageClass", "local-rwo")))
		Expect(apps["ms-backend-postgres"]).To(HaveKeyWithValue("valuesObject", HaveKeyWithValue("storageClass", "local-rwo")))
		Expect(b.Env.InstallConfig.Cluster.Monitoring.Prometheus.Override["global"]).To(HaveKeyWithValue("storageClass", "local-rwo"))
		Expect(b.Env.InstallConfig.Cluster.Monitoring.Prometheus.Override).To(HaveKeyWithValue("kube-prometheus-stack",
			HaveKeyWithValue("prometheus", HaveKeyWithValue("prometheusSpec",
				HaveKeyWithValue("storageSpec", HaveKeyWithValue("volumeClaimTemplate", HaveKeyWithValue("spec",
					HaveKeyWithValue("resources", HaveKeyWithValue("requests", HaveKeyWithValue("storage", "10Gi"))))))))))
		global := b.Env.InstallConfig.Codesphere.Override["global"].(map[string]any)
		Expect(global["workspaceObservability"]).To(HaveKeyWithValue("openSearchStorageClass", "local-rwo"))
		Expect(global["vcluster"]).To(HaveKeyWithValue("controlPlaneStorageClass", "local-rwo"))
		Expect(b.Env.InstallConfig.Codesphere.Internal).To(Equal([]string{"existing", "workspace-pvc-storage"}))
		ceph := b.Env.InstallConfig.Codesphere.Override["global"].(map[string]any)["ceph"].(map[string]any)
		Expect(ceph).To(HaveKeyWithValue("storageClass", localStorageClassName))
		Expect(ceph).To(HaveKeyWithValue("other", "preserved"))

		s3 := b.Env.InstallConfig.ManagedServiceBackends.S3
		Expect(s3).NotTo(BeNil())
		Expect(s3.Enabled).NotTo(BeNil())
		Expect(*s3.Enabled).To(BeFalse())
		Expect(b.Env.InstallConfig.Codesphere.ManagedServices).To(HaveLen(1))
		Expect(b.Env.InstallConfig.Codesphere.ManagedServices[0].Name).To(Equal("postgres"))
		data, err := b.Env.InstallConfig.Marshal()
		Expect(err).NotTo(HaveOccurred())

		var restored files.RootConfig
		Expect(restored.Unmarshal(data)).To(Succeed())
		Expect(restored.ManagedServiceBackends.S3).NotTo(BeNil())
		Expect(restored.ManagedServiceBackends.S3.Enabled).NotTo(BeNil())
		Expect(*restored.ManagedServiceBackends.S3.Enabled).To(BeFalse())
	})

	It("keeps S3 with Rook storage", func() {
		config := &files.RootConfig{
			Codesphere: files.CodesphereConfig{ManagedServices: []files.ManagedServiceConfig{{Name: "s3"}}},
			ManagedServiceBackends: &files.ManagedServiceBackendsConfig{
				S3: &files.S3ManagedServiceConfig{},
			},
		}
		b := &Bootstrapper{Env: &CodesphereEnvironment{
			StorageEngine: StorageEngineRookCeph,
			InstallConfig: config,
		}}
		b.configureStorageValues()
		Expect(config.ManagedServiceBackends.S3).NotTo(BeNil())
		Expect(config.ManagedServiceBackends.S3.Enabled).To(BeNil())
		Expect(config.Codesphere.ManagedServices).To(HaveLen(1))
		Expect(config.Codesphere.ManagedServices[0].Name).To(Equal("s3"))
	})
})
