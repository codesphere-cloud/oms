// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"log"
	"sort"
	"strings"

	csio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/prompt"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	"github.com/spf13/cobra"
)

// UpdateInstallConfigCmd implements the update install-config command.
type UpdateInstallConfigCmd struct {
	cmd        *cobra.Command
	Opts       *UpdateInstallConfigOpts
	FileWriter intutil.FileIO

	// Prompter asks the operator whether to go ahead with a change to the vault.
	// --yes short-circuits it.
	Prompter prompt.Prompter
}

// UpdateInstallConfigOpts holds the flags of the update install-config command.
type UpdateInstallConfigOpts struct {
	*util.GlobalOptions

	ConfigFile string
	VaultFile  string
	VaultType  string
	AgeKey     string

	WithComments bool
	Yes          bool
	SSHKeyType   string

	// Fields that can be updated
	PostgresPrimaryIP       string
	PostgresPrimaryHostname string
	PostgresReplicaIP       string
	PostgresReplicaName     string
	PostgresServerAddress   string
	PostgresServer          string

	CephNodesSubnet string
	CephSSHUser     string

	KubernetesAPIServerHost string
	KubernetesPodCIDR       string
	KubernetesServiceCIDR   string

	ClusterGatewayServiceType       string
	ClusterGatewayIPAddresses       []string
	ClusterPublicGatewayServiceType string
	ClusterPublicGatewayIPAddresses []string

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
}

// RunE updates the install config with the real config manager and a stdin prompter.
func (c *UpdateInstallConfigCmd) RunE(cmd *cobra.Command, _ []string) error {
	icg, err := installer.NewInstallConfigManager(c.Opts.VaultType, c.Opts.AgeKey)
	if err != nil {
		return fmt.Errorf("failed to initialize config manager: %w", err)
	}

	// One prompter for the whole command: it buffers stdin, so a fresh one per
	// question could drop what the operator already typed.
	c.Prompter = prompt.NewPrompter(cmd.Context(), true)

	return c.UpdateInstallConfig(icg)
}

// AddUpdateInstallConfigCmd registers the install-config command on the update command.
func AddUpdateInstallConfigCmd(update *cobra.Command, opts *util.GlobalOptions) {
	c := UpdateInstallConfigCmd{
		cmd: &cobra.Command{
			Use:   "install-config",
			Short: "Update an existing Codesphere installer configuration",
			Long: csio.Long(`Update fields in an existing install-config after generating one initially.
			
			This command allows you to modify specific configuration fields in an existing
			config.yaml and prod.vault.yaml without regenerating everything. OMS will
			automatically detect which dependent secrets and certificates need to be
			regenerated based on the changes made.
			
			For example, updating the PostgreSQL primary IP will trigger regeneration
			of the PostgreSQL server certificates that include that IP address.`),
			Example: util.FormatExamples("update install-config", []csio.Example{
				{Cmd: "--postgres-primary-ip 10.10.0.4 --config config.yaml --vault prod.vault.yaml", Desc: "Update PostgreSQL primary IP and regenerate certificates"},
				{Cmd: "--postgres-server postgres-1 --config config.yaml --vault prod.vault.yaml", Desc: "Set the primary PostgreSQL hostname when mode is install"},
				{Cmd: "--postgres-server db.example.com:5432 --config config.yaml --vault prod.vault.yaml", Desc: "Set the PostgreSQL connection address when mode is external"},
				{Cmd: "--domain new.example.com --config config.yaml --vault prod.vault.yaml", Desc: "Update Codesphere domain"},
				{Cmd: "--k8s-api-server 10.0.0.10 --config config.yaml --vault prod.vault.yaml", Desc: "Update Kubernetes API server host"},
			}),
		},
		Opts:       &UpdateInstallConfigOpts{GlobalOptions: opts},
		FileWriter: intutil.NewFilesystemWriter(),
	}

	c.cmd.Flags().StringVarP(&c.Opts.ConfigFile, "config", "c", "config.yaml", "Path to existing config.yaml file")
	c.cmd.Flags().StringVar(&c.Opts.VaultFile, "vault", "prod.vault.yaml", "Path to existing prod.vault.yaml file")
	c.cmd.Flags().StringVar(&c.Opts.VaultType, "vault-type", "sops", "Vault storage type (sops or plain)")
	c.cmd.Flags().StringVar(&c.Opts.AgeKey, "age-key", "", "Path to the age private key (required for sops unless SOPS_AGE_KEY or SOPS_AGE_KEY_FILE is set)")

	c.cmd.Flags().BoolVar(&c.Opts.WithComments, "with-comments", false, "Add helpful comments to the generated YAML files")
	c.cmd.Flags().BoolVarP(&c.Opts.Yes, "yes", "y", false, "Auto-approve every change to the vault (regenerated certificates and missing secrets)")
	c.cmd.Flags().StringVar(&c.Opts.SSHKeyType, "ssh-key-type", string(secrets.DefaultSSHKeyType),
		fmt.Sprintf("Type of SSH keys generated for secrets missing from the vault (%s for ECDSA P-384, %s for RSA-4096); existing keys are kept",
			secrets.SSHKeyTypeECDSA, secrets.SSHKeyTypeRSA))

	// PostgreSQL update flags
	c.cmd.Flags().StringVar(&c.Opts.PostgresPrimaryIP, "postgres-primary-ip", "", "Primary PostgreSQL server IP")
	c.cmd.Flags().StringVar(&c.Opts.PostgresPrimaryHostname, "postgres-primary-hostname", "", "Primary PostgreSQL server hostname (deprecated: use --postgres-server)")
	c.cmd.Flags().StringVar(&c.Opts.PostgresReplicaIP, "postgres-replica-ip", "", "Replica PostgreSQL server IP")
	c.cmd.Flags().StringVar(&c.Opts.PostgresReplicaName, "postgres-replica-name", "", "Replica PostgreSQL server name")
	c.cmd.Flags().StringVar(&c.Opts.PostgresServerAddress, "postgres-server-address", "", "External PostgreSQL connection address (deprecated: use --postgres-server)")
	c.cmd.Flags().StringVar(&c.Opts.PostgresServer, "postgres-server", "", "PostgreSQL server: primary hostname in install mode, connection address in external mode")
	_ = c.cmd.Flags().MarkDeprecated("postgres-primary-hostname", "use --postgres-server instead")
	_ = c.cmd.Flags().MarkDeprecated("postgres-server-address", "use --postgres-server instead")

	// Ceph update flags
	c.cmd.Flags().StringVar(&c.Opts.CephNodesSubnet, "ceph-nodes-subnet", "", "Ceph nodes subnet")
	c.cmd.Flags().StringVar(&c.Opts.CephSSHUser, "ceph-ssh-user", "", "Account cephadm uses to log in to the Ceph hosts instead of root")

	// Kubernetes update flags
	c.cmd.Flags().StringVar(&c.Opts.KubernetesAPIServerHost, "k8s-api-server", "", "Kubernetes API server host")
	c.cmd.Flags().StringVar(&c.Opts.KubernetesPodCIDR, "k8s-pod-cidr", "", "Kubernetes Pod CIDR")
	c.cmd.Flags().StringVar(&c.Opts.KubernetesServiceCIDR, "k8s-service-cidr", "", "Kubernetes Service CIDR")

	// Cluster Gateway update flags
	c.cmd.Flags().StringVar(&c.Opts.ClusterGatewayServiceType, "cluster-gateway-service-type", "", "Cluster gateway service type")
	c.cmd.Flags().StringSliceVar(&c.Opts.ClusterGatewayIPAddresses, "cluster-gateway-ips", []string{}, "Cluster gateway IP addresses (comma-separated)")
	c.cmd.Flags().StringVar(&c.Opts.ClusterPublicGatewayServiceType, "cluster-public-gateway-service-type", "", "Cluster public gateway service type")
	c.cmd.Flags().StringSliceVar(&c.Opts.ClusterPublicGatewayIPAddresses, "cluster-public-gateway-ips", []string{}, "Cluster public gateway IP addresses (comma-separated)")

	// ACME update flags
	c.cmd.Flags().BoolVar(&c.Opts.ACMEEnabled, "acme-enabled", false, "Enable ACME certificate issuer")
	c.cmd.Flags().StringVar(&c.Opts.ACMEIssuerName, "acme-issuer-name", "", "Name for the ACME ClusterIssuer")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEmail, "acme-email", "", "Email address for ACME account registration")
	c.cmd.Flags().StringVar(&c.Opts.ACMEServer, "acme-server", "", "ACME server URL")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEABKeyID, "acme-eab-key-id", "", "External Account Binding key ID (required by some ACME providers)")
	c.cmd.Flags().StringVar(&c.Opts.ACMEEABMacKey, "acme-eab-mac-key", "", "External Account Binding MAC key (required by some ACME providers)")
	c.cmd.Flags().StringVar(&c.Opts.ACMECustomDomainsEABKeyID, "acme-custom-domains-eab-key-id", "", "External Account Binding key ID for custom-domain certificates (must differ from --acme-eab-key-id)")
	c.cmd.Flags().StringVar(&c.Opts.ACMECustomDomainsEABMacKey, "acme-custom-domains-eab-mac-key", "", "External Account Binding MAC key for custom-domain certificates")
	c.cmd.Flags().StringVar(&c.Opts.ACMEDNS01Provider, "acme-dns01-provider", "", "DNS provider for DNS-01 solver")

	// Codesphere update flags
	c.cmd.Flags().StringVar(&c.Opts.CodesphereDomain, "domain", "", "Main Codesphere domain")
	c.cmd.Flags().StringVar(&c.Opts.CodespherePublicIP, "public-ip", "", "Public IP that custom domains' A records point to (public gateway IP)")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereWorkspaceHostingBaseDomain, "workspace-hosting-base-domain", "", "Workspace hosting base domain")
	c.cmd.Flags().StringVar(&c.Opts.CodesphereCustomDomainsCNameBaseDomain, "custom-domains-cname-base-domain", "", "Custom domains CNAME base domain")
	c.cmd.Flags().StringSliceVar(&c.Opts.CodesphereDNSServers, "dns-servers", []string{}, "DNS servers (comma-separated)")

	util.MarkFlagRequired(c.cmd, "config")
	util.MarkFlagRequired(c.cmd, "vault")

	c.cmd.RunE = c.RunE
	util.AddCmd(update, c.cmd)
}

// UpdateInstallConfig loads the existing config and vault, applies the requested changes and regenerates dependent secrets.
func (c *UpdateInstallConfigCmd) UpdateInstallConfig(icg installer.InstallConfigManager) error {
	sshKeyType, err := secrets.ParseSSHKeyType(c.Opts.SSHKeyType)
	if err != nil {
		return fmt.Errorf("invalid --ssh-key-type: %w", err)
	}

	log.Printf("Loading existing configuration from: %s\n", c.Opts.ConfigFile)

	err = icg.LoadInstallConfigFromFile(c.Opts.ConfigFile)
	if err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}

	log.Printf("Loading existing vault from: %s\n", c.Opts.VaultFile)

	err = icg.LoadVaultFromFile(c.Opts.VaultFile)
	if err != nil {
		return fmt.Errorf("failed to load vault file: %w", err)
	}

	tracker := NewSecretDependencyTracker()

	config := icg.GetInstallConfig()
	vault := icg.GetVault()
	c.applyUpdates(config, vault, tracker)

	errors := icg.ValidateInstallConfig()
	if len(errors) > 0 {
		return fmt.Errorf("configuration validation failed: %s", strings.Join(errors, ", "))
	}

	warnIfPublicIPUnreachable(config)

	if tracker.HasChanges() {
		if !c.approve("Regenerate them?", "The changes above require these secrets to be regenerated:", tracker.Regenerates()) {
			// The regenerated certificates cover values that were just written to the config,
			// so keeping the old ones would leave the two inconsistent. Nothing has been
			// written yet, so stopping here leaves the installation as it was.
			return fmt.Errorf("aborted: the requested changes cannot be applied without regenerating the secrets above (pass --yes to approve up front)")
		}

		log.Println("\nRegenerating affected secrets and certificates...")

		if err := c.regenerateSecrets(config, vault, tracker); err != nil {
			return fmt.Errorf("failed to regenerate secrets: %w", err)
		}
	} else {
		log.Println("\nNo changes detected that require secret regeneration.")
	}

	added, err := c.confirmAndAddMissingSecrets(config, vault, sshKeyType)
	if err != nil {
		return err
	}

	if secrets.OpenFgaPresharedKeyMustBeCopied(vault, config) {
		log.Printf("\nWarning: %s\n", secrets.CopyOpenFgaPresharedKeyHint)
	}

	if err := icg.WriteInstallConfig(c.Opts.ConfigFile, c.Opts.WithComments); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	if err := icg.WriteVault(c.Opts.VaultFile, c.Opts.WithComments); err != nil {
		return fmt.Errorf("failed to write vault file: %w", err)
	}

	c.printSuccessMessage(tracker, added)

	return nil
}

func (c *UpdateInstallConfigCmd) applyUpdates(config *files.RootConfig, vault *files.InstallVault, tracker *SecretDependencyTracker) {
	c.applyPostgresUpdates(config, tracker)
	c.applyCephUpdates(config)
	c.applyKubernetesUpdates(config)
	c.applyClusterGatewayUpdates(config)
	c.applyACMEUpdates(config, vault, tracker)
	c.applyCodesphereUpdates(config)
}

func (c *UpdateInstallConfigCmd) applyPostgresUpdates(config *files.RootConfig, tracker *SecretDependencyTracker) {
	primaryHostname, serverAddress := determinePostgresServerConfig(
		config.Postgres.Mode,
		c.Opts.PostgresServer,
		c.Opts.PostgresPrimaryHostname,
		c.Opts.PostgresServerAddress,
	)

	if c.Opts.PostgresPrimaryIP != "" || primaryHostname != "" {
		if config.Postgres.Primary != nil {
			if c.Opts.PostgresPrimaryIP != "" && config.Postgres.Primary.IP != c.Opts.PostgresPrimaryIP {
				log.Printf("Updating PostgreSQL primary IP: %s -> %s\n", config.Postgres.Primary.IP, c.Opts.PostgresPrimaryIP)
				config.Postgres.Primary.IP = c.Opts.PostgresPrimaryIP

				tracker.MarkPostgresPrimaryCertNeedsRegen()
			}

			if primaryHostname != "" && config.Postgres.Primary.Hostname != primaryHostname {
				log.Printf("Updating PostgreSQL primary hostname: %s -> %s\n", config.Postgres.Primary.Hostname, primaryHostname)
				config.Postgres.Primary.Hostname = primaryHostname

				tracker.MarkPostgresPrimaryCertNeedsRegen()
			}
		}
	}

	if c.Opts.PostgresReplicaIP != "" || c.Opts.PostgresReplicaName != "" {
		if config.Postgres.Replica != nil {
			if c.Opts.PostgresReplicaIP != "" && config.Postgres.Replica.IP != c.Opts.PostgresReplicaIP {
				log.Printf("Updating PostgreSQL replica IP: %s -> %s\n", config.Postgres.Replica.IP, c.Opts.PostgresReplicaIP)
				config.Postgres.Replica.IP = c.Opts.PostgresReplicaIP

				tracker.MarkPostgresReplicaCertNeedsRegen()
			}

			if c.Opts.PostgresReplicaName != "" && config.Postgres.Replica.Name != c.Opts.PostgresReplicaName {
				log.Printf("Updating PostgreSQL replica name: %s -> %s\n", config.Postgres.Replica.Name, c.Opts.PostgresReplicaName)
				config.Postgres.Replica.Name = c.Opts.PostgresReplicaName

				tracker.MarkPostgresReplicaCertNeedsRegen()
			}
		}
	}

	if serverAddress != "" && config.Postgres.ServerAddress != serverAddress {
		log.Printf("Updating PostgreSQL server address: %s -> %s\n", config.Postgres.ServerAddress, serverAddress)
		config.Postgres.ServerAddress = serverAddress
	}
}

func (c *UpdateInstallConfigCmd) applyCephUpdates(config *files.RootConfig) {
	if c.Opts.CephNodesSubnet != "" && config.Ceph.NodesSubnet != c.Opts.CephNodesSubnet {
		log.Printf("Updating Ceph nodes subnet: %s -> %s\n", config.Ceph.NodesSubnet, c.Opts.CephNodesSubnet)
		config.Ceph.NodesSubnet = c.Opts.CephNodesSubnet
	}

	if c.Opts.CephSSHUser != "" && config.Ceph.SSHUser != c.Opts.CephSSHUser {
		log.Printf("Updating Ceph SSH user: %q -> %q\n", config.Ceph.SSHUser, c.Opts.CephSSHUser)
		config.Ceph.SSHUser = c.Opts.CephSSHUser
	}
}

func (c *UpdateInstallConfigCmd) applyKubernetesUpdates(config *files.RootConfig) {
	if c.Opts.KubernetesAPIServerHost != "" && config.Kubernetes.APIServerHost != c.Opts.KubernetesAPIServerHost {
		log.Printf("Updating Kubernetes API server host: %s -> %s\n", config.Kubernetes.APIServerHost, c.Opts.KubernetesAPIServerHost)
		config.Kubernetes.APIServerHost = c.Opts.KubernetesAPIServerHost
	}

	if c.Opts.KubernetesPodCIDR != "" && config.Kubernetes.PodCIDR != c.Opts.KubernetesPodCIDR {
		log.Printf("Updating Kubernetes Pod CIDR: %s -> %s\n", config.Kubernetes.PodCIDR, c.Opts.KubernetesPodCIDR)
		config.Kubernetes.PodCIDR = c.Opts.KubernetesPodCIDR
	}

	if c.Opts.KubernetesServiceCIDR != "" && config.Kubernetes.ServiceCIDR != c.Opts.KubernetesServiceCIDR {
		log.Printf("Updating Kubernetes Service CIDR: %s -> %s\n", config.Kubernetes.ServiceCIDR, c.Opts.KubernetesServiceCIDR)
		config.Kubernetes.ServiceCIDR = c.Opts.KubernetesServiceCIDR
	}
}

func (c *UpdateInstallConfigCmd) applyClusterGatewayUpdates(config *files.RootConfig) {
	if c.Opts.ClusterGatewayServiceType != "" && config.Cluster.Gateway.ServiceType != c.Opts.ClusterGatewayServiceType {
		log.Printf("Updating cluster gateway service type: %s -> %s\n", config.Cluster.Gateway.ServiceType, c.Opts.ClusterGatewayServiceType)
		config.Cluster.Gateway.ServiceType = c.Opts.ClusterGatewayServiceType
	}

	if len(c.Opts.ClusterGatewayIPAddresses) > 0 {
		log.Printf("Updating cluster gateway IP addresses\n")

		config.Cluster.Gateway.IPAddresses = c.Opts.ClusterGatewayIPAddresses
	}

	if c.Opts.ClusterPublicGatewayServiceType != "" && config.Cluster.PublicGateway.ServiceType != c.Opts.ClusterPublicGatewayServiceType {
		log.Printf("Updating cluster public gateway service type: %s -> %s\n", config.Cluster.PublicGateway.ServiceType, c.Opts.ClusterPublicGatewayServiceType)
		config.Cluster.PublicGateway.ServiceType = c.Opts.ClusterPublicGatewayServiceType
	}

	if len(c.Opts.ClusterPublicGatewayIPAddresses) > 0 {
		log.Printf("Updating cluster public gateway IP addresses\n")

		config.Cluster.PublicGateway.IPAddresses = c.Opts.ClusterPublicGatewayIPAddresses
	}
}

func (c *UpdateInstallConfigCmd) applyACMEUpdates(config *files.RootConfig, vault *files.InstallVault, tracker *SecretDependencyTracker) {
	if !c.Opts.ACMEEnabled {
		return
	}

	acmeChanged := false

	certIssuer := config.Codesphere.EnsureCertIssuer()
	if certIssuer.Acme == nil {
		certIssuer.Acme = &files.ACMEConfig{}
	}

	if certIssuer.Type != files.CertIssuerTypeACME {
		log.Printf("Setting cert issuer type to ACME\n")

		certIssuer.Type = files.CertIssuerTypeACME
		acmeChanged = true
	}

	if c.Opts.ACMEIssuerName != "" && certIssuer.Acme.Name != c.Opts.ACMEIssuerName {
		log.Printf("Updating ACME issuer name: %s -> %s\n", certIssuer.Acme.Name, c.Opts.ACMEIssuerName)
		certIssuer.Acme.Name = c.Opts.ACMEIssuerName
		acmeChanged = true
	}

	if c.Opts.ACMEEmail != "" && certIssuer.Acme.Email != c.Opts.ACMEEmail {
		log.Printf("Updating ACME email: %s -> %s\n", certIssuer.Acme.Email, c.Opts.ACMEEmail)
		certIssuer.Acme.Email = c.Opts.ACMEEmail
		acmeChanged = true
	}

	if c.Opts.ACMEServer != "" && certIssuer.Acme.Server != c.Opts.ACMEServer {
		log.Printf("Updating ACME server: %s -> %s\n", certIssuer.Acme.Server, c.Opts.ACMEServer)
		certIssuer.Acme.Server = c.Opts.ACMEServer
		acmeChanged = true
	}

	if c.Opts.ACMEEABKeyID != "" && certIssuer.Acme.EABKeyID != c.Opts.ACMEEABKeyID {
		log.Printf("Updating ACME EAB key ID: %s -> %s\n", certIssuer.Acme.EABKeyID, c.Opts.ACMEEABKeyID)
		certIssuer.Acme.EABKeyID = c.Opts.ACMEEABKeyID
		acmeChanged = true
	}

	if c.Opts.ACMEEABMacKey != "" {
		currentKey := ""
		if s := vault.GetSecret(files.SecretAcmeEabMacKey); s != nil && s.Fields != nil {
			currentKey = s.Fields.Password
		}

		if currentKey != c.Opts.ACMEEABMacKey {
			log.Printf("Updating ACME EAB MAC key\n")
			vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeEabMacKey, Fields: &files.SecretFields{Password: c.Opts.ACMEEABMacKey}})

			acmeChanged = true
		}
	}

	if c.Opts.ACMECustomDomainsEABKeyID != "" && certIssuer.Acme.CustomDomainsEABKeyID != c.Opts.ACMECustomDomainsEABKeyID {
		log.Printf("Updating ACME custom-domains EAB key ID: %s -> %s\n", certIssuer.Acme.CustomDomainsEABKeyID, c.Opts.ACMECustomDomainsEABKeyID)
		certIssuer.Acme.CustomDomainsEABKeyID = c.Opts.ACMECustomDomainsEABKeyID
		acmeChanged = true
	}

	if c.Opts.ACMECustomDomainsEABMacKey != "" {
		currentKey := ""
		if s := vault.GetSecret(files.SecretAcmeCustomDomainsEabMacKey); s != nil && s.Fields != nil {
			currentKey = s.Fields.Password
		}

		if currentKey != c.Opts.ACMECustomDomainsEABMacKey {
			log.Printf("Updating ACME custom-domains EAB MAC key\n")
			vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeCustomDomainsEabMacKey, Fields: &files.SecretFields{Password: c.Opts.ACMECustomDomainsEABMacKey}})

			acmeChanged = true
		}
	}

	// Update DNS-01 solver configuration
	if c.Opts.ACMEDNS01Provider != "" {
		if certIssuer.Acme.Solver.DNS01 == nil {
			certIssuer.Acme.Solver.DNS01 = &files.ACMEDNS01Solver{}
		}

		if certIssuer.Acme.Solver.DNS01.Provider != c.Opts.ACMEDNS01Provider {
			log.Printf("Updating ACME DNS-01 provider: %s -> %s\n",
				certIssuer.Acme.Solver.DNS01.Provider, c.Opts.ACMEDNS01Provider)
			certIssuer.Acme.Solver.DNS01.Provider = c.Opts.ACMEDNS01Provider
			acmeChanged = true
		}
	}

	if acmeChanged {
		tracker.MarkACMEConfigChanged()
	}
}

func (c *UpdateInstallConfigCmd) applyCodesphereUpdates(config *files.RootConfig) {
	if c.Opts.CodesphereDomain != "" && config.Codesphere.Domain != c.Opts.CodesphereDomain {
		log.Printf("Updating Codesphere domain: %s -> %s\n", config.Codesphere.Domain, c.Opts.CodesphereDomain)
		config.Codesphere.Domain = c.Opts.CodesphereDomain
	}

	if c.Opts.CodespherePublicIP != "" && config.Codesphere.PublicIP != c.Opts.CodespherePublicIP {
		log.Printf("Updating Codesphere public IP: %s -> %s\n", config.Codesphere.PublicIP, c.Opts.CodespherePublicIP)
		config.Codesphere.PublicIP = c.Opts.CodespherePublicIP
	}

	if c.Opts.CodesphereWorkspaceHostingBaseDomain != "" && config.Codesphere.WorkspaceHostingBaseDomain != c.Opts.CodesphereWorkspaceHostingBaseDomain {
		log.Printf("Updating workspace hosting base domain: %s -> %s\n", config.Codesphere.WorkspaceHostingBaseDomain, c.Opts.CodesphereWorkspaceHostingBaseDomain)
		config.Codesphere.WorkspaceHostingBaseDomain = c.Opts.CodesphereWorkspaceHostingBaseDomain
	}

	if c.Opts.CodesphereCustomDomainsCNameBaseDomain != "" && config.Codesphere.CustomDomains.CNameBaseDomain != c.Opts.CodesphereCustomDomainsCNameBaseDomain {
		log.Printf("Updating custom domains CNAME base domain: %s -> %s\n", config.Codesphere.CustomDomains.CNameBaseDomain, c.Opts.CodesphereCustomDomainsCNameBaseDomain)
		config.Codesphere.CustomDomains.CNameBaseDomain = c.Opts.CodesphereCustomDomainsCNameBaseDomain
	}

	if len(c.Opts.CodesphereDNSServers) > 0 {
		log.Printf("Updating DNS servers\n")

		config.Codesphere.DNSServers = c.Opts.CodesphereDNSServers
	}
}

// approve prints what is about to change and asks the operator to confirm it. --yes approves
// without asking; otherwise only an explicit yes counts, so a run without a terminal (an
// empty answer) declines.
func (c *UpdateInstallConfigCmd) approve(question, intro string, items []string) bool {
	if c.Opts.Yes {
		return true
	}

	log.Printf("\n%s\n", intro)

	for _, item := range items {
		log.Printf("  - %s\n", item)
	}

	return c.Prompter.Bool(question, false)
}

// confirmAndAddMissingSecrets asks about the secrets the vault is missing and adds them if
// the operator agrees. Returns the names of the ones that were added, none if the operator
// declined.
func (c *UpdateInstallConfigCmd) confirmAndAddMissingSecrets(config *files.RootConfig, vault *files.InstallVault, sshKeyType secrets.SSHKeyType) ([]string, error) {
	missing, err := missingSecrets(config, vault, sshKeyType)
	if err != nil {
		return nil, fmt.Errorf("failed to determine missing secrets: %w", err)
	}

	if len(missing) == 0 {
		return nil, nil
	}

	if !c.approve("Generate them?", "The vault does not have these secrets yet:", missing) {
		log.Printf("\nSkipped %d missing secret(s): %s\n", len(missing), strings.Join(missing, ", "))

		return nil, nil
	}

	added, err := addMissingSecrets(config, vault, sshKeyType)
	if err != nil {
		return nil, fmt.Errorf("failed to add missing secrets: %w", err)
	}

	log.Printf("\nAdded %d secret(s) missing from the vault: %s\n", len(added), strings.Join(added, ", "))

	return added, nil
}

// missingSecrets reports what addMissingSecrets would generate, without changing anything:
// it runs against copies, so only the names survive.
func missingSecrets(config *files.RootConfig, vault *files.InstallVault, sshKeyType secrets.SSHKeyType) ([]string, error) {
	configCopy, err := config.Clone()
	if err != nil {
		return nil, fmt.Errorf("copy config: %w", err)
	}

	return addMissingSecrets(configCopy, vault.Clone(), sshKeyType)
}

// addMissingSecrets generates the secrets the vault does not have yet and returns their
// names. EnsureSecrets keeps what is already there, so this only ever adds.
func addMissingSecrets(config *files.RootConfig, vault *files.InstallVault, sshKeyType secrets.SSHKeyType) ([]string, error) {
	existing := make(map[string]bool, len(vault.Secrets))
	for _, secret := range vault.Secrets {
		existing[secret.Name] = true
	}

	if err := secrets.EnsureSecrets(vault, config, sshKeyType); err != nil {
		return nil, fmt.Errorf("ensure secrets: %w", err)
	}

	added := []string{}

	for _, secret := range vault.Secrets {
		if !existing[secret.Name] {
			added = append(added, secret.Name)
		}
	}

	sort.Strings(added)

	return added, nil
}

func (c *UpdateInstallConfigCmd) regenerateSecrets(config *files.RootConfig, vault *files.InstallVault, tracker *SecretDependencyTracker) error {
	if tracker.NeedsPostgresPrimaryCertRegen() {
		log.Println("  - Regenerating PostgreSQL primary server certificate...")

		caSecret := vault.GetSecret(files.SecretPostgresCaKeyPem)
		if caSecret == nil || caSecret.File == nil {
			return fmt.Errorf("postgres CA key not found in vault")
		}

		primaryKeyPEM, primaryCertPEM, err := secrets.GenerateServerCertificate(
			caSecret.File.Content,
			config.Postgres.CACertPem,
			config.Postgres.Primary.Hostname,
			[]string{config.Postgres.Primary.IP},
		)
		if err != nil {
			return fmt.Errorf("failed to regenerate primary PostgreSQL certificate: %w", err)
		}

		vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresPrimaryServerKeyPem, File: &files.SecretFile{Name: "primary.key", Content: primaryKeyPEM}})

		config.Postgres.Primary.SSLConfig.ServerCertPem = primaryCertPEM
	}

	if tracker.NeedsPostgresReplicaCertRegen() && config.Postgres.Replica != nil {
		log.Println("  - Regenerating PostgreSQL replica server certificate...")

		caSecret := vault.GetSecret(files.SecretPostgresCaKeyPem)
		if caSecret == nil || caSecret.File == nil {
			return fmt.Errorf("postgres CA key not found in vault")
		}

		replicaKeyPEM, replicaCertPEM, err := secrets.GenerateServerCertificate(
			caSecret.File.Content,
			config.Postgres.CACertPem,
			config.Postgres.Replica.Name,
			[]string{config.Postgres.Replica.IP},
		)
		if err != nil {
			return fmt.Errorf("failed to regenerate replica PostgreSQL certificate: %w", err)
		}

		vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresReplicaServerKeyPem, File: &files.SecretFile{Name: "replica.key", Content: replicaKeyPEM}})

		config.Postgres.Replica.SSLConfig.ServerCertPem = replicaCertPEM
	}

	return nil
}

func (c *UpdateInstallConfigCmd) printSuccessMessage(tracker *SecretDependencyTracker, added []string) {
	log.Println("\n" + strings.Repeat("=", 70))
	log.Println("Configuration successfully updated!")
	log.Println(strings.Repeat("=", 70))

	if tracker.HasChanges() {
		log.Println("\nRegenerated secrets:")

		for _, change := range tracker.Regenerates() {
			log.Printf("  ✓ %s\n", change)
		}
	}

	if len(added) > 0 {
		log.Println("\nGenerated missing secrets:")

		for _, name := range added {
			log.Printf("  ✓ %s\n", name)
		}
	}

	log.Println("\nThe vault file has been updated and re-encrypted with SOPS.")
	log.Println()
}

// SecretDependencyTracker records which secrets must be regenerated because of config changes.
type SecretDependencyTracker struct {
	postgresPrimaryCertNeedsRegen bool
	postgresReplicaCertNeedsRegen bool
	acmeConfigChanged             bool
}

// NewSecretDependencyTracker returns a tracker without any recorded changes.
func NewSecretDependencyTracker() *SecretDependencyTracker {
	return &SecretDependencyTracker{}
}

// MarkPostgresPrimaryCertNeedsRegen records that the PostgreSQL primary certificate must be regenerated.
func (t *SecretDependencyTracker) MarkPostgresPrimaryCertNeedsRegen() {
	t.postgresPrimaryCertNeedsRegen = true
}

// MarkPostgresReplicaCertNeedsRegen records that the PostgreSQL replica certificate must be regenerated.
func (t *SecretDependencyTracker) MarkPostgresReplicaCertNeedsRegen() {
	t.postgresReplicaCertNeedsRegen = true
}

// MarkACMEConfigChanged records that the ACME configuration changed.
func (t *SecretDependencyTracker) MarkACMEConfigChanged() {
	t.acmeConfigChanged = true
}

// NeedsPostgresPrimaryCertRegen reports whether the PostgreSQL primary certificate must be regenerated.
func (t *SecretDependencyTracker) NeedsPostgresPrimaryCertRegen() bool {
	return t.postgresPrimaryCertNeedsRegen
}

// NeedsPostgresReplicaCertRegen reports whether the PostgreSQL replica certificate must be regenerated.
func (t *SecretDependencyTracker) NeedsPostgresReplicaCertRegen() bool {
	return t.postgresReplicaCertNeedsRegen
}

// ACMEConfigChanged reports whether the ACME configuration changed.
func (t *SecretDependencyTracker) ACMEConfigChanged() bool {
	return t.acmeConfigChanged
}

// Regenerates describes, in operator-facing terms, what the tracked changes cause to be
// regenerated. Drives both the confirmation prompt and the summary, so the two cannot drift.
func (t *SecretDependencyTracker) Regenerates() []string {
	changes := []string{}

	if t.postgresPrimaryCertNeedsRegen {
		changes = append(changes, "PostgreSQL primary server certificate")
	}

	if t.postgresReplicaCertNeedsRegen {
		changes = append(changes, "PostgreSQL replica server certificate")
	}

	if t.acmeConfigChanged {
		changes = append(changes, "ACME configuration")
	}

	return changes
}

// HasChanges reports whether any secret must be regenerated.
func (t *SecretDependencyTracker) HasChanges() bool {
	return t.postgresPrimaryCertNeedsRegen || t.postgresReplicaCertNeedsRegen || t.acmeConfigChanged
}
