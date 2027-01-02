// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("AppInstaller getPcAppsValues", func() {
	var config files.RootConfig

	// vaultWithRegistryPassword is the vault cluster-config needs: its registry credentials come from it.
	vaultWithRegistryPassword := func() *files.InstallVault {
		return &files.InstallVault{Secrets: []files.SecretEntry{
			{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "registry-password"}},
		}}
	}
	pcAppsValues := func() files.ChartValues {
		install := NewAppInstaller(AppInstallerConfig{
			Config: config,
			Vault:  vaultWithRegistryPassword(),
		})

		values, err := install.getPcAppsValues(GinkgoTB().Context(), &bom.Config{})
		Expect(err).NotTo(HaveOccurred())

		return values
	}
	application := func(chart string) files.ChartValues {
		applications, _ := pcAppsValues()["applications"].(files.ChartValues)
		app, _ := applications[chart].(files.ChartValues)

		return app
	}

	BeforeEach(func() {
		config = files.RootConfig{
			Ceph:    files.CephConfig{Hosts: []files.CephHost{{IPAddress: "10.0.0.11"}}},
			Cluster: files.ClusterConfig{Rgw: &files.RgwConfig{}},
		}
	})

	It("turns off an installer chart the config does not ask for", func() {
		config.Cluster.Rgw = nil

		Expect(application("rgw")).To(Equal(files.ChartValues{"enabled": false}))
	})

	It("leaves the enablement of an installer chart the config asks for to the pc-applications default", func() {
		Expect(application("rgw-load-balancer")).ToNot(HaveKey("enabled"))
		Expect(application("ms-backend-s3")).ToNot(HaveKey("enabled"))
	})

	It("derives the values of an installer chart the config asks for", func() {
		Expect(application("rgw-load-balancer")).To(HaveKey("valuesObject"))
		Expect(application("ms-backend-s3")).To(HaveKey("valuesObject"))
	})

	It("requires a pc-applications package with the cluster chart for in-cluster Rook", func(ctx SpecContext) {
		config.Deployment = &files.DeploymentConfig{
			Mode:    files.DeploymentInCluster,
			Storage: files.DeploymentStorageConfig{Engine: files.StorageRookCeph},
		}
		install := NewAppInstaller(AppInstallerConfig{Config: config, Vault: vaultWithRegistryPassword()})

		_, err := install.getPcAppsValues(ctx, &bom.Config{})
		Expect(err).To(MatchError(ContainSubstring("with rook-ceph-cluster in pc-applications")))
	})

	It("leaves in-cluster existing CSI without a Rook cluster Application", func() {
		config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}

		Expect(application("rook-ceph-cluster")).To(BeNil())
	})

	It("leaves the operator enablement for in-cluster masterdata to the package", func() {
		config.Postgres.Mode = files.PostgresModeInCluster

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{"valuesObject": files.ChartValues{}}))
	})

	It("enables the operator under its existing Application name for Kubernetes-only installs", func() {
		config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}
		config.Cluster.PgOperator = &files.PgOperatorConfig{
			Enabled:  true,
			Override: files.ChartValues{"cloudnative-pg": files.ChartValues{"replicaCount": 2}},
		}

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{
			"enabled":         true,
			"applicationName": "postgres-operator",
			"valuesObject":    files.ChartValues{"cloudnative-pg": files.ChartValues{"replicaCount": 2}},
		}))
	})

	It("leaves an existing legacy operator in control for Kubernetes-only installs", func() {
		config.Deployment = &files.DeploymentConfig{Mode: files.DeploymentInCluster}
		config.Cluster.PgOperator = &files.PgOperatorConfig{ManagedExternally: true}

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{"enabled": false, "valuesObject": files.ChartValues{}}))
	})

	It("supplies the configured operator overrides even when cluster setup is skipped", func() {
		config.Postgres.Mode = files.PostgresModeInCluster
		config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: true, Override: files.ChartValues{"cloudnative-pg": files.ChartValues{"replicaCount": 2}}}
		config.Operations = &files.OperationsConfig{Skip: []string{"postgres", installer.SetUpClusterStep}}

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{"valuesObject": files.ChartValues{"cloudnative-pg": files.ChartValues{
			"replicaCount": 2,
		}}}))
	})

	It("honors an explicitly configured external CNPG operator", func() {
		config.Postgres.Mode = files.PostgresModeInCluster
		config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false, ManagedExternally: true}

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{"enabled": false, "valuesObject": files.ChartValues{}}))
	})

	It("keeps configured operator values when pcApps re-enables the application", func() {
		config.Postgres.Mode = files.PostgresModeInCluster
		config.Cluster.PgOperator = &files.PgOperatorConfig{
			ManagedExternally: true,
			Override:          files.ChartValues{"cloudnative-pg": files.ChartValues{"replicaCount": 2}},
		}
		config.PcApps = files.ChartValues{"applications": files.ChartValues{"postgres-operator": files.ChartValues{
			"enabled": true,
		}}}

		Expect(application("postgres-operator")).To(Equal(files.ChartValues{
			"enabled":      true,
			"valuesObject": files.ChartValues{"cloudnative-pg": files.ChartValues{"replicaCount": 2}},
		}))
	})

	Context("with a pcApps block in the config", func() {
		BeforeEach(func() {
			config.PcApps = files.ChartValues{"applications": files.ChartValues{"rgw-load-balancer": files.ChartValues{
				"enabled":      false,
				"valuesObject": files.ChartValues{"externalRgwEndpoints": []any{map[string]any{"ip": "10.9.9.9"}}},
			}}}
		})

		It("lets the block's enablement win over the derived one", func() {
			Expect(application("rgw-load-balancer")).To(HaveKeyWithValue("enabled", false))
		})

		It("lets the block's values win over the derived values", func() {
			Expect(application("rgw-load-balancer")["valuesObject"]).To(HaveKeyWithValue("externalRgwEndpoints", []any{map[string]any{"ip": "10.9.9.9"}}))
		})
	})

	It("passes the public-gateway values and leaves its enablement to the pc-applications default", func() {
		Expect(application("public-gateway")).To(HaveKey("valuesObject"))
		Expect(application("public-gateway")).NotTo(HaveKey("enabled"))
	})

	It("derives the same chart values when cluster setup and managed service backends are skipped", func() {
		values := pcAppsValues()
		config.Operations = &files.OperationsConfig{Skip: []string{installer.SetUpClusterStep, installer.MsBackendsStep}}

		Expect(pcAppsValues()).To(Equal(values))
	})
})
