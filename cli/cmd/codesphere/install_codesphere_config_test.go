// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/installer/vault/sops"
	"github.com/codesphere-cloud/oms/internal/portal"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
	"net/http"
	"net/http/httptest"
)

var _ = Describe("prepareInstallConfig", func() {
	readMergedConfig := func(path string) map[string]any {
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())

		var merged map[string]any
		Expect(yaml.Unmarshal(data, &merged)).To(Succeed())

		return merged
	}

	It("with the legacy barman key in a config, the merged file has it under managedServiceBackends", func() {
		dir := GinkgoT().TempDir()
		basePath := filepath.Join(dir, "base.yaml")
		Expect(os.WriteFile(basePath, []byte("cluster:\n  BarmanCloudPluginConfig:\n    enabled: false\n    override:\n      plugin-barman-cloud:\n        replicaCount: 2\n"), 0600)).To(Succeed())

		effectiveOpts, _, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{Configs: []string{basePath}}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		merged := readMergedConfig(effectiveOpts.ConfigPath)
		Expect(merged["cluster"]).NotTo(HaveKey("BarmanCloudPluginConfig"))
		Expect(merged["managedServiceBackends"]).To(HaveKeyWithValue("barmanCloudPlugin", map[string]any{
			"enabled":  true,
			"override": map[string]any{"plugin-barman-cloud": map[string]any{"replicaCount": 2}},
		}))
	})

	It("with the new barman key in the base and the legacy key in an overlay, the merged file keeps the base", func() {
		dir := GinkgoT().TempDir()
		basePath := filepath.Join(dir, "base.yaml")
		overlayPath := filepath.Join(dir, "overlay.yaml")

		Expect(os.WriteFile(basePath, []byte("managedServiceBackends:\n  barmanCloudPlugin:\n    enabled: false\n"), 0600)).To(Succeed())
		Expect(os.WriteFile(overlayPath, []byte("cluster:\n  BarmanCloudPluginConfig:\n    enabled: true\n"), 0600)).To(Succeed())

		effectiveOpts, _, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{Configs: []string{basePath, overlayPath}}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		merged := readMergedConfig(effectiveOpts.ConfigPath)
		Expect(merged["cluster"]).NotTo(HaveKey("BarmanCloudPluginConfig"))
		Expect(merged["managedServiceBackends"]).To(Equal(map[string]any{"barmanCloudPlugin": map[string]any{"enabled": false}}))
	})

	It("with a legacy barman key that is not a mapping, preparing the install config fails", func() {
		basePath := filepath.Join(GinkgoT().TempDir(), "base.yaml")
		Expect(os.WriteFile(basePath, []byte("cluster:\n  BarmanCloudPluginConfig: enabled\n"), 0600)).To(Succeed())

		_, _, _, err := prepareInstallConfig(&InstallCodesphereOpts{Configs: []string{basePath}}, installer.NewConfig())

		Expect(err).To(MatchError(ContainSubstring("failed to migrate merged config.yaml")))
	})

	It("with the legacy barman key in the base and the new key in an overlay, the merged file keeps the overlay", func() {
		dir := GinkgoT().TempDir()
		basePath := filepath.Join(dir, "base.yaml")
		overlayPath := filepath.Join(dir, "overlay.yaml")

		Expect(os.WriteFile(basePath, []byte("cluster:\n  BarmanCloudPluginConfig:\n    enabled: true\n"), 0600)).To(Succeed())
		Expect(os.WriteFile(overlayPath, []byte("managedServiceBackends:\n  barmanCloudPlugin:\n    enabled: false\n"), 0600)).To(Succeed())

		effectiveOpts, _, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{Configs: []string{basePath, overlayPath}}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		merged := readMergedConfig(effectiveOpts.ConfigPath)
		Expect(merged["cluster"]).NotTo(HaveKey("BarmanCloudPluginConfig"))
		Expect(merged["managedServiceBackends"]).To(Equal(map[string]any{"barmanCloudPlugin": map[string]any{"enabled": false}}))
	})

	DescribeTable("merges legacy and object selections", func(base, overlay, version, hash string) {
		dir := GinkgoT().TempDir()
		basePath := filepath.Join(dir, "base.yaml")
		overlayPath := filepath.Join(dir, "overlay.yaml")

		Expect(os.WriteFile(basePath, []byte("operations:\n  skip: [ceph]\n  codesphere: "+base), 0600)).To(Succeed())
		Expect(os.WriteFile(overlayPath, []byte("operations:\n  codesphere: "+overlay), 0600)).To(Succeed())
		_, cfg, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{Configs: []string{basePath, overlayPath}}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		Expect(cfg.Operations.Codesphere).To(Equal(files.CodespherePackageConfig{Version: version, Hash: hash}))
		Expect(cfg.Operations.Skip).To(Equal([]string{"ceph"}))
	},
		Entry("object overlay adds a hash to a legacy version", "1.111.0", "{hash: abc123}", "1.111.0", "abc123"),
		Entry("legacy override replaces the version and clears the prior hash", "{version: 1.111.0, hash: abc123}", "1.112.0", "1.112.0", ""),
	)
	It("routes an in-cluster config to local components with a vault-resolved kubeconfig", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		Expect(os.WriteFile(configPath, []byte(`
deployment:
  mode: in-cluster
  storage:
    provider: existing-csi
secrets:
  baseDir: /cluster/secrets
`), 0600)).To(Succeed())

		opts, config, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{
			Configs: []string{configPath},
		}, installer.NewConfig())
		defer cleanup()

		Expect(err).NotTo(HaveOccurred())
		Expect(config.InCluster()).To(BeTrue())
		Expect(opts.LocalComponents).To(BeTrue())
		Expect(opts.LocalConfigDir).NotTo(BeEmpty())
		Expect(opts.Vault).To(Equal("/cluster/secrets/prod.vault.yaml"))
	})

	It("leaves packaged database setup enabled and drops the host migration override", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment:
  mode: in-cluster
codesphere:
  migration:
    postgres: {host: old-node}
ceph:
  hosts:
    - {ipAddress: 192.0.2.1}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())
		Expect(config.Codesphere.Migration).NotTo(BeNil())
		Expect(configureInClusterConfig(configPath, &config, files.DeploymentStorageConfig{})).To(Succeed())
		Expect(config.Codesphere.SkipDatabaseSetup).To(BeFalse())
		Expect(config.Codesphere.Migration).To(BeNil())
		Expect(config.Ceph.Hosts).To(BeEmpty())
		Expect(config.Postgres.ServerAddress).To(Equal("masterdata-rw.codesphere.svc.cluster.local"))
	})

	It("preserves external PostgreSQL settings through the Kubernetes-only installer configuration", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
secrets: {baseDir: /cluster/secrets}
postgres:
  mode: external
  serverAddress: postgres.example.net
  port: 6432
  database: customer-masterdata
  caCertPem: external-ca
  useSsl: true
codesphere:
  migration:
    postgres: {host: migrations.example.net}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		opts, config, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{
			Configs: []string{configPath},
		}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cleanup)

		Expect(configureInClusterConfig(opts.ConfigPath, &config, files.DeploymentStorageConfig{})).To(Succeed())
		Expect(shouldProvisionMasterdata(config)).To(BeFalse())
		Expect(config.Postgres.ServerAddress).To(Equal("postgres.example.net"))
		Expect(config.Codesphere.Migration.Postgres.Host).To(Equal("migrations.example.net"))
		Expect(readMergedConfig(opts.ConfigPath)["postgres"]).To(Equal(map[string]any{
			"mode": "external", "serverAddress": "postgres.example.net", "port": 6432,
			"database": "customer-masterdata", "caCertPem": "external-ca", "useSsl": true,
		}))
	})

	It("still provisions the managed database for previously generated GCP configs", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		Expect(os.WriteFile(configPath, []byte(`
deployment: {mode: in-cluster}
secrets: {baseDir: /cluster/secrets}
postgres: {mode: external, serverAddress: masterdata-rw.codesphere.svc.cluster.local}
`), 0600)).To(Succeed())

		opts, config, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{
			Configs: []string{configPath},
		}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cleanup)
		Expect(configureInClusterConfig(opts.ConfigPath, &config, files.DeploymentStorageConfig{})).To(Succeed())
		Expect(shouldProvisionMasterdata(config)).To(BeTrue())
	})

	It("uses RWO storage for Valkey, RabbitMQ and ClickHouse without changing chart enablement", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
pcApps:
  applications:
    ms-backend-clickhouse:
      enabled: false
      valuesObject:
        workload: {imagePullSecret: custom-registry}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())

		storage := files.DeploymentStorageConfig{RWOStorageClass: "customer-rwo", PostgresStorageClass: "customer-postgres"}
		Expect(configureInClusterConfig(configPath, &config, storage)).To(Succeed())
		Expect(config.PcApps["applications"]).To(And(
			HaveKeyWithValue(pcapps.MsBackendK8s, Equal(map[string]any{
				"valuesObject": map[string]any{"storageClass": "customer-rwo"},
			})),
			HaveKeyWithValue(pcapps.MsBackendClickHouse, Equal(map[string]any{
				"enabled":      false,
				"valuesObject": map[string]any{"workload": map[string]any{"storageClass": "customer-rwo", "imagePullSecret": "custom-registry"}},
			})),
		))
	})

	It("preserves explicit Kubernetes and ClickHouse backend storage classes", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
pcApps:
  applications:
    ms-backend-k8s:
      valuesObject: {storageClass: custom-k8s}
    ms-backend-clickhouse:
      valuesObject:
        workload: {storageClass: custom-clickhouse}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())

		storage := files.DeploymentStorageConfig{RWOStorageClass: "customer-rwo"}
		Expect(configureInClusterConfig(configPath, &config, storage)).To(Succeed())
		Expect(config.PcApps["applications"]).To(And(
			HaveKeyWithValue(pcapps.MsBackendK8s, HaveKeyWithValue("valuesObject",
				HaveKeyWithValue("storageClass", "custom-k8s"))),
			HaveKeyWithValue(pcapps.MsBackendClickHouse, HaveKeyWithValue("valuesObject",
				HaveKeyWithValue("workload", HaveKeyWithValue("storageClass", "custom-clickhouse")))),
		))
	})

	It("defaults managed backends to the resolved PostgreSQL StorageClass when RWO is omitted", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
postgres: {mode: external}
pcApps:
  applications:
    ms-backend-postgres:
      valuesObject:
        documentdb: {enabled: true}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())

		storage := files.DeploymentStorageConfig{PostgresStorageClass: "customer-postgres"}
		Expect(configureInClusterConfig(configPath, &config, storage)).To(Succeed())
		Expect(config.PcApps["applications"]).To(And(
			HaveKeyWithValue(pcapps.MsBackendK8s, HaveKeyWithValue("valuesObject",
				HaveKeyWithValue("storageClass", "customer-postgres"))),
			HaveKeyWithValue(pcapps.MsBackendClickHouse, HaveKeyWithValue("valuesObject",
				HaveKeyWithValue("workload", HaveKeyWithValue("storageClass", "customer-postgres")))),
			HaveKeyWithValue(pcapps.MsBackendPostgres, Equal(map[string]any{
				"valuesObject": map[string]any{
					"storageClass": "customer-postgres",
					"documentdb":   map[string]any{"enabled": true},
				},
			}))))
	})

	It("preserves explicit managed Postgres data and WAL StorageClasses", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
pcApps:
  applications:
    ms-backend-postgres:
      valuesObject:
        storageClass: custom-data
        walStorage: {storageClass: custom-wal}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())

		storage := files.DeploymentStorageConfig{PostgresStorageClass: "customer-postgres"}
		Expect(configureInClusterConfig(configPath, &config, storage)).To(Succeed())
		Expect(config.PcApps).To(HaveKeyWithValue("applications",
			HaveKeyWithValue(pcapps.MsBackendPostgres, HaveKeyWithValue("valuesObject", Equal(map[string]any{
				"storageClass": "custom-data",
				"walStorage":   map[string]any{"storageClass": "custom-wal"},
			})))))
	})

	It("keeps the CNPG operator selection for Argo CD while disabling the packaged Helm install", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "in-cluster.yaml")
		input := []byte(`
deployment: {mode: in-cluster}
cluster:
  pgOperator:
    enabled: true
    override:
      cloudnative-pg: {replicaCount: 2}
`)
		Expect(os.WriteFile(configPath, input, 0600)).To(Succeed())

		var config files.RootConfig
		Expect(yaml.Unmarshal(input, &config)).To(Succeed())
		Expect(configureInClusterConfig(configPath, &config, files.DeploymentStorageConfig{})).To(Succeed())
		Expect(config.Cluster.PgOperator.Enabled).To(BeTrue())
		Expect(config.Cluster.PgOperator.ManagedExternally).To(BeFalse())

		packaged := readMergedConfig(configPath)["cluster"].(map[string]any)["pgOperator"]
		Expect(packaged).To(HaveKeyWithValue("enabled", false))
		Expect(packaged).To(HaveKeyWithValue("managedExternally", true))
		Expect(packaged).To(HaveKeyWithValue("override",
			HaveKeyWithValue("cloudnative-pg", HaveKeyWithValue("replicaCount", 2))))
	})

	It("merges multiple config files in order and returns a single parsed config path", func() {
		tmpDir, err := os.MkdirTemp("", "install-config-merge-*")

		Expect(err).ToNot(HaveOccurred())
		defer func() {
			Expect(os.RemoveAll(tmpDir)).To(Succeed())
		}()

		basePath := filepath.Join(tmpDir, "base.yaml")
		Expect(os.WriteFile(basePath, []byte(`
dataCenter:
  id: 1
  name: dc-base
  city: Base City
  countryCode: DE
secrets:
  baseDir: /base/secrets
registry:
  server: registry.base.example.com
cluster:
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  domain: base.example.com
  workspaceHostingBaseDomain: ws.base.example.com
  customDomains:
    cNameBaseDomain: cname.base.example.com
  deployConfig:
    images: {}
pcApps:
  spec:
    source:
      targetRevision: from-base
`), 0644)).To(Succeed())

		overlayPath := filepath.Join(tmpDir, "overlay.yaml")
		Expect(os.WriteFile(overlayPath, []byte(`
dataCenter:
  name: dc-overlay
registry:
  server: registry.overlay.example.com
codesphere:
  domain: overlay.example.com
pcApps:
  spec:
    source:
      helm:
        valuesObject:
          featureFlags:
            enabled: true
`), 0644)).To(Succeed())

		opts := &InstallCodesphereOpts{
			Configs: []string{basePath, overlayPath},
		}

		effectiveOpts, cfg, cleanup, err := prepareInstallConfig(opts, installer.NewConfig())
		Expect(err).ToNot(HaveOccurred())

		defer cleanup()

		Expect(effectiveOpts.ConfigPath).ToNot(BeEmpty())
		Expect(effectiveOpts.ConfigPath).ToNot(Equal(basePath))
		Expect(effectiveOpts.ConfigPath).ToNot(Equal(overlayPath))
		Expect(filepath.Base(effectiveOpts.ConfigPath)).To(Equal("config.yaml"))
		Expect(effectiveOpts.Vault).To(Equal(""))
		Expect(cfg.Datacenter.ID).To(Equal(1))
		Expect(cfg.Datacenter.Name).To(Equal("dc-overlay"))
		Expect(cfg.Datacenter.City).To(Equal("Base City"))
		Expect(cfg.Registry).ToNot(BeNil())
		Expect(cfg.Registry.Server).To(Equal("registry.overlay.example.com"))
		Expect(cfg.Codesphere.Domain).To(Equal("overlay.example.com"))
		Expect(cfg.Codesphere.WorkspaceHostingBaseDomain).To(Equal("ws.base.example.com"))
		Expect(cfg.PcApps).To(HaveKey("spec"))
		spec := cfg.PcApps["spec"].(map[string]interface{})
		source := spec["source"].(map[string]interface{})
		Expect(source["targetRevision"]).To(Equal("from-base"))
		helm := source["helm"].(map[string]interface{})
		valuesObject := helm["valuesObject"].(map[string]interface{})
		featureFlags := valuesObject["featureFlags"].(map[string]interface{})
		Expect(featureFlags["enabled"]).To(BeTrue())

		_, statErr := os.Stat(effectiveOpts.ConfigPath)
		Expect(statErr).ToNot(HaveOccurred())

		cleanup()

		_, statErr = os.Stat(effectiveOpts.ConfigPath)
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	It("renders each config file with vault templating before merging", func() {
		if !installCodesphereSopsAndAgeAvailable() {
			Skip("sops and age-keygen not available")
		}

		tmpDir := GinkgoT().TempDir()
		basePath := filepath.Join(tmpDir, "base.yaml")
		overlayPath := filepath.Join(tmpDir, "overlay.yaml")
		vaultPath := filepath.Join(tmpDir, "prod.vault.yaml")
		plaintextVaultPath := filepath.Join(tmpDir, "prod.vault.plain.yaml")
		ageKeyPath := filepath.Join(tmpDir, "age_key.txt")

		Expect(os.WriteFile(basePath, []byte(`
dataCenter:
  id: 1
  name: dc-base
  city: '{{ secret "dcCity" }}'
  countryCode: DE
secrets:
  baseDir: /base/secrets
cluster:
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  releaseName: codesphere-test
  domain: '{{ secret "baseDomain" }}'
  workspaceHostingBaseDomain: ws.base.example.com
  customDomains:
    cNameBaseDomain: cname.base.example.com
  deployConfig:
    images: {}
`), 0644)).To(Succeed())
		Expect(os.WriteFile(overlayPath, []byte(`
dataCenter:
  name: '{{ secret "dcName" }}'
pcApps:
  spec:
    source:
      targetRevision: '{{ secret "pcAppsRevision" }}'
`), 0644)).To(Succeed())

		testVault := &files.InstallVault{
			Secrets: []files.SecretEntry{
				{Name: "dcCity", File: &files.SecretFile{Content: "Templated City"}},
				{Name: "baseDomain", File: &files.SecretFile{Content: "templated.example.com"}},
				{Name: "dcName", File: &files.SecretFile{Content: "dc-from-vault"}},
				{Name: "pcAppsRevision", File: &files.SecretFile{Content: "from-vault"}},
			},
		}
		vaultYAML, err := testVault.Marshal()
		Expect(err).ToNot(HaveOccurred())
		Expect(os.WriteFile(plaintextVaultPath, vaultYAML, 0600)).To(Succeed())
		Expect(exec.Command("age-keygen", "-o", ageKeyPath).Run()).To(Succeed())
		recipient, err := exec.Command("age-keygen", "-y", ageKeyPath).Output()
		Expect(err).ToNot(HaveOccurred())
		Expect(sops.EncryptFile(plaintextVaultPath, vaultPath, strings.TrimSpace(string(recipient)))).To(Succeed())

		opts := &InstallCodesphereOpts{
			Configs: []string{basePath, overlayPath},
			Vault:   vaultPath,
			PrivKey: ageKeyPath,
		}

		effectiveOpts, cfg, cleanup, err := prepareInstallConfig(opts, installer.NewConfig())
		Expect(err).ToNot(HaveOccurred())

		defer cleanup()

		Expect(effectiveOpts.Vault).To(Equal(vaultPath))
		Expect(cfg.Datacenter.City).To(Equal("Templated City"))
		Expect(cfg.Datacenter.Name).To(Equal("dc-from-vault"))
		Expect(cfg.Codesphere.Domain).To(Equal("templated.example.com"))
		Expect(cfg.PcApps).To(HaveKey("spec"))
		spec := cfg.PcApps["spec"].(map[string]interface{})
		source := spec["source"].(map[string]interface{})
		Expect(source["targetRevision"]).To(Equal("from-vault"))
	})

	Context("with secret templates in the codesphere block", func() {
		const codesphereSecretConfig = `
codesphere:
  override:
    clientSecret: '{{ secret "oidcClientSecret" }}'
`

		prepareWithVault := func(configs ...string) (files.RootConfig, error) {
			tmpDir := GinkgoT().TempDir()
			testVault := &files.InstallVault{
				Secrets: []files.SecretEntry{{Name: "oidcClientSecret", File: &files.SecretFile{Content: "from-vault"}}},
			}
			vaultYAML, err := testVault.Marshal()
			Expect(err).ToNot(HaveOccurred())

			vaultPath := filepath.Join(tmpDir, "prod.vault.yaml")
			Expect(os.WriteFile(vaultPath, vaultYAML, 0600)).To(Succeed())

			configPaths := []string{}

			for i, config := range configs {
				configPath := filepath.Join(tmpDir, fmt.Sprintf("config-%d.yaml", i))
				Expect(os.WriteFile(configPath, []byte(config), 0600)).To(Succeed())
				configPaths = append(configPaths, configPath)
			}

			opts := &InstallCodesphereOpts{Configs: configPaths, Vault: vaultPath, VaultType: "plain"}
			_, cfg, cleanup, err := prepareInstallConfig(opts, installer.NewConfig())
			cleanup()

			return cfg, err
		}

		It("rejects a config without a release name", func() {
			_, err := prepareWithVault(codesphereSecretConfig)

			Expect(err).To(MatchError(ContainSubstring("secret templates are not supported in the codesphere block: codesphere.override")))
		})

		It("names every codesphere key that uses a secret", func() {
			_, err := prepareWithVault(`
codesphere:
  override:
    clientSecret: '{{ secret "oidcClientSecret" }}'
  customDomains:
    - plain.example.com
    - '{{ secret "oidcClientSecret" }}'
`)

			Expect(err).To(MatchError(HaveSuffix(": codesphere.customDomains, codesphere.override")))
		})

		It("accepts a secret outside the codesphere block", func() {
			cfg, err := prepareWithVault(`
cluster:
  certificates:
    override:
      api-token: '{{ secret "oidcClientSecret" }}'
`)

			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Cluster.Certificates.Override).To(HaveKeyWithValue("api-token", "from-vault"))
		})

		It("accepts the secret when an overlay sets the release name", func() {
			cfg, err := prepareWithVault(codesphereSecretConfig, "codesphere:\n  releaseName: codesphere-preview\n")

			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Codesphere.Override).To(HaveKeyWithValue("clientSecret", "from-vault"))
		})

		It("accepts the config when an overlay replaces the secret with a literal", func() {
			cfg, err := prepareWithVault(codesphereSecretConfig, "codesphere:\n  override:\n    clientSecret: literal\n")

			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.Codesphere.Override).To(HaveKeyWithValue("clientSecret", "literal"))
		})
	})

	It("supports a single config path", func() {
		tmpDir := GinkgoT().TempDir()
		configPath := filepath.Join(tmpDir, "config.yaml")
		Expect(os.WriteFile(configPath, []byte(fmt.Sprintf(`
dataCenter:
  id: 7
  name: dc-legacy
  city: Legacy City
  countryCode: DE
secrets:
  baseDir: %s
cluster:
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  domain: legacy.example.com
  workspaceHostingBaseDomain: ws.legacy.example.com
  customDomains:
    cNameBaseDomain: cname.legacy.example.com
  deployConfig:
    images: {}
`, filepath.ToSlash(tmpDir))), 0644)).To(Succeed())

		opts := &InstallCodesphereOpts{Configs: []string{configPath}}

		effectiveOpts, cfg, cleanup, err := prepareInstallConfig(opts, installer.NewConfig())
		Expect(err).ToNot(HaveOccurred())

		defer cleanup()

		Expect(effectiveOpts.Configs).To(Equal([]string{configPath}))
		Expect(cfg.Datacenter.ID).To(Equal(7))
		Expect(cfg.Datacenter.Name).To(Equal("dc-legacy"))
	})
})

func installCodesphereSopsAndAgeAvailable() bool {
	if _, err := exec.LookPath("sops"); err != nil {
		return false
	}

	if _, err := exec.LookPath("age-keygen"); err != nil {
		return false
	}

	return true
}

var _ = Describe("install codesphere vault type", func() {
	It("persists the registry flag override in the merged config while preserving registry options", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(configPath, []byte("registry:\n  server: ghcr.io\n  replaceImagesInBom: true\n"), 0600)).To(Succeed())
		opts, cfg, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{
			Configs: []string{configPath}, Registry: "registry.example.com:5000/team/",
		}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		Expect(cfg.Registry.Server).To(Equal("registry.example.com:5000/team"))
		Expect(cfg.Registry.ReplaceImagesInBom).To(BeTrue())

		persisted, err := installer.NewConfig().ParseConfigYaml(opts.ConfigPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(persisted.Registry).To(Equal(cfg.Registry))
	})

	It("overrides the configured registry through the inherited registry flag", func() {
		parent := &cobra.Command{Use: "install"}
		AddInstallCmd(parent, &util.GlobalOptions{})
		child, _, err := parent.Find([]string{"codesphere", "dependencies"})
		Expect(err).NotTo(HaveOccurred())
		Expect(child.InheritedFlags().Lookup("registry")).NotTo(BeNil())
	})
	It("accepts sops", func() {
		opts := &InstallCodesphereOpts{VaultType: string(vault.TypeSOPS), PrivKey: "age-key.txt", VaultSecretName: vault.VaultSecretName}
		Expect(validateInstallCodesphereVault(opts)).To(Succeed())
	})

	It("rejects plain vaults at the command boundary", func() {
		opts := &InstallCodesphereOpts{VaultType: string(vault.TypePlain), PrivKey: "age-key.txt"}
		err := validateInstallCodesphereVault(opts)
		Expect(err).To(MatchError(`install codesphere requires vault type "sops"`))
	})

	It("rejects a vault secret name Kubernetes would refuse", func() {
		opts := &InstallCodesphereOpts{VaultType: string(vault.TypeSOPS), PrivKey: "age-key.txt", VaultSecretName: "PR_42"}
		err := validateInstallCodesphereVault(opts)
		Expect(err).To(MatchError(ContainSubstring(`invalid secret name "PR_42"`)))
	})
})

var _ = Describe("ensureCodespherePackageForVersion", func() {
	It("accepts an install command without the legacy package flag", func() {
		parent := &cobra.Command{Use: "install"}
		AddInstallCmd(parent, &util.GlobalOptions{})
		child, _, err := parent.Find([]string{"codesphere"})
		Expect(err).NotTo(HaveOccurred())

		child.RunE = func(_ *cobra.Command, _ []string) error { return nil }

		parent.SetArgs([]string{"codesphere", "-c", "config.yaml"})
		Expect(parent.Execute()).To(Succeed())
	})
	It("gives the packaged installer a Service connection while retaining CNPG settings for dependencies", func() {
		path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		input := []byte(`cluster:
  pgOperator: {enabled: true}
postgres:
  mode: in-cluster
  migrationMode: exposed
  rolesPrefix: dc2
  k8sManagedConfig: {instances: 3}
  primary: {ip: 127.0.0.1}
codesphere:
  migration:
    postgres: {host: old-node}
  customPackageSetting: preserved
`)
		Expect(os.WriteFile(path, input, 0600)).To(Succeed())
		opts, cfg, cleanup, err := prepareInstallConfig(&InstallCodesphereOpts{
			Configs: []string{path}, SkipSteps: []string{"postgres"},
		}, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cleanup)
		Expect(opts.SkipSteps).To(ContainElement("postgres"))
		Expect(cfg.Postgres.Mode).To(Equal(files.PostgresModeInCluster))
		Expect(cfg.Postgres.K8sManagedConfig.Instances).To(Equal(3))
		Expect(shouldProvisionMasterdata(cfg)).To(BeTrue())

		raw, err := os.ReadFile(opts.ConfigPath)
		Expect(err).NotTo(HaveOccurred())

		var rendered map[string]any
		Expect(yaml.Unmarshal(raw, &rendered)).To(Succeed())
		Expect(rendered["codesphere"]).To(Equal(map[string]any{"customPackageSetting": "preserved"}))
		Expect(rendered["cluster"]).To(HaveKeyWithValue("pgOperator", map[string]any{"enabled": true}))
		Expect(rendered["postgres"]).To(Equal(map[string]any{
			"mode": "external", "rolesPrefix": "dc2", "serverAddress": "masterdata-rw.codesphere.svc.cluster.local",
			"altName": "masterdata-rw.codesphere.svc.cluster.local", "port": 5432, "database": "masterdata", "useSsl": true,
		}))
		Expect(os.ReadFile(path)).To(Equal(input))
	})

	It("preserves an explicit package without requiring operations or portal access", func() {
		opts := &InstallCodesphereOpts{Package: "offline-package.tar.gz"}
		Expect(ensureCodespherePackageForVersion(context.Background(), opts, files.RootConfig{}, env.NewMockEnv(GinkgoT()))).To(Succeed())
		Expect(opts.Package).To(Equal("offline-package.tar.gz"))
	})
	It("rejects a missing version before accessing the workdir", func() {
		Expect(ensureCodespherePackageForVersion(context.Background(), &InstallCodesphereOpts{}, files.RootConfig{}, env.NewMockEnv(GinkgoT()))).To(MatchError(ContainSubstring("operations.codesphere is required")))
	})
	It("uses the version from the merged config and preserves configured skip steps", func() {
		dir := GinkgoT().TempDir()
		base := filepath.Join(dir, "base.yaml")
		overlay := filepath.Join(dir, "overlay.yaml")

		Expect(os.WriteFile(base, []byte("operations:\n  codesphere: 1.94.0\n  skip: [ceph]\n"), 0600)).To(Succeed())
		Expect(os.WriteFile(overlay, []byte("operations:\n  codesphere: {version: 1.95.0, hash: abc123}\n"), 0600)).To(Succeed())
		original := &InstallCodesphereOpts{Configs: []string{base, overlay}}
		effective, cfg, cleanup, err := prepareInstallConfig(original, installer.NewConfig())
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		build := portal.Build{Version: "codesphere-v1.95.0", Hash: "abc123", Artifacts: []portal.Artifact{{Filename: "installer-lite.tar.gz"}}}
		sum := md5.Sum([]byte("cached package"))
		build.Artifacts[0].Md5Sum = hex.EncodeToString(sum[:])

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()

			switch r.URL.Path {
			case "/packages/codesphere":
				other := build
				other.Hash = "other-build"
				Expect(json.NewEncoder(w).Encode(portal.Builds{Builds: []portal.Build{build, other}})).To(Succeed())
			case "/packages/codesphere/download":
				Expect(r.Header.Get("Range")).To(Equal("bytes=14-"))
				w.WriteHeader(http.StatusPartialContent)
			default:
				Fail("unexpected package portal request: " + r.URL.Path)
			}
		}))
		defer server.Close()

		GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

		cached := filepath.Join(dir, build.BuildPackageFilename("installer-lite.tar.gz"))
		Expect(os.WriteFile(cached, []byte("cached package"), 0600)).To(Succeed())

		environment := env.NewMockEnv(GinkgoT())
		environment.EXPECT().GetOmsWorkdir().Return(dir)
		Expect(ensureCodespherePackageForVersion(context.Background(), effective, cfg, environment)).To(Succeed())
		Expect(effective.Package).To(Equal(cached))
		Expect(original.Package).To(BeEmpty())
		Expect(cfg.Operations.Skip).To(Equal([]string{"ceph"}))
	})
})

var _ = Describe("install registry check", func() {
	var (
		opts    *InstallCodesphereOpts
		mockEnv *env.MockEnv
	)

	writeConfig := func(config string) {
		configPath := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(configPath, []byte(config), 0600)).To(Succeed())

		opts.Configs = []string{configPath}
	}

	// writeVault encrypts secrets into a SOPS vault the way an operator's prod.vault.yaml is.
	writeVault := func(secrets ...files.SecretEntry) {
		tmpDir := GinkgoT().TempDir()
		plaintextPath := filepath.Join(tmpDir, "prod.vault.plain.yaml")
		opts.Vault = filepath.Join(tmpDir, "prod.vault.yaml")
		opts.PrivKey = filepath.Join(tmpDir, "age_key.txt")

		vaultYAML, err := (&files.InstallVault{Secrets: secrets}).Marshal()
		Expect(err).ToNot(HaveOccurred())
		Expect(os.WriteFile(plaintextPath, vaultYAML, 0600)).To(Succeed())
		Expect(exec.Command("age-keygen", "-o", opts.PrivKey).Run()).To(Succeed())
		recipient, err := exec.Command("age-keygen", "-y", opts.PrivKey).Output()
		Expect(err).ToNot(HaveOccurred())
		Expect(sops.EncryptFile(plaintextPath, opts.Vault, strings.TrimSpace(string(recipient)))).To(Succeed())
	}

	username := files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "user"}}
	password := files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "secret"}}

	BeforeEach(func() {
		if !installCodesphereSopsAndAgeAvailable() {
			Skip("sops and age-keygen not available")
		}

		// Without expectations, a command that gets past the check to the package step fails on it.
		mockEnv = env.NewMockEnv(GinkgoT())
		opts = &InstallCodesphereOpts{
			GlobalOptions:   &util.GlobalOptions{},
			Package:         "test-package.tar.gz",
			VaultType:       string(vault.TypeSOPS),
			VaultSecretName: vault.VaultSecretName,
		}

		writeConfig("registry:\n  server: registry.example.com\n")
		writeVault(username, password)
	})

	It("registry server and both credentials -> passes", func() {
		_, cfg, cleanup, err := prepareInstall(opts)
		Expect(err).NotTo(HaveOccurred())

		defer cleanup()

		Expect(cfg.Registry.Server).To(Equal("registry.example.com"))
	})

	It("no registry password -> names registryPassword", func() {
		writeVault(username)

		_, _, _, err := prepareInstall(opts)
		Expect(err).To(MatchError(ContainSubstring("vault secret registryPassword")))
	})

	It("vault that cannot be loaded -> names the vault", func() {
		opts.Vault = ""

		_, _, _, err := prepareInstall(opts)
		Expect(err).To(MatchError(ContainSubstring("failed to load the vault to check the registry")))
	})

	Context("without a registry server", func() {
		const registryError = "registry check failed: registry.server is required"

		BeforeEach(func() {
			writeConfig("codesphere:\n  deployConfig:\n    images: {}\n")
		})

		It("install codesphere fails before the package step", func() {
			c := InstallCodesphereCmd{Opts: opts, Env: mockEnv}
			Expect(c.Run(context.Background())).To(MatchError(ContainSubstring(registryError)))
		})

		It("install codesphere infra fails before the package step", func() {
			c := InstallCodesphereInfraCmd{Opts: opts, Env: mockEnv}
			Expect(c.Run(context.Background())).To(MatchError(ContainSubstring(registryError)))
		})

		It("install codesphere dependencies fails before the package step", func() {
			c := InstallCodesphereDepenciesCmd{Opts: opts, Env: mockEnv}
			Expect(c.Run(context.Background())).To(MatchError(ContainSubstring(registryError)))
		})

		It("install codesphere platform fails before the package step", func() {
			c := InstallCodespherePlatformCmd{Opts: opts, Env: mockEnv}
			Expect(c.Run(context.Background())).To(MatchError(ContainSubstring(registryError)))
		})
	})
})
