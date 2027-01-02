// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps_test

import (
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ClusterConfigPcAppsValues", func() {
	var (
		config files.RootConfig
		vault  *files.InstallVault
	)

	BeforeEach(func() {
		config = files.RootConfig{Registry: &files.RegistryConfig{Server: "mirror.example"}}
		vault = &files.InstallVault{Secrets: []files.SecretEntry{
			{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "registry-user"}},
			{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "registry-password"}},
		}}
	})
	It("supplies explicit mirror credentials without enabling the application", func() {
		config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}

		values, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
		Expect(err).NotTo(HaveOccurred())
		Expect(values).To(Equal(files.ChartValues{"applications": files.ChartValues{"cluster-config": files.ChartValues{
			"valuesObject": files.ChartValues{"registryCredentials": files.ChartValues{"registry": "mirror.example", "username": "registry-user", "password": "registry-password"}},
		}}}))
	})

	checkInClusterRegistryFallback := func(engine string) {
		config.Registry = nil
		config.Deployment = &files.DeploymentConfig{
			Mode:    files.DeploymentInCluster,
			Storage: files.DeploymentStorageConfig{Engine: engine},
		}

		values, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
		Expect(err).NotTo(HaveOccurred())

		chart := values["applications"].(files.ChartValues)["cluster-config"].(files.ChartValues)["valuesObject"].(files.ChartValues)
		Expect(chart["registryCredentials"]).To(HaveKeyWithValue("registry", "registry.codesphere.com"))
	}

	It("defaults the shared pull Secret to the Codesphere registry for in-cluster Rook", func() {
		checkInClusterRegistryFallback(files.StorageRookCeph)
	})

	It("defaults the shared pull Secret to the Codesphere registry for existing CSI", func() {
		checkInClusterRegistryFallback(files.StorageExistingCSI)
	})

	It("defaults the shared pull Secret to the Codesphere registry for local NFS", func() {
		checkInClusterRegistryFallback(files.StorageLocal)
	})

	It("preserves component overrides and lets explicit pcApps values win", func() {
		config.Cluster.ClusterConfig = &files.ChartOverrideConfig{Override: files.ChartOverride{"registryCredentials": map[string]any{"username": "legacy-override"}, "workspacesNamespace": "custom-workspaces"}}
		values, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
		Expect(err).NotTo(HaveOccurred())

		app := values["applications"].(files.ChartValues)["cluster-config"].(files.ChartValues)
		chart := app["valuesObject"].(files.ChartValues)
		Expect(chart["workspacesNamespace"]).To(Equal("custom-workspaces"))
		Expect(chart["registryCredentials"].(files.ChartValues)["username"]).To(Equal("legacy-override"))

		explicit := files.ChartValues{"applications": files.ChartValues{"cluster-config": files.ChartValues{"enabled": false}}}
		merged := util.DeepMergeMaps(values, explicit)
		Expect(merged["applications"].(files.ChartValues)["cluster-config"].(files.ChartValues)["enabled"]).To(BeFalse())
	})
	Context("with additional registries", func() {
		BeforeEach(func() {
			config.AdditionalRegistries = []files.AdditionalRegistryConfig{{Name: "codesphere", Registry: "registry.codesphere.com"}}
			vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryUsername", Fields: &files.SecretFields{Password: "oms@codesphere.com"}})
			vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryPassword", Fields: &files.SecretFields{Password: "portal-api-key"}})
		})

		It("enables each registry with its credentials from the vault", func() {
			values, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
			Expect(err).NotTo(HaveOccurred())

			chart := values["applications"].(files.ChartValues)["cluster-config"].(files.ChartValues)["valuesObject"].(files.ChartValues)
			Expect(chart["additionalRegistries"]).To(Equal([]any{files.ChartValues{
				"name":     "codesphere",
				"enabled":  true,
				"registry": "registry.codesphere.com",
				"username": "oms@codesphere.com",
				"password": "portal-api-key",
			}}))
		})

		It("keeps the chart's primary registry default when Codesphere is configured separately", func() {
			config.Registry = nil
			config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}

			values, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
			Expect(err).NotTo(HaveOccurred())

			chart := values["applications"].(files.ChartValues)["cluster-config"].(files.ChartValues)["valuesObject"].(files.ChartValues)
			Expect(chart["registryCredentials"]).NotTo(HaveKey("registry"))
		})

		It("rejects a registry without a username", func() {
			vault.GetSecret("codesphereRegistryUsername").Fields.Password = ""

			_, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
			Expect(err).To(MatchError(ContainSubstring("username of additional registry codesphere is required")))
		})

		It("rejects a registry without a password", func() {
			vault.GetSecret("codesphereRegistryPassword").Fields.Password = ""

			_, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
			Expect(err).To(MatchError(ContainSubstring("password of additional registry codesphere is required")))
		})
	})
	It("rejects a missing registry password without exposing the registry username", func() {
		vault.GetSecret(files.SecretRegistryPassword).Fields.Password = ""
		_, err := pcapps.ClusterConfigPcAppsValues(&config, vault)
		Expect(err).To(MatchError(ContainSubstring("registry password is required")))
		Expect(err.Error()).NotTo(ContainSubstring("registry-user"))
	})
})
