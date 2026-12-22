// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/cli/cmd/testutil"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault/sops"
	"github.com/codesphere-cloud/oms/internal/util"
)

var _ = Describe("ApplyProfile", func() {
	DescribeTable("profile application",
		func(profile string, wantErr bool, checkDatacenterName string) {
			icg := newPlainInstallConfigManager()

			err := icg.ApplyProfile(profile)
			if wantErr {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).NotTo(HaveOccurred())

				config := icg.GetInstallConfig()
				Expect(config.Datacenter.Name).To(Equal(checkDatacenterName))
			}
		},
		Entry("dev profile", "dev", false, "dev"),
		Entry("development profile", "development", false, "dev"),
		Entry("prod profile", "prod", false, "production"),
		Entry("production profile", "production", false, "production"),
		Entry("minimal profile", "minimal", false, "dev"),
		Entry("invalid profile", "invalid", true, ""),
	)

	Context("dev profile details", func() {
		It("sets correct dev profile configuration", func() {
			icg := newPlainInstallConfigManager()

			err := icg.ApplyProfile("dev")
			Expect(err).NotTo(HaveOccurred())

			config := icg.GetInstallConfig()
			Expect(config.Datacenter.ID).To(Equal(1))
			Expect(config.Datacenter.Name).To(Equal("dev"))
			Expect(config.Postgres.Mode).To(Equal("install"))
			Expect(config.Kubernetes.ManagedByCodesphere).To(BeTrue())
		})
	})
})

var _ = Describe("Init install-config command", func() {
	It("registers the Codesphere networking flags", func() {
		command, _, err := GetRootCmd().Find([]string{"init", "install-config"})
		Expect(err).NotTo(HaveOccurred())

		Expect(command.Flags().Lookup("public-ip")).NotTo(BeNil())
		Expect(command.Flags().Lookup("workspace-hosting-base-domain")).NotTo(BeNil())
		Expect(command.Flags().Lookup("custom-domains-cname-base-domain")).NotTo(BeNil())
		Expect(command.Flags().Lookup("dns-servers")).NotTo(BeNil())
	})
})

var _ = Describe("warnIfPublicIPUnreachable", func() {
	var output *bytes.Buffer

	BeforeEach(func() {
		output = &bytes.Buffer{}
		log.SetOutput(output)
		DeferCleanup(func() { log.SetOutput(os.Stderr) })
	})

	// The profiles default to this placeholder, which `install codesphere` rejects later.
	It("warns about the loopback placeholder", func() {
		warnIfPublicIPUnreachable(&files.RootConfig{Codesphere: files.CodesphereConfig{PublicIP: "127.0.0.1"}})

		Expect(output.String()).To(ContainSubstring("WARNING: codesphere.publicIp is not reachable from other machines: 127.0.0.1"))
		Expect(output.String()).To(ContainSubstring("--public-ip"))
	})

	It("stays silent for a reachable public IP", func() {
		warnIfPublicIPUnreachable(&files.RootConfig{Codesphere: files.CodesphereConfig{PublicIP: "203.0.113.10"}})

		Expect(output.String()).To(BeEmpty())
	})

	// Validation already reports a missing public IP as an error.
	It("stays silent for a missing public IP", func() {
		warnIfPublicIPUnreachable(&files.RootConfig{})

		Expect(output.String()).To(BeEmpty())
	})
})

var _ = Describe("UpdateConfigFromOpts", func() {
	It("uses postgres-server as the primary hostname in install mode", func() {
		config := &files.RootConfig{
			Postgres: files.PostgresConfig{
				Mode:          "install",
				ServerAddress: "localhost",
				Primary: &files.PostgresPrimaryConfig{
					IP:       "127.0.0.1",
					Hostname: "localhost",
				},
			},
		}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			PostgresMode:          "install",
			PostgresPrimaryIP:     "1.2.3.4",
			PostgresServerAddress: "test-server",
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Postgres.ServerAddress).To(BeEmpty())
		Expect(config.Postgres.Primary).NotTo(BeNil())
		Expect(config.Postgres.Primary.IP).To(Equal("1.2.3.4"))
		Expect(config.Postgres.Primary.Hostname).To(Equal("test-server"))
	})

	It("sets the Ceph SSH user from --ceph-ssh-user", func() {
		config := &files.RootConfig{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{CephSSHUser: "cephadmin"}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Ceph.SSHUser).To(Equal("cephadmin"))
	})

	It("uses postgres-server as the server address in external mode", func() {
		config := &files.RootConfig{Postgres: files.PostgresConfig{Mode: "external"}}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			PostgresMode:          "external",
			PostgresServerAddress: "postgres.example.com:5432",
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Postgres.ServerAddress).To(Equal("postgres.example.com:5432"))
	})

	It("sets openfga backups config and vault secrets when enabled", func() {
		config := &files.RootConfig{}
		vault := &files.InstallVault{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			OpenfgaBackupsEnabled:         true,
			OpenfgaBackupsDestinationPath: "s3://backup-openfga",
			OpenfgaBackupsEndpointURL:     "https://storage.googleapis.com",
			OpenfgaBackupsSchedule:        "0 */30 * * * *",
			OpenfgaBackupsRetentionPolicy: "7d",
			OpenfgaBackupsAccessKeyID:     "access-id",
			OpenfgaBackupsSecretAccessKey: "secret-key",
		}}

		command.updateConfigFromOpts(config, vault)

		Expect(config.Codesphere.OpenfgaBackups).NotTo(BeNil())
		Expect(config.Codesphere.OpenfgaBackups.Enabled).To(BeTrue())
		Expect(config.Codesphere.OpenfgaBackups.DestinationPath).To(Equal("s3://backup-openfga"))
		Expect(config.Codesphere.OpenfgaBackups.EndpointURL).To(Equal("https://storage.googleapis.com"))
		Expect(config.Codesphere.OpenfgaBackups.Schedule).To(Equal("0 */30 * * * *"))
		Expect(config.Codesphere.OpenfgaBackups.RetentionPolicy).To(Equal("7d"))

		accessKey := vault.GetSecret(files.SecretOpenfgaDbBackupAccessKeyID)
		Expect(accessKey).NotTo(BeNil())
		Expect(accessKey.Fields.Password).To(Equal("access-id"))

		secretKey := vault.GetSecret(files.SecretOpenfgaDbBackupSecretAccessKey)
		Expect(secretKey).NotTo(BeNil())
		Expect(secretKey.Fields.Password).To(Equal("secret-key"))
	})

	It("sets the SSH workspace proxy service", func() {
		config := &files.RootConfig{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			SSHWorkspaceProxyServiceType:     "NodePort",
			SSHWorkspaceProxyServiceNodePort: 31022,
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{Type: "NodePort", NodePort: 31022}))
	})

	It("sets the SSH workspace proxy load balancer IP and annotations", func() {
		config := &files.RootConfig{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			SSHWorkspaceProxyServiceType:           "LoadBalancer",
			SSHWorkspaceProxyServiceNodePort:       30022,
			SSHWorkspaceProxyServiceLoadBalancerIP: "203.0.113.22",
			SSHWorkspaceProxyServiceAnnotations:    map[string]string{"metallb.universe.tf/loadBalancerIPs": "203.0.113.22"},
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		// The node port only applies to NodePort services, so it stays out of the config.
		Expect(config.Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{
			Type:           "LoadBalancer",
			LoadBalancerIP: "203.0.113.22",
			Annotations:    map[string]string{"metallb.universe.tf/loadBalancerIPs": "203.0.113.22"},
		}))
	})

	It("keeps the SSH workspace proxy base domain when setting its service", func() {
		config := &files.RootConfig{Codesphere: files.CodesphereConfig{
			SSHWorkspaceProxy: &files.SSHWorkspaceProxyConfig{BaseDomain: "ssh.example.com"},
		}}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			SSHWorkspaceProxyServiceType:     "LoadBalancer",
			SSHWorkspaceProxyServiceNodePort: 30022,
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Codesphere.SSHWorkspaceProxy.BaseDomain).To(Equal("ssh.example.com"))
		Expect(config.Codesphere.SSHWorkspaceProxy.Service.Type).To(Equal("LoadBalancer"))
	})

	It("sets the Codesphere public IP", func() {
		config := &files.RootConfig{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{CodespherePublicIP: "203.0.113.10"}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Codesphere.PublicIP).To(Equal("203.0.113.10"))
	})

	It("does not set openfga backups config when not enabled", func() {
		config := &files.RootConfig{}
		command := &InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			OpenfgaBackupsDestinationPath: "s3://ignored",
		}}

		command.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Codesphere.OpenfgaBackups).To(BeNil())
	})
})

var _ = Describe("ValidateConfig", func() {
	var (
		configFile  *os.File
		vaultFile   *os.File
		validConfig string
		validVault  string
	)

	BeforeEach(func() {
		var err error

		configFile, err = os.CreateTemp("", "config-*.yaml")
		Expect(err).NotTo(HaveOccurred())

		vaultFile, err = os.CreateTemp("", "vault-*.yaml")
		Expect(err).NotTo(HaveOccurred())

		validConfig = `dataCenter:
  id: 1
  name: test
  city: Berlin
  countryCode: DE
secrets:
  baseDir: /root/secrets
postgres:
  mode: external
  serverAddress: postgres.example.com:5432
ceph:
  cephAdmSshKey:
    publicKey: ssh-rsa TEST
  nodesSubnet: 10.53.101.0/24
  hosts:
    - hostname: ceph-1
      ipAddress: 10.53.101.2
      isMaster: true
  osds: []
kubernetes:
  managedByCodesphere: false
  podCidr: 100.96.0.0/11
  serviceCidr: 100.64.0.0/13
cluster:
  certificates:
    ca:
      algorithm: RSA
      keySizeBits: 2048
      certPem: "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----"
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  domain: codesphere.example.com
  workspaceHostingBaseDomain: ws.example.com
  publicIp: 1.2.3.4
  customDomains:
    cNameBaseDomain: custom.example.com
  dnsServers:
    - 8.8.8.8
  internal: []
  preview: {}
  features: {}
  deployConfig:
    images:
      ubuntu-24.04:
        name: Ubuntu 24.04
        supportedUntil: "2028-05-31"
        flavors:
          default:
            image:
              bomRef: workspace-agent-24.04
            pool:
              1: 1
  plans:
    hostingPlans:
      1:
        cpuTenth: 10
        gpuParts: 0
        memoryMb: 2048
        storageMb: 20480
        tempStorageMb: 1024
    workspacePlans:
      1:
        name: Standard
        hostingPlanId: 1
        maxReplicas: 3
        onDemand: true
`

		validVault = `secrets:
  - name: tokenPrivateKey
    file:
      name: key.pem
      content: "-----BEGIN PRIVATE KEY-----\nTOKEN\n-----END PRIVATE KEY-----"
  - name: tokenPublicKey
    file:
      name: key.pub
      content: "-----BEGIN PUBLIC KEY-----\nTOKEN-PUB\n-----END PUBLIC KEY-----"
  - name: cephSshPrivateKey
    file:
      name: id_rsa
      content: "-----BEGIN RSA PRIVATE KEY-----\nTEST\n-----END RSA PRIVATE KEY-----"
  - name: selfSignedCaKeyPem
    file:
      name: key.pem
      content: "-----BEGIN RSA PRIVATE KEY-----\nCA\n-----END RSA PRIVATE KEY-----"
  - name: domainAuthPrivateKey
    file:
      name: key.pem
      content: "-----BEGIN EC PRIVATE KEY-----\nDOMAIN\n-----END EC PRIVATE KEY-----"
  - name: domainAuthPublicKey
    file:
      name: key.pem
      content: "-----BEGIN PUBLIC KEY-----\nDOMAIN-PUB\n-----END PUBLIC KEY-----"
  - name: wsProxyAgentSessionRenewSecret
    fields:
      password: codesphere-test-renew-secret
`
	})

	AfterEach(func() {
		_ = os.Remove(configFile.Name())
		_ = os.Remove(vaultFile.Name())
	})

	Context("valid configuration", func() {
		It("validates successfully", func() {
			if !testutil.SopsAndAgeAvailable() {
				Skip("sops and age-keygen not available")
			}

			_, err := configFile.WriteString(validConfig)
			Expect(err).NotTo(HaveOccurred())
			err = configFile.Close()
			Expect(err).NotTo(HaveOccurred())

			err = vaultFile.Close()
			Expect(err).NotTo(HaveOccurred())

			tempDir := GinkgoT().TempDir()
			ageKeyPath := filepath.Join(tempDir, "age_key.txt")
			plaintextVaultPath := filepath.Join(tempDir, "prod.vault.plain.yaml")
			Expect(os.WriteFile(plaintextVaultPath, []byte(validVault), 0600)).To(Succeed())
			Expect(exec.Command("age-keygen", "-o", ageKeyPath).Run()).To(Succeed())
			recipient, err := exec.Command("age-keygen", "-y", ageKeyPath).Output()
			Expect(err).NotTo(HaveOccurred())
			Expect(sops.EncryptFile(plaintextVaultPath, vaultFile.Name(), strings.TrimSpace(string(recipient)))).To(Succeed())

			previousAgeKeyFile, hadPreviousAgeKeyFile := os.LookupEnv("SOPS_AGE_KEY_FILE")

			Expect(os.Setenv("SOPS_AGE_KEY_FILE", ageKeyPath)).To(Succeed())
			DeferCleanup(func() {
				if hadPreviousAgeKeyFile {
					Expect(os.Setenv("SOPS_AGE_KEY_FILE", previousAgeKeyFile)).To(Succeed())
					return
				}

				Expect(os.Unsetenv("SOPS_AGE_KEY_FILE")).To(Succeed())
			})

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					ConfigFile:   configFile.Name(),
					VaultFile:    vaultFile.Name(),
					ValidateOnly: true,
				},
				FileWriter: util.NewFilesystemWriter(),
			}

			icg := newSOPSInstallConfigManager()
			err = c.validateOnly(icg)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Context("invalid datacenter", func() {
		It("fails validation", func() {
			invalidConfig := `dataCenter:
  id: 0
  name: ""
secrets:
  baseDir: /root/secrets
postgres:
  serverAddress: postgres.example.com:5432
ceph:
  hosts: []
kubernetes:
  managedByCodesphere: true
cluster:
  certificates:
    ca:
      algorithm: RSA
      keySizeBits: 2048
      certPem: "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----"
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  domain: ""
  deployConfig:
    images: {}
  plans:
    hostingPlans: {}
    workspacePlans: {}
`

			_, err := configFile.WriteString(invalidConfig)
			Expect(err).NotTo(HaveOccurred())
			err = configFile.Close()
			Expect(err).NotTo(HaveOccurred())

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					ConfigFile:   configFile.Name(),
					ValidateOnly: true,
				},
				FileWriter: util.NewFilesystemWriter(),
			}

			icg := newPlainInstallConfigManager()
			err = c.validateOnly(icg)
			Expect(err).To(HaveOccurred())
		})
	})

	Context("invalid IP address", func() {
		It("fails validation", func() {
			configWithInvalidIP := `dataCenter:
  id: 1
  name: test
  city: Berlin
  countryCode: DE
secrets:
  baseDir: /root/secrets
postgres:
  serverAddress: postgres.example.com:5432
ceph:
  cephAdmSshKey:
    publicKey: ssh-rsa TEST
  nodesSubnet: 10.53.101.0/24
  hosts:
    - hostname: ceph-1
      ipAddress: invalid-ip-address
      isMaster: true
  osds: []
kubernetes:
  managedByCodesphere: true
  controlPlanes:
    - ipAddress: 10.0.0.1
cluster:
  certificates:
    ca:
      algorithm: RSA
      keySizeBits: 2048
      certPem: "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----"
  gateway:
    serviceType: LoadBalancer
  publicGateway:
    serviceType: LoadBalancer
codesphere:
  domain: codesphere.example.com
  deployConfig:
    images: {}
  plans:
    hostingPlans: {}
    workspacePlans: {}
`

			_, err := configFile.WriteString(configWithInvalidIP)
			Expect(err).NotTo(HaveOccurred())
			err = configFile.Close()
			Expect(err).NotTo(HaveOccurred())

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					ConfigFile:   configFile.Name(),
					ValidateOnly: true,
				},
				FileWriter: util.NewFilesystemWriter(),
			}

			icg := newPlainInstallConfigManager()
			err = c.validateOnly(icg)
			Expect(err).To(HaveOccurred())
		})
	})
})
