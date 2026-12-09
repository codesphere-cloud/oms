// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"encoding/base64"
	"encoding/json"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("CloudNativePG registry pull secret", func() {
	var (
		b   *LocalBootstrapper
		key client.ObjectKey
	)

	BeforeEach(func() {
		key = client.ObjectKey{Namespace: "codesphere", Name: "cnpg-regcred"}
		scheme := runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		kube := fake.NewClientBuilder().WithScheme(scheme).Build()
		config := files.NewRootConfig()
		b = &LocalBootstrapper{ctx: context.Background(), kubeClient: kube, Env: &CodesphereEnvironment{
			InstallConfig: &config, Vault: &files.InstallVault{},
			RegistryURL: "mirror.example.com:5000/team", RegistryUser: "user", RegistryPassword: "password",
		}}
	})

	It("creates a dedicated Secret with primary and additional registry credentials on a fresh cluster", func() {
		const registryName = "codesphere"

		b.Env.InstallConfig.AdditionalRegistries = []files.AdditionalRegistryConfig{
			{Name: registryName, Registry: "registry.codesphere.com"},
		}
		b.Env.Vault.SetSecret(files.SecretEntry{
			Name: files.AdditionalRegistryUsernameSecret(registryName), Fields: &files.SecretFields{Password: "portal-user"},
		})
		b.Env.Vault.SetSecret(files.SecretEntry{
			Name: files.AdditionalRegistryPasswordSecret(registryName), Fields: &files.SecretFields{Password: "portal-key"},
		})
		Expect(b.ensureCNPGPullSecret()).To(Succeed())

		var secret corev1.Secret
		Expect(b.kubeClient.Get(b.ctx, key, &secret)).To(Succeed())
		Expect(secret.Type).To(Equal(corev1.SecretTypeDockerConfigJson))

		sharedKey := client.ObjectKey{Name: "docker-regcred", Namespace: key.Namespace}
		Expect(apierrors.IsNotFound(b.kubeClient.Get(b.ctx, sharedKey, &corev1.Secret{}))).To(BeTrue())

		var config struct {
			Auths map[string]struct{ Auth string }
		}
		Expect(json.Unmarshal(secret.Data[corev1.DockerConfigJsonKey], &config)).To(Succeed())
		Expect(config.Auths["mirror.example.com:5000/team"].Auth).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("user:password"))))
		Expect(config.Auths["registry.codesphere.com"].Auth).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("portal-user:portal-key"))))
	})

	It("leaves credentials owned by cluster-config unchanged on a bootstrap retry", func() {
		sharedKey := client.ObjectKey{Name: "docker-regcred", Namespace: key.Namespace}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: sharedKey.Name, Namespace: sharedKey.Namespace,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "external-secrets.io/v1", Kind: "ExternalSecret",
					Name: sharedKey.Name, UID: "external-secret-id", Controller: new(true),
				}},
			},
			Type: corev1.SecretTypeDockerConfigJson,
			Data: map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.codesphere.com":{"auth":"cm90YXRlZDp0b2tlbg=="}}}`)},
		}
		Expect(b.kubeClient.Create(b.ctx, secret)).To(Succeed())

		Expect(b.ensureCNPGPullSecret()).To(Succeed())

		var retained corev1.Secret
		Expect(b.kubeClient.Get(b.ctx, sharedKey, &retained)).To(Succeed())
		Expect(retained).To(Equal(*secret))
	})

	It("refreshes the dedicated Secret when the registry password changes on retry", func() {
		Expect(b.ensureCNPGPullSecret()).To(Succeed())
		b.Env.RegistryPassword = "rotated-token"
		Expect(b.ensureCNPGPullSecret()).To(Succeed())

		var secret corev1.Secret
		Expect(b.kubeClient.Get(b.ctx, key, &secret)).To(Succeed())

		var config struct {
			Auths map[string]struct{ Auth string }
		}
		Expect(json.Unmarshal(secret.Data[corev1.DockerConfigJsonKey], &config)).To(Succeed())
		Expect(config.Auths["mirror.example.com:5000/team"].Auth).
			To(Equal(base64.StdEncoding.EncodeToString([]byte("user:rotated-token"))))
	})
})

var _ = Describe("Local bootstrap registry configuration", func() {
	var (
		b     *LocalBootstrapper
		vault *files.InstallVault
	)

	BeforeEach(func() {
		config := files.NewRootConfig()
		vault = &files.InstallVault{}
		manager := installer.NewMockInstallConfigManager(GinkgoT())
		manager.EXPECT().GetVault().Return(vault)
		b = &LocalBootstrapper{
			icg: manager,
			Env: &CodesphereEnvironment{
				InstallConfig: &config, RegistryUser: "user", RegistryPassword: "password",
			},
		}
	})

	It("preserves the registry port and repository prefix in the install config", func() {
		b.Env.RegistryURL = "registry.example.com:5000/team/"
		b.Env.InstallConfig.PcApps = files.ChartValues{
			"chartsRegistry": "old.example.com/codesphere-cloud/charts",
			"applications":   map[string]any{"custom-app": map[string]any{"enabled": true}},
		}
		Expect(b.EnsureGitHubAccessConfigured()).To(Succeed())
		Expect(b.Env.InstallConfig.Registry.Server).To(Equal("registry.example.com:5000/team"))
		Expect(b.Env.InstallConfig.PcApps["chartsRegistry"]).To(Equal("registry.example.com:5000/team/codesphere-cloud/charts"))
		Expect(b.Env.InstallConfig.PcApps["applications"]).To(Equal(map[string]any{"custom-app": map[string]any{"enabled": true}}))
		Expect(b.Env.chartsRegistryURL()).To(Equal("registry.example.com:5000/team/codesphere-cloud/charts"))
		Expect(vault.GetSecret(files.SecretRegistryUsername).Fields.Password).To(Equal("user"))
		Expect(vault.GetSecret(files.SecretRegistryPassword).Fields.Password).To(Equal("password"))
	})

	It("preserves a registry repository path", func() {
		b.Env.RegistryURL = "registry.example.com/custom"
		Expect(b.EnsureGitHubAccessConfigured()).To(Succeed())
		Expect(b.Env.InstallConfig.Registry.Server).To(Equal("registry.example.com/custom"))
	})

	It("keeps the GitHub registry default when no URL is provided", func() {
		b.Env.InstallConfig.PcApps = nil
		Expect(b.EnsureGitHubAccessConfigured()).To(Succeed())
		Expect(b.Env.InstallConfig.Registry.Server).To(Equal("ghcr.io"))
		Expect(b.Env.InstallConfig.PcApps["chartsRegistry"]).To(Equal("ghcr.io/codesphere-cloud/charts"))
		Expect(b.Env.chartsRegistryURL()).To(Equal("ghcr.io/codesphere-cloud/charts"))
	})
})

var _ = Describe("Local bootstrap chart registry URL", func() {
	It("rejects an OCI scheme in the registry base", func() {
		env := &CodesphereEnvironment{RegistryURL: "oci://registry.example.com/team"}
		_, err := env.chartsRegistryURL()
		Expect(err).To(MatchError(ContainSubstring("must not include a scheme")))
	})

	It("rejects an HTTPS scheme in the registry base", func() {
		env := &CodesphereEnvironment{RegistryURL: "https://registry.example.com/team"}
		_, err := env.registryURL()
		Expect(err).To(MatchError(ContainSubstring("must not include a scheme")))
	})

	It("returns a parse error for an invalid registry port", func() {
		env := &CodesphereEnvironment{RegistryURL: "registry.example.com:invalid/mirror"}
		_, err := env.chartsRegistryURL()
		Expect(err).To(MatchError(ContainSubstring("parse image registry")))
	})

	It("joins paths for a registry host with a port", func() {
		env := &CodesphereEnvironment{RegistryURL: "localhost:5000"}
		Expect(env.chartsRegistryURL()).To(Equal("localhost:5000/codesphere-cloud/charts"))
	})

	It("cleans repeated slashes while preserving nested repository prefixes", func() {
		env := &CodesphereEnvironment{RegistryURL: "registry.example.com/team//mirror/"}
		Expect(env.chartsRegistryURL()).To(Equal("registry.example.com/team/mirror/codesphere-cloud/charts"))
	})
})
