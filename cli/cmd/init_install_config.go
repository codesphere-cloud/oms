// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	csio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/installer/vault/sops"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	"github.com/spf13/cobra"
	"k8s.io/utils/ptr"
)

// InitInstallConfigCmd implements the init install-config command.
type InitInstallConfigCmd struct {
	cmd                   *cobra.Command
	Opts                  *InitInstallConfigOpts
	FileWriter            intutil.FileIO
	generatedAgeKey       string
	generatedAgeRecipient string
}

// InitInstallConfigOpts holds the flags of the init install-config command.
type InitInstallConfigOpts struct {
	*util.GlobalOptions

	ConfigFile string
	VaultFile  string
	VaultType  string
	AgeKey     string

	CodesphereVersion    string
	CodesphereHash       string
	Profile              string
	AnsibleInventoryFile string

	ValidateOnly   bool
	WithComments   bool
	Interactive    bool
	GenerateKeys   bool
	SSHKeyType     string
	SecretsBaseDir string

	DatacenterID          int
	DatacenterName        string
	DatacenterCity        string
	DatacenterCountryCode string

	Deployment files.DeploymentConfig

	RegistryServer              string
	RegistryReplaceImagesInBom  bool
	RegistryLoadContainerImages bool

	PostgresMode            string
	PostgresPrimaryIP       string
	PostgresPrimaryHostname string
	PostgresReplicaIP       string
	PostgresReplicaName     string
	PostgresServerAddress   string

	CephCsiKubeletDir string
	CephNodesSubnet   string
	CephSSHUser       string
	CephHosts         []files.CephHostConfig

	KubernetesManagedByCodesphere bool
	KubernetesWireGuard           bool
	KubernetesAPIServerHost       string
	KubernetesControlPlanes       []string
	KubernetesWorkers             []string
	KubernetesPodCIDR             string
	KubernetesServiceCIDR         string

	ClusterGatewayServiceType       string
	ClusterGatewayIPAddresses       []string
	ClusterPublicGatewayServiceType string
	ClusterPublicGatewayIPAddresses []string

	MetalLBEnabled bool
	MetalLBPools   []files.MetalLBPool

	ACMEEnabled       bool
	ACMEIssuerName    string
	ACMEEmail         string
	ACMEServer        string
	ACMEEABKeyID      string
	ACMEEABMacKey     string
	ACMEDNS01Provider string

	ACMECustomDomainsEABKeyID  string
	ACMECustomDomainsEABMacKey string

	CodesphereDomain                       string
	CodespherePublicIP                     string
	CodesphereWorkspaceHostingBaseDomain   string
	CodesphereCustomDomainsCNameBaseDomain string
	CodesphereDNSServers                   []string
	CodesphereWorkspaceImageBomRef         string
	CodesphereHostingPlanCPUTenth          int
	CodesphereHostingPlanMemoryMb          int
	CodesphereHostingPlanStorageMb         int
	CodesphereHostingPlanTempStorageMb     int
	CodesphereWorkspacePlanName            string
	CodesphereWorkspacePlanMaxReplicas     int

	SSHWorkspaceProxyServiceType           string
	SSHWorkspaceProxyServiceNodePort       int
	SSHWorkspaceProxyServiceLoadBalancerIP string
	SSHWorkspaceProxyServiceAnnotations    map[string]string

	CodesphereOpenBaoURI      string
	CodesphereOpenBaoEngine   string
	CodesphereOpenBaoUser     string
	CodesphereOpenBaoPassword string

	OpenfgaBackupsEnabled         bool
	OpenfgaBackupsDestinationPath string
	OpenfgaBackupsEndpointURL     string
	OpenfgaBackupsSchedule        string
	OpenfgaBackupsRetentionPolicy string
	OpenfgaBackupsAccessKeyID     string
	OpenfgaBackupsSecretAccessKey string
}

// RunE creates the install config manager for the configured vault type and generates the install config.
func (c *InitInstallConfigCmd) RunE(cmd *cobra.Command, _ []string) error {
	vaultType, err := vault.ParseType(c.Opts.VaultType)
	if err != nil {
		return fmt.Errorf("failed to parse vault type %s: %w", c.Opts.VaultType, err)
	}

	if vaultType == vault.TypeSOPS && sops.ValidateConfiguration(c.Opts.AgeKey) != nil {
		if err := c.generateMissingAgeKey(); err != nil {
			return err
		}
	}

	icg, err := installer.NewInstallConfigManager(c.Opts.VaultType, c.Opts.AgeKey)
	if err != nil {
		return fmt.Errorf("failed to initialize config manager: %w", err)
	}

	return c.InitInstallConfig(cmd.Context(), icg)
}

// generateMissingAgeKey is called for a SOPS vault without a configured age key. It
// generates a fresh age key in memory, makes it available to SOPS and keeps it so it
// can be shown to the user once.
func (c *InitInstallConfigCmd) generateMissingAgeKey() error {
	if c.Opts.ValidateOnly {
		return missingAgeKeyError(fmt.Sprintf("reading the SOPS vault %s", c.Opts.VaultFile))
	}

	encrypted, err := vault.IsEncryptedFile(c.FileWriter, c.Opts.VaultFile)
	if err != nil {
		return fmt.Errorf("failed to check if %s is encrypted: %w", c.Opts.VaultFile, err)
	}

	if encrypted {
		return missingAgeKeyError(fmt.Sprintf("%s is already SOPS-encrypted; replacing it", c.Opts.VaultFile))
	}

	secretKey, recipient, err := sops.GenerateAgeIdentity()
	if err != nil {
		return fmt.Errorf("failed to generate age identity: %w", err)
	}

	if err := sops.SetGeneratedAgeKey(secretKey); err != nil {
		return fmt.Errorf("failed to set generated age key: %w", err)
	}

	c.generatedAgeKey = secretKey
	c.generatedAgeRecipient = recipient

	log.Println("No age key configured (--age-key, SOPS_AGE_KEY or SOPS_AGE_KEY_FILE); generating a new age key to encrypt the vault.")

	return nil
}

// missingAgeKeyError explains the options when an operation needs an age key.
func missingAgeKeyError(operation string) error {
	return fmt.Errorf("%s requires an age key: pass --age-key or set SOPS_AGE_KEY/SOPS_AGE_KEY_FILE, "+
		"or use --vault-type plain. CAUTION: --vault-type plain stores unencrypted secrets on disk, do not use it in production", operation)
}

// AddInitInstallConfigCmd registers the install-config command on the init command.
func AddInitInstallConfigCmd(init *cobra.Command, opts *util.GlobalOptions) {
	c := InitInstallConfigCmd{
		cmd: &cobra.Command{
			Use:   "install-config",
			Short: "Initialize Codesphere installer configuration files",
			Long: csio.Long(`Initialize config.yaml and prod.vault.yaml for the Codesphere installer.
			
			This command generates two files:
			- config.yaml: Main configuration (infrastructure, networking, plans)
			- prod.vault.yaml: Secrets file (keys, certificates, passwords)
			
			Note: When using ansible-inventory make sure the inventory follows our supported structure.
			Supported YAML format (where 'hosts' is a dictionary of hostname keys):
			- <k8s-cp|k8s-workers|ceph>.hosts.<hostname>.private_ip

			Supports configuration profiles for common scenarios:
			- dev: Single-node development setup
			- production: HA multi-node setup
			- minimal: Minimal testing setup
			`),
			Example: util.FormatExamples("init install-config", []csio.Example{
				{Cmd: "-c config.yaml --vault prod.vault.yaml", Desc: "Create config files interactively"},
				{Cmd: "--profile dev --codesphere-version 1.111.0 --codesphere-hash abc123 -c config.yaml --vault prod.vault.yaml", Desc: "Use dev profile with defaults"},
				{Cmd: "--profile production -c config.yaml --vault prod.vault.yaml", Desc: "Use production profile"},
				{Cmd: "--profile production -c config.yaml --ansible-inventory inventory.yaml", Desc: "Use ansible inventory for host definitions"},
				{Cmd: "--validate -c config.yaml --vault prod.vault.yaml", Desc: "Validate existing configuration files"},
			}),
		},
		Opts:       &InitInstallConfigOpts{GlobalOptions: opts},
		FileWriter: intutil.NewFilesystemWriter(),
	}

	c.cmd.Flags().StringVar(&c.Opts.CodesphereVersion, "codesphere-version", "", "Codesphere version to write to operations.codesphere.version")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereHash, "codesphere-hash", "", "Optional Codesphere build hash to write to operations.codesphere.hash")
	c.cmd.Flags().StringVarP(&c.Opts.ConfigFile, "config", "c", "config.yaml", "Output file path for config.yaml")
	c.cmd.Flags().StringVar(&c.Opts.VaultFile, "vault", "prod.vault.yaml", "Output file path for prod.vault.yaml")
	c.cmd.Flags().StringVar(&c.Opts.VaultType, "vault-type", "sops", "Vault storage type (sops or plain)")
	c.cmd.Flags().StringVar(&c.Opts.AgeKey, "age-key", "", "Path to the age private key for the sops vault (falls back to SOPS_AGE_KEY or SOPS_AGE_KEY_FILE; if none is set, a new key is generated and printed once)")

	c.cmd.Flags().StringVar(&c.Opts.Profile, "profile", "", "Use a predefined configuration profile (dev, production, minimal)")
	c.cmd.Flags().StringVar(&c.Opts.AnsibleInventoryFile, "ansible-inventory", "", "Path to Ansible inventory file to import host information from")

	c.cmd.Flags().BoolVar(&c.Opts.ValidateOnly, "validate", false, "Validate existing config files instead of creating new ones")
	c.cmd.Flags().BoolVar(&c.Opts.WithComments, "with-comments", false, "Add helpful comments to the generated YAML files")
	c.cmd.Flags().BoolVar(&c.Opts.Interactive, "interactive", true, "Enable interactive prompting (version and hash flags provide prompt defaults)")
	c.cmd.Flags().BoolVar(&c.Opts.GenerateKeys, "generate-keys", true, "Generate SSH keys and certificates")
	c.cmd.Flags().StringVar(&c.Opts.SSHKeyType, "ssh-key-type", string(secrets.DefaultSSHKeyType),
		fmt.Sprintf("Type of the generated SSH keys (%s for ECDSA P-384, %s for RSA-4096)", secrets.SSHKeyTypeECDSA, secrets.SSHKeyTypeRSA))
	c.cmd.Flags().StringVar(&c.Opts.SecretsBaseDir, "secrets-dir", "/root/secrets",
		"Directory containing prod.vault.yaml on the installer host, used for classic secret staging and as a fallback when installing without --vault")

	// Datacenter
	c.cmd.Flags().IntVar(&c.Opts.DatacenterID, "dc-id", 0, "Datacenter ID")
	c.cmd.Flags().StringVar(&c.Opts.DatacenterName, "dc-name", "", "Datacenter name")
	c.cmd.Flags().StringVar(&c.Opts.DatacenterCity, "dc-city", "", "Datacenter city")
	c.cmd.Flags().StringVar(&c.Opts.DatacenterCountryCode, "dc-country-code", "", "Datacenter country code")

	// Registry
	c.cmd.Flags().StringVar(&c.Opts.RegistryServer, "registry-server", "", "Server for container registry")

	deployment := &c.Opts.Deployment
	storage := &deployment.Storage
	flags := c.cmd.Flags()
	flags.StringVar(&deployment.Mode, "deployment-mode", "", "Deployment mode (classic or in-cluster). Defaults to classic. Storage flags require explicit in-cluster mode")
	flags.StringVar(&storage.Engine, "storage-engine", "", "In-cluster storage engine (existing-csi, local, or rook-ceph)")
	flags.StringVar(&storage.LocalPath, "storage-local-path", "", "Absolute directory to export with local NFS")
	flags.StringVar(&storage.WorkspaceStorageClass, "workspace-storage-class", "", "StorageClass for workspace RWX volumes")
	flags.StringVar(&storage.RWOStorageClass, "rwo-storage-class", "", "Default RWO StorageClass for PostgreSQL, Prometheus, workspace OpenSearch, and managed Valkey, RabbitMQ, and ClickHouse")
	flags.StringVar(&storage.PostgresStorageClass, "postgres-storage-class", "", "Optional PostgreSQL override for the shared RWO StorageClass")
	flags.StringVar(&storage.PrometheusStorageClass, "prometheus-storage-class", "", "Optional Prometheus override for the shared RWO StorageClass")
	flags.StringVar(&storage.RookDevicePathFilter, "rook-device-path-filter", "", "Regular expression matching the dedicated Rook OSD device paths")
	flags.StringVar(&storage.KubeletDir, "storage-kubelet-dir", "", "Non-default kubelet root directory for local NFS or Rook CSI")

	// Postgres
	c.cmd.Flags().StringVar(&c.Opts.PostgresMode, "postgres-mode", "", "PostgreSQL setup mode (install, external, or in-cluster). Defaults to managed PostgreSQL for in-cluster deployments")
	c.cmd.Flags().StringVar(&c.Opts.PostgresServerAddress, "postgres-server", "", "PostgreSQL server: primary hostname in install mode, connection address in external mode")
	c.cmd.Flags().StringVar(&c.Opts.PostgresPrimaryIP, "postgres-primary-ip", "", "Primary PostgreSQL server IP")

	// K8s
	c.cmd.Flags().BoolVar(&c.Opts.KubernetesManagedByCodesphere, "k8s-managed", true, "Use Codesphere-managed Kubernetes")
	c.cmd.Flags().BoolVar(&c.Opts.KubernetesWireGuard, "k8s-wireguard", files.DefaultKubernetesWireGuard, "Enable Calico WireGuard for Codesphere-managed Kubernetes")
	c.cmd.Flags().StringSliceVar(&c.Opts.KubernetesControlPlanes, "k8s-control-plane", []string{}, "K8s control plane IPs (comma-separated)")
	c.cmd.Flags().StringVar(&c.Opts.KubernetesPodCIDR, "k8s-pod-cidr", "", "Pod CIDR (required when --k8s-managed=false)")
	c.cmd.Flags().StringVar(&c.Opts.KubernetesServiceCIDR, "k8s-service-cidr", "", "Service CIDR (required when --k8s-managed=false)")

	// Ceph
	c.cmd.Flags().StringVar(&c.Opts.CephCsiKubeletDir, "ceph-csi-kubelet-dir", "", "Directory of kubelet for ceph csi. Required for some cloud providers")
	c.cmd.Flags().StringVar(&c.Opts.CephNodesSubnet, "ceph-nodes-subnet", "", "CIDR subnet for ceph nodes")
	c.cmd.Flags().StringVar(&c.Opts.CephSSHUser, "ceph-ssh-user", "", "Account cephadm uses to log in to the Ceph hosts instead of root. Needs passwordless sudo and the cephadm public key in its authorized_keys on every Ceph host")

	// ACME
	c.cmd.Flags().BoolVar(&c.Opts.ACMEEnabled, "acme-enabled", false, "Enable ACME certificate issuer")
	c.cmd.Flags().StringVar(&c.Opts.ACMEIssuerName, "acme-issuer-name", "acme-issuer", "Name for the ACME ClusterIssuer")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEmail, "acme-email", "", "Email address for ACME account registration")
	c.cmd.Flags().StringVar(&c.Opts.ACMEServer, "acme-server", "https://acme-v02.api.letsencrypt.org/directory", "ACME server URL")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEABKeyID, "acme-eab-key-id", "", "External Account Binding key ID (required by some ACME providers)")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEABMacKey, "acme-eab-mac-key", "", "External Account Binding MAC key (required by some ACME providers)")
	c.cmd.Flags().StringVar(&c.Opts.ACMECustomDomainsEABKeyID, "acme-custom-domains-eab-key-id", "", "External Account Binding key ID for custom-domain certificates (must differ from --acme-eab-key-id)")
	c.cmd.Flags().StringVar(&c.Opts.ACMECustomDomainsEABMacKey, "acme-custom-domains-eab-mac-key", "", "External Account Binding MAC key for custom-domain certificates")
	c.cmd.Flags().StringVar(&c.Opts.ACMEDNS01Provider, "acme-dns01-provider", "", "DNS provider for DNS-01 solver (e.g., cloudflare)")

	c.cmd.Flags().StringVar(&c.Opts.CodesphereDomain, "domain", "", "Domain users visit to manage resources deployed on Codesphere")
	c.cmd.Flags().StringVar(&c.Opts.CodespherePublicIP, "public-ip", "", "Public IP that custom domains' A records point to (public gateway IP)")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereWorkspaceHostingBaseDomain, "workspace-hosting-base-domain", "", "Workspace hosting base domain")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereCustomDomainsCNameBaseDomain, "custom-domains-cname-base-domain", "",
		"Base domain for the CNAME targets Codesphere gives users when they connect custom domains (<hash>.<datacenter ID>.<base domain>)")
	c.cmd.Flags().StringSliceVar(&c.Opts.CodesphereDNSServers, "dns-servers", []string{}, "DNS servers (comma-separated)")

	// SSH workspace proxy
	c.cmd.Flags().StringVar(&c.Opts.SSHWorkspaceProxyServiceType, "ssh-proxy-service-type", files.DefaultSSHWorkspaceProxyServiceType,
		fmt.Sprintf("Kubernetes service type of the SSH workspace proxy (%s)", strings.Join(files.SSHWorkspaceProxyServiceTypes, ", ")))
	c.cmd.Flags().IntVar(&c.Opts.SSHWorkspaceProxyServiceNodePort, "ssh-proxy-node-port", files.DefaultSSHWorkspaceProxyNodePort,
		"Node port of the SSH workspace proxy service (only for service type NodePort)")
	c.cmd.Flags().StringVar(&c.Opts.SSHWorkspaceProxyServiceLoadBalancerIP, "ssh-proxy-load-balancer-ip", "",
		"Fixed IP of the SSH workspace proxy load balancer (only for service type LoadBalancer)")
	c.cmd.Flags().StringToStringVar(&c.Opts.SSHWorkspaceProxyServiceAnnotations, "ssh-proxy-service-annotations", nil,
		"Annotations of the SSH workspace proxy service, e.g. to pin a cloud or MetalLB load balancer IP (key=value, comma-separated)")

	// OpenBao
	c.cmd.Flags().StringVar(&c.Opts.CodesphereOpenBaoURI, "openbao-uri", "", "URI for OpenBao (e.g., https://openbao.example.com)")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereOpenBaoEngine, "openbao-engine", "cs-secrets-engine", "Engine for OpenBao")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereOpenBaoUser, "openbao-user", "admin", "Username for OpenBao authentication")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereOpenBaoPassword, "openbao-password", "", "Password for OpenBao authentication")

	// OpenFGA database backups
	c.cmd.Flags().BoolVar(&c.Opts.OpenfgaBackupsEnabled, "openfga-backups-enabled", false, "Enable OpenFGA database backups")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsDestinationPath, "openfga-backups-destination", "", "Backup destination (S3 URL, e.g. s3://backup-openfga)")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsEndpointURL, "openfga-backups-endpoint", "", "S3-compatible endpoint URL (e.g. https://storage.googleapis.com)")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsSchedule, "openfga-backups-schedule", "", "Backup schedule (6-field cron, empty for chart default)")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsRetentionPolicy, "openfga-backups-retention", "", "Retention policy (e.g. 7d, empty for chart default)")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsAccessKeyID, "openfga-backups-access-key-id", "", "S3 access key ID for OpenFGA backups")
	c.cmd.Flags().StringVar(&c.Opts.OpenfgaBackupsSecretAccessKey, "openfga-backups-secret-access-key", "", "S3 secret access key for OpenFGA backups")

	util.MarkFlagRequired(c.cmd, "config")
	util.MarkFlagRequired(c.cmd, "vault")

	c.cmd.RunE = c.RunE
	util.AddCmd(init, c.cmd)
}

// InitInstallConfig generates the install config, asking for it interactively when requested.
// An interrupt (ctx cancelled) ends the interactive collection at the next question.
func (c *InitInstallConfigCmd) InitInstallConfig(ctx context.Context, icg installer.InstallConfigManager) error {
	if c.Opts.CodesphereHash != "" && c.Opts.CodesphereVersion == "" {
		return fmt.Errorf("--codesphere-hash requires --codesphere-version")
	}

	sshKeyType, err := secrets.ParseSSHKeyType(c.Opts.SSHKeyType)
	if err != nil {
		return fmt.Errorf("invalid --ssh-key-type: %w", err)
	}

	if c.Opts.ValidateOnly {
		return c.validateOnly(icg)
	}

	deployment := c.Opts.Deployment
	if deployment.Storage != (files.DeploymentStorageConfig{}) && deployment.Mode != files.DeploymentInCluster {
		return fmt.Errorf("deployment storage options require --deployment-mode in-cluster")
	}

	// Generate new configuration from either Opts or interactively
	err = icg.ApplyProfile(c.Opts.Profile)
	if err != nil {
		return fmt.Errorf("failed to apply profile: %w", err)
	}

	c.printWelcomeMessage()

	// If Ansible inventory file is provided, import host information from it
	if c.Opts.AnsibleInventoryFile != "" {
		err = icg.FetchFromAnsibleInventory(c.Opts.AnsibleInventoryFile)
		if err != nil {
			return fmt.Errorf("failed to import from Ansible inventory: %w", err)
		}
	}

	if c.Opts.CodesphereVersion != "" {
		icg.GetInstallConfig().SetCodespherePackage(c.Opts.CodesphereVersion, c.Opts.CodesphereHash)
	}

	if deployment != (files.DeploymentConfig{}) {
		icg.GetInstallConfig().Deployment = &deployment
	}

	if c.Opts.Interactive {
		err = icg.CollectInteractively(ctx)
		if err != nil {
			return fmt.Errorf("failed to collect configuration interactively: %w", err)
		}
	} else {
		config := icg.GetInstallConfig()
		if config.InCluster() {
			config.Postgres.Mode = files.PostgresModeInCluster
			config.Kubernetes.ManagedByCodesphere = false
			config.Kubernetes.APIServerHost = ""
			config.Kubernetes.ControlPlanes, config.Kubernetes.Workers = nil, nil
		}

		c.updateConfigFromOpts(config, icg.GetVault())

		if config.Codesphere.WorkspaceHostingBaseDomain == "" {
			config.Codesphere.WorkspaceHostingBaseDomain = "ws.local"
		}
	}

	config := icg.GetInstallConfig()
	c.configureWireGuard(&config.Kubernetes)

	err = config.Deployment.Validate()
	if err != nil {
		return fmt.Errorf("invalid deployment configuration: %w", err)
	}

	if config.InCluster() {
		config.Ceph = files.CephConfig{}

		config.Postgres.Primary, config.Postgres.Replica = nil, nil

		if config.Postgres.Mode == files.PostgresModeInCluster {
			config.Postgres.ServerAddress, config.Postgres.AltName = "", ""
		}

		config.Kubernetes.NeedsKubeConfig = true

		err = config.Postgres.ValidateForInClusterDeployment()
		if err != nil {
			return fmt.Errorf("invalid PostgreSQL configuration: %w", err)
		}
	}

	if err := installer.DefaultChartsRegistry(config); err != nil {
		return fmt.Errorf("resolving pc-apps chart registry: %w", err)
	}

	validationWarnings := icg.ValidateInstallConfig()
	if len(validationWarnings) > 0 {
		if !c.Opts.Interactive {
			return fmt.Errorf("configuration validation failed: %s", strings.Join(validationWarnings, ", "))
		}

		c.printWarningsMessage(validationWarnings)
	}

	warnIfPublicIPUnreachable(config)

	if err := icg.GenerateSecrets(sshKeyType); err != nil {
		return fmt.Errorf("failed to generate secrets: %w", err)
	}

	if err := icg.WriteInstallConfig(c.Opts.ConfigFile, c.Opts.WithComments); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	// A sops vault is encrypted with the configured age key (--age-key or
	// SOPS_AGE_KEY[_FILE]) or with the key generated in generateMissingAgeKey. A plain
	// vault is written unencrypted.
	if err := icg.WriteVault(c.Opts.VaultFile, c.Opts.WithComments); err != nil {
		return fmt.Errorf("failed to write vault file: %w", err)
	}

	c.printSuccessMessage(len(validationWarnings))

	return nil
}

func (c *InitInstallConfigCmd) configureWireGuard(k *files.KubernetesConfig) {
	if !k.ManagedByCodesphere {
		return
	}

	if c.cmd != nil && c.cmd.Flags().Changed("k8s-wireguard") {
		k.WireGuard = ptr.To(c.Opts.KubernetesWireGuard)
		return
	}

	if k.WireGuard == nil {
		k.WireGuard = ptr.To(files.DefaultKubernetesWireGuard)
	}
}

func (c *InitInstallConfigCmd) printWelcomeMessage() {
	log.Println("Welcome to OMS!")
	log.Println("This wizard will help you create config.yaml and prod.vault.yaml for Codesphere installation.")
	log.Println()
}

func (c *InitInstallConfigCmd) printWarningsMessage(warnings []string) {
	log.Println("\n" + strings.Repeat("!", 70))
	log.Printf("Configuration has %d warning(s):\n", len(warnings))

	for _, w := range warnings {
		log.Printf("  WARNING: %s\n", w)
	}

	log.Println(strings.Repeat("!", 70))
	log.Println("The configuration files will be generated.")
	log.Println("Please review and fix the issues in the generated files before use!")
}

// warnIfPublicIPUnreachable flags a public IP that `install codesphere` will reject, such as the
// 127.0.0.1 placeholder the profiles default to. It only warns because local component installs
// legitimately keep the placeholder.
func warnIfPublicIPUnreachable(config *files.RootConfig) {
	err := config.Codesphere.ValidateReachablePublicIP()
	if !errors.Is(err, files.ErrPublicIPUnreachable) {
		return
	}

	log.Printf("WARNING: %v. 'oms install codesphere' rejects it unless --local-components is set; update it with 'oms update install-config --public-ip'.\n", err)
}

func (c *InitInstallConfigCmd) printSuccessMessage(warningCount int) {
	log.Println("\n" + strings.Repeat("=", 70))

	if warningCount > 0 {
		log.Printf("Configuration files generated with %d warning(s)! Review before use!\n", warningCount)
	} else {
		log.Println("Configuration files successfully generated!")
	}

	log.Println(strings.Repeat("=", 70))

	log.Println("\nIMPORTANT: Keys and certificates have been generated and embedded in the vault file.")

	if c.Opts.VaultType == string(vault.TypePlain) {
		log.Println("   The vault file is NOT encrypted. Do not use a plain vault in production.")
	} else {
		log.Println("   The vault file has been encrypted with SOPS automatically.")
	}

	log.Println("   Keep the vault file and its decryption key secure.")
	log.Println()

	if c.generatedAgeKey != "" {
		c.printGeneratedAgeKey()
	}
}

// printGeneratedAgeKey shows the generated age key exactly once. OMS does not store it.
func (c *InitInstallConfigCmd) printGeneratedAgeKey() {
	log.Println(strings.Repeat("!", 70))
	log.Println("A new age key was generated to encrypt the vault. It is shown only ONCE and is NOT stored anywhere.")
	log.Println("Store it in a secure place (e.g. a password manager). Without it the vault cannot be decrypted.")
	log.Println("Save the following lines to a file (e.g. age_key.txt, mode 0600) and pass it with")
	log.Println("--age-key or SOPS_AGE_KEY_FILE for later commands:")
	log.Println()
	log.Printf("# public key: %s\n", c.generatedAgeRecipient)
	log.Println(c.generatedAgeKey)
	log.Println()
	log.Println(strings.Repeat("!", 70))
}

func (c *InitInstallConfigCmd) validateOnly(icg installer.InstallConfigManager) error {
	log.Printf("Validating configuration files...\n")

	log.Printf("Reading install config file: %s\n", c.Opts.ConfigFile)

	err := icg.LoadInstallConfigFromFile(c.Opts.ConfigFile)
	if err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}

	errors := icg.ValidateInstallConfig()
	if len(errors) > 0 {
		return fmt.Errorf("install config validation failed: %s", strings.Join(errors, ", "))
	}

	warnIfPublicIPUnreachable(icg.GetInstallConfig())

	if c.Opts.VaultFile != "" {
		log.Printf("Reading vault file: %s\n", c.Opts.VaultFile)

		err := icg.LoadVaultFromFile(c.Opts.VaultFile)
		if err != nil {
			return fmt.Errorf("failed to load vault file: %w", err)
		}

		vaultErrors := icg.ValidateVault()
		if len(vaultErrors) > 0 {
			return fmt.Errorf("vault validation errors: %s", strings.Join(vaultErrors, ", "))
		}
	}

	log.Println("Configuration is valid!")

	return nil
}

func (c *InitInstallConfigCmd) updateConfigFromOpts(config *files.RootConfig, vault *files.InstallVault) *files.RootConfig {
	// Datacenter settings
	if c.Opts.DatacenterID != 0 {
		config.Datacenter.ID = c.Opts.DatacenterID
	}

	if c.Opts.DatacenterCity != "" {
		config.Datacenter.City = c.Opts.DatacenterCity
	}

	if c.Opts.DatacenterCountryCode != "" {
		config.Datacenter.CountryCode = c.Opts.DatacenterCountryCode
	}

	if c.Opts.DatacenterName != "" {
		config.Datacenter.Name = c.Opts.DatacenterName
	}

	// Registry settings
	if c.Opts.RegistryServer != "" {
		config.Registry.LoadContainerImages = c.Opts.RegistryLoadContainerImages
		config.Registry.ReplaceImagesInBom = c.Opts.RegistryReplaceImagesInBom
		config.Registry.Server = c.Opts.RegistryServer
	}

	// Postgres settings
	if c.Opts.PostgresMode != "" {
		config.Postgres.Mode = c.Opts.PostgresMode
		if config.Postgres.Mode == files.PostgresModeInCluster {
			config.Postgres.Primary, config.Postgres.Replica = nil, nil
		}
	}

	postgresPrimaryHostname, postgresServerAddress := determinePostgresServerConfig(
		config.Postgres.Mode,
		c.Opts.PostgresServerAddress,
		c.Opts.PostgresPrimaryHostname,
		config.Postgres.ServerAddress,
	)
	if c.Opts.PostgresServerAddress != "" {
		config.Postgres.ServerAddress = postgresServerAddress
	}

	if postgresPrimaryHostname != "" || c.Opts.PostgresPrimaryIP != "" {
		if config.Postgres.Primary == nil {
			config.Postgres.Primary = &files.PostgresPrimaryConfig{}
		}

		if postgresPrimaryHostname != "" {
			config.Postgres.Primary.Hostname = postgresPrimaryHostname
		}

		if c.Opts.PostgresPrimaryIP != "" {
			config.Postgres.Primary.IP = c.Opts.PostgresPrimaryIP
		}
	}

	if c.Opts.PostgresReplicaIP != "" && c.Opts.PostgresReplicaName != "" {
		if config.Postgres.Replica == nil {
			config.Postgres.Replica = &files.PostgresReplicaConfig{
				Name: c.Opts.PostgresReplicaName,
				IP:   c.Opts.PostgresReplicaIP,
			}
		} else {
			config.Postgres.Replica.Name = c.Opts.PostgresReplicaName
			config.Postgres.Replica.IP = c.Opts.PostgresReplicaIP
		}
	}

	// Ceph settings
	if c.Opts.CephCsiKubeletDir != "" {
		config.Ceph.CsiKubeletDir = c.Opts.CephCsiKubeletDir
	}

	if c.Opts.CephNodesSubnet != "" {
		config.Ceph.NodesSubnet = c.Opts.CephNodesSubnet
	}

	if c.Opts.CephSSHUser != "" {
		config.Ceph.SSHUser = c.Opts.CephSSHUser
	}

	if len(c.Opts.CephHosts) > 0 {
		cephHosts := []files.CephHost{}
		for _, hostCfg := range c.Opts.CephHosts {
			cephHosts = append(cephHosts, files.CephHost(hostCfg))
		}

		config.Ceph.Hosts = cephHosts
	}

	// Kubernetes settings
	if c.cmd != nil && c.cmd.Flags().Changed("k8s-managed") {
		config.Kubernetes.ManagedByCodesphere = c.Opts.KubernetesManagedByCodesphere
	}

	if c.Opts.KubernetesAPIServerHost != "" {
		config.Kubernetes.APIServerHost = c.Opts.KubernetesAPIServerHost
	}

	if c.Opts.KubernetesPodCIDR != "" {
		config.Kubernetes.PodCIDR = c.Opts.KubernetesPodCIDR
	}

	if c.Opts.KubernetesServiceCIDR != "" {
		config.Kubernetes.ServiceCIDR = c.Opts.KubernetesServiceCIDR
	}

	if len(c.Opts.KubernetesControlPlanes) > 0 {
		kubernetesControlPlanes := []files.K8sNode{}
		for _, ip := range c.Opts.KubernetesControlPlanes {
			kubernetesControlPlanes = append(kubernetesControlPlanes, files.K8sNode{
				IPAddress: ip,
			})
		}

		config.Kubernetes.ControlPlanes = kubernetesControlPlanes
	}

	if len(c.Opts.KubernetesWorkers) > 0 {
		kubernetesWorkers := []files.K8sNode{}
		for _, ip := range c.Opts.KubernetesWorkers {
			kubernetesWorkers = append(kubernetesWorkers, files.K8sNode{
				IPAddress: ip,
			})
		}

		config.Kubernetes.Workers = kubernetesWorkers
	}

	// Cluster Gateway settings
	if c.Opts.ClusterGatewayServiceType != "" {
		config.Cluster.Gateway.ServiceType = c.Opts.ClusterGatewayServiceType
	}

	if len(c.Opts.ClusterGatewayIPAddresses) > 0 {
		config.Cluster.Gateway.IPAddresses = c.Opts.ClusterGatewayIPAddresses
	}

	if c.Opts.ClusterPublicGatewayServiceType != "" {
		config.Cluster.PublicGateway.ServiceType = c.Opts.ClusterPublicGatewayServiceType
	}

	if len(c.Opts.ClusterPublicGatewayIPAddresses) > 0 {
		config.Cluster.PublicGateway.IPAddresses = c.Opts.ClusterPublicGatewayIPAddresses
	}

	// MetalLB settings
	if c.Opts.MetalLBEnabled {
		if config.Cluster.MetalLB == nil {
			config.Cluster.MetalLB = &files.MetalLBConfig{
				Enabled: c.Opts.MetalLBEnabled,
				Pools:   []files.MetalLBPoolDef{},
			}
		} else {
			config.Cluster.MetalLB.Enabled = c.Opts.MetalLBEnabled
			config.Cluster.MetalLB.Pools = []files.MetalLBPoolDef{}
		}

		for _, pool := range c.Opts.MetalLBPools {
			config.Cluster.MetalLB.Pools = append(config.Cluster.MetalLB.Pools, files.MetalLBPoolDef(pool))
		}
	}

	// ACME configuration
	if c.Opts.ACMEEnabled {
		certIssuer := config.Codesphere.EnsureCertIssuer()
		if certIssuer.Acme == nil {
			certIssuer.Acme = &files.ACMEConfig{}
		}

		certIssuer.Type = files.CertIssuerTypeACME

		if c.Opts.ACMEIssuerName != "" {
			certIssuer.Acme.Name = c.Opts.ACMEIssuerName
		}

		if c.Opts.ACMEEmail != "" {
			certIssuer.Acme.Email = c.Opts.ACMEEmail
		}

		if c.Opts.ACMEServer != "" {
			certIssuer.Acme.Server = c.Opts.ACMEServer
		}

		if c.Opts.ACMEEABKeyID != "" {
			certIssuer.Acme.EABKeyID = c.Opts.ACMEEABKeyID
		}

		if c.Opts.ACMEEABMacKey != "" {
			vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeEabMacKey, Fields: &files.SecretFields{Password: c.Opts.ACMEEABMacKey}})
		}

		if c.Opts.ACMECustomDomainsEABKeyID != "" {
			certIssuer.Acme.CustomDomainsEABKeyID = c.Opts.ACMECustomDomainsEABKeyID
		}

		if c.Opts.ACMECustomDomainsEABMacKey != "" {
			vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeCustomDomainsEabMacKey, Fields: &files.SecretFields{Password: c.Opts.ACMECustomDomainsEABMacKey}})
		}

		// Configure DNS-01 solver
		if c.Opts.ACMEDNS01Provider != "" {
			certIssuer.Acme.Solver.DNS01 = &files.ACMEDNS01Solver{
				Provider: c.Opts.ACMEDNS01Provider,
			}
		}
	}

	// Codesphere settings
	if c.Opts.CodesphereDomain != "" {
		config.Codesphere.Domain = c.Opts.CodesphereDomain
	}

	if c.Opts.CodespherePublicIP != "" {
		config.Codesphere.PublicIP = c.Opts.CodespherePublicIP
	}

	if c.Opts.CodesphereWorkspaceHostingBaseDomain != "" {
		config.Codesphere.WorkspaceHostingBaseDomain = c.Opts.CodesphereWorkspaceHostingBaseDomain
	}

	if c.Opts.CodesphereCustomDomainsCNameBaseDomain != "" {
		config.Codesphere.CustomDomains = files.CustomDomainsConfig{CNameBaseDomain: c.Opts.CodesphereCustomDomainsCNameBaseDomain}
	}

	if len(c.Opts.CodesphereDNSServers) > 0 {
		config.Codesphere.DNSServers = c.Opts.CodesphereDNSServers
	}

	sshProxyService := config.Codesphere.EnsureSSHWorkspaceProxyService()
	sshProxyService.Type = c.Opts.SSHWorkspaceProxyServiceType
	sshProxyService.LoadBalancerIP = c.Opts.SSHWorkspaceProxyServiceLoadBalancerIP

	if sshProxyService.IsNodePort() {
		sshProxyService.NodePort = c.Opts.SSHWorkspaceProxyServiceNodePort
	}

	if len(c.Opts.SSHWorkspaceProxyServiceAnnotations) > 0 {
		sshProxyService.Annotations = c.Opts.SSHWorkspaceProxyServiceAnnotations
	}

	if c.Opts.CodesphereWorkspaceImageBomRef != "" {
		if config.Codesphere.WorkspaceImages == nil {
			config.Codesphere.WorkspaceImages = &files.WorkspaceImagesConfig{}
		}

		config.Codesphere.WorkspaceImages.Agent = &files.ImageRef{
			BomRef: c.Opts.CodesphereWorkspaceImageBomRef,
		}
	}

	if c.Opts.CodesphereOpenBaoURI != "" {
		if config.Codesphere.OpenBao == nil {
			config.Codesphere.OpenBao = &files.OpenBaoConfig{}
		}

		config.Codesphere.OpenBao.URI = c.Opts.CodesphereOpenBaoURI
		config.Codesphere.OpenBao.Engine = c.Opts.CodesphereOpenBaoEngine

		config.Codesphere.OpenBao.User = c.Opts.CodesphereOpenBaoUser
		if c.Opts.CodesphereOpenBaoPassword != "" {
			vault.SetSecret(files.SecretEntry{Name: files.SecretOpenBaoPassword, Fields: &files.SecretFields{Password: c.Opts.CodesphereOpenBaoPassword}})
		}
	}

	// OpenFGA database backups
	if c.Opts.OpenfgaBackupsEnabled {
		if config.Codesphere.OpenfgaBackups == nil {
			config.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{}
		}

		config.Codesphere.OpenfgaBackups.Enabled = true
		if c.Opts.OpenfgaBackupsDestinationPath != "" {
			config.Codesphere.OpenfgaBackups.DestinationPath = c.Opts.OpenfgaBackupsDestinationPath
		}

		if c.Opts.OpenfgaBackupsEndpointURL != "" {
			config.Codesphere.OpenfgaBackups.EndpointURL = c.Opts.OpenfgaBackupsEndpointURL
		}

		if c.Opts.OpenfgaBackupsSchedule != "" {
			config.Codesphere.OpenfgaBackups.Schedule = c.Opts.OpenfgaBackupsSchedule
		}

		if c.Opts.OpenfgaBackupsRetentionPolicy != "" {
			config.Codesphere.OpenfgaBackups.RetentionPolicy = c.Opts.OpenfgaBackupsRetentionPolicy
		}

		if c.Opts.OpenfgaBackupsAccessKeyID != "" {
			vault.SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupAccessKeyID, Fields: &files.SecretFields{Password: c.Opts.OpenfgaBackupsAccessKeyID}})
		}

		if c.Opts.OpenfgaBackupsSecretAccessKey != "" {
			vault.SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupSecretAccessKey, Fields: &files.SecretFields{Password: c.Opts.OpenfgaBackupsSecretAccessKey}})
		}
	}

	// Plans
	if c.Opts.CodesphereHostingPlanCPUTenth != 0 || c.Opts.CodesphereHostingPlanMemoryMb != 0 ||
		c.Opts.CodesphereHostingPlanStorageMb != 0 || c.Opts.CodesphereHostingPlanTempStorageMb != 0 {
		config.Codesphere.Plans = files.PlansConfig{
			HostingPlans: map[int]files.HostingPlan{
				1: {
					CPUTenth:      c.Opts.CodesphereHostingPlanCPUTenth,
					MemoryMb:      c.Opts.CodesphereHostingPlanMemoryMb,
					StorageMb:     c.Opts.CodesphereHostingPlanStorageMb,
					TempStorageMb: c.Opts.CodesphereHostingPlanTempStorageMb,
				},
			},
			WorkspacePlans: map[int]files.WorkspacePlan{
				1: {
					Name:          c.Opts.CodesphereWorkspacePlanName,
					HostingPlanID: 1,
					MaxReplicas:   c.Opts.CodesphereWorkspacePlanMaxReplicas,
					OnDemand:      true,
				},
			},
		}
	}

	// Secrets base dir
	if c.Opts.SecretsBaseDir != "" && c.Opts.SecretsBaseDir != "/root/secrets" {
		config.Secrets.BaseDir = c.Opts.SecretsBaseDir
	}

	return config
}

func determinePostgresServerConfig(postgresMode, postgresServer, primaryHostname, serverAddress string) (string, string) {
	if postgresServer == "" {
		return primaryHostname, serverAddress
	}

	if postgresMode == "install" {
		return postgresServer, ""
	}

	return primaryHostname, postgresServer
}
