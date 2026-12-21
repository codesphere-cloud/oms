// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/codesphere-cloud/oms/internal/util"
	"k8s.io/apimachinery/pkg/util/validation"
)

// CollectInteractively asks the operator for the install config. An interrupt (ctx cancelled)
// ends the process at the next question instead of collecting further answers.
func (g *InstallConfig) CollectInteractively(ctx context.Context) error {
	g.pendingRegistryKey = nil
	prompter := prompt.NewPrompter(ctx, true)

	g.collectCodespherePackageConfig(prompter)
	g.collectDeploymentConfig(prompter)
	g.collectDatacenterConfig(prompter)

	if err := g.collectRegistryConfig(ctx, prompter); err != nil {
		return fmt.Errorf("collect registry configuration: %w", err)
	}

	g.collectPostgresConfig(prompter)

	if !g.Config.InCluster() {
		g.collectCephConfig(prompter)
	}

	g.collectK8sConfig(prompter)
	g.collectGatewayConfig(prompter)
	g.collectMetalLBConfig(prompter)
	g.collectACMEConfig(prompter)
	g.collectCodesphereConfig(prompter)

	if err := g.collectAuthenticationConfig(prompter); err != nil {
		return fmt.Errorf("collect authentication configuration: %w", err)
	}

	version := ""
	if g.Config.Operations != nil {
		version = g.Config.Operations.Codesphere.Version
	}

	if prompter.Bool("Configure the standard Codesphere managed services", version != "") {
		if version == "" {
			version = prompter.String("Codesphere package version for managed-service defaults", "")
			if version == "" {
				return fmt.Errorf("a Codesphere package version is required to configure standard managed services")
			}

			g.Config.SetCodespherePackage(version, "")
		}

		ApplyManagedServiceDefaults(g.Config, version)

		for _, flag := range StandardManagedServiceFlags {
			// The wizard does not opt into Flux on behalf of the pinned package.
			if flag != "vcluster-helm-integration" {
				g.Config.Codesphere.Internal = util.AppendUnique(g.Config.Codesphere.Internal, flag)
			}
		}
	}

	return nil
}

func (g *InstallConfig) collectString(prompter prompt.Prompter, question, defaultVal string) string {
	return prompter.String(question, defaultVal)
}

func (g *InstallConfig) collectInt(prompter prompt.Prompter, question string, defaultVal int) int {
	return prompter.Int(question, defaultVal)
}

func (g *InstallConfig) collectStringSlice(prompter prompt.Prompter, question string, defaultVal []string) []string {
	return prompter.StringSlice(question, defaultVal)
}

func (g *InstallConfig) collectChoice(prompter prompt.Prompter, question string, options []string, defaultVal string) string {
	return prompter.Choice(question, options, defaultVal)
}

func k8sNodesToStringSlice(nodes []files.K8sNode) []string {
	ips := make([]string, len(nodes))
	for i, node := range nodes {
		ips[i] = node.IPAddress
	}

	return ips
}

func stringSliceToK8sNodes(ips []string) []files.K8sNode {
	nodes := make([]files.K8sNode, len(ips))
	for i, ip := range ips {
		nodes[i] = files.K8sNode{IPAddress: ip}
	}

	return nodes
}

func (g *InstallConfig) collectCodespherePackageConfig(prompter prompt.Prompter) {
	log.Println("=== Codesphere Package ===")

	selection := files.CodespherePackageConfig{}
	if g.Config.Operations != nil {
		selection = g.Config.Operations.Codesphere
	}

	version := g.collectString(prompter, "Codesphere version (optional)", selection.Version)
	if version == "" {
		return
	}
	// A hash from the previous version must not become the default for a new version.
	if version != selection.Version {
		selection.Hash = ""
	}

	hash := g.collectString(prompter, "Codesphere build hash (optional)", selection.Hash)
	g.Config.SetCodespherePackage(version, hash)
}

func (g *InstallConfig) collectDeploymentConfig(prompter prompt.Prompter) {
	log.Println("\n=== Deployment Configuration ===")

	var deployment files.DeploymentConfig
	if g.Config.Deployment != nil {
		deployment = *g.Config.Deployment
	}

	mode := prompter.Choice("Deployment mode", []string{files.DeploymentClassic, files.DeploymentInCluster}, cmp.Or(deployment.Mode, files.DeploymentClassic))
	if mode == files.DeploymentClassic {
		if g.Config.Deployment != nil {
			g.Config.Deployment = &files.DeploymentConfig{Mode: mode}
		}

		return
	}

	deployment.Mode = mode
	if mode == files.DeploymentInCluster {
		deployment.Storage = collectDeploymentStorage(prompter, deployment.Storage)
	}

	g.Config.Deployment = &deployment
}

func collectDeploymentStorage(prompter prompt.Prompter, storage files.DeploymentStorageConfig) files.DeploymentStorageConfig {
	storage.Engine = prompter.Choice("Storage engine", []string{files.StorageExistingCSI, files.StorageLocal, files.StorageRookCeph}, storage.StorageEngine(files.StorageExistingCSI))
	storage.Provider = ""

	localPath, deviceFilter, kubeletDir := storage.LocalPath, storage.RookDevicePathFilter, storage.KubeletDir
	storage.LocalPath, storage.RookDevicePathFilter, storage.KubeletDir = "", "", ""

	switch storage.Engine {
	case files.StorageLocal:
		storage.LocalPath = prompter.String("Local NFS export path (optional)", localPath)
	case files.StorageRookCeph:
		storage.RookDevicePathFilter = prompter.String("Rook OSD device path filter (required, regular expression)", deviceFilter)
	}

	if storage.Engine == files.StorageRookCeph || storage.Engine == files.StorageLocal {
		storage.KubeletDir = prompter.String("Kubelet root directory (optional)", kubeletDir)
	}

	storage.WorkspaceStorageClass = prompter.String("Workspace RWX StorageClass (optional)", storage.WorkspaceStorageClass)
	storage.RWOStorageClass = prompter.String("Shared RWO StorageClass (optional)", storage.RWOStorageClass)
	storage.PostgresStorageClass = prompter.String("PostgreSQL override for shared RWO StorageClass (optional)", storage.PostgresStorageClass)
	storage.PrometheusStorageClass = prompter.String("Prometheus override for shared RWO StorageClass (optional)", storage.PrometheusStorageClass)

	return storage
}

func (g *InstallConfig) collectDatacenterConfig(prompter prompt.Prompter) {
	log.Println("=== Datacenter Configuration ===")

	g.Config.Datacenter.ID = g.collectInt(prompter, "Datacenter ID", g.Config.Datacenter.ID)
	g.Config.Datacenter.Name = g.collectString(prompter, "Datacenter name", g.Config.Datacenter.Name)
	g.Config.Datacenter.City = g.collectString(prompter, "Datacenter city", g.Config.Datacenter.City)
	g.Config.Datacenter.CountryCode = g.collectString(prompter, "Country code", g.Config.Datacenter.CountryCode)

	if !g.Config.InCluster() {
		g.Config.Secrets.BaseDir = g.collectString(prompter, "Secrets base directory on the installer host (contains prod.vault.yaml)", "/root/secrets")
	}
}

func (g *InstallConfig) collectRegistryConfig(ctx context.Context, prompter *prompt.StdinPrompter) error {
	log.Println("\n=== Container Registry Configuration ===")

	registry := g.Config.Registry
	previousServer := registry.Server

	if g.Config.InCluster() {
		log.Println("Non-GHCR image registries require Kubernetes 1.34 or newer. On older clusters or when mutating admission policies are unavailable, choose ghcr.io for images and add registry.codesphere.com for charts.")
	}

	server, err := NormalizeRegistry(prompter.String("Container registry server", cmp.Or(registry.Server, CodesphereRegistryURL)))
	if err != nil {
		return err
	}

	registry.Server = server
	if isCodesphereRegistry(server) {
		registry.ReplaceImagesInBom = true
	} else {
		registry.ReplaceImagesInBom = prompter.Bool("Replace images in BOM", registry.ReplaceImagesInBom)
	}

	username, password, err := g.collectRegistryLogin(ctx, prompter, server, files.SecretRegistryPassword)
	if err != nil {
		return err
	}

	if password == "" && !g.willGenerateRegistryPassword(files.SecretRegistryPassword) {
		if previousServer != server || g.Vault == nil || g.Vault.Password(files.SecretRegistryPassword) == "" {
			return fmt.Errorf("a credential is required for the primary registry %q", server)
		}
	}

	g.saveRegistryLogin(files.SecretRegistryUsername, files.SecretRegistryPassword, username, password)

	for prompter.Bool("Add an additional registry", false) {
		if err := g.collectAdditionalRegistry(ctx, prompter); err != nil {
			return err
		}
	}

	return nil
}

func isCodesphereRegistry(server string) bool {
	return strings.EqualFold(RegistryHost(server), CodesphereRegistryURL)
}

func (g *InstallConfig) collectRegistryLogin(ctx context.Context, prompter *prompt.StdinPrompter, server, passwordKey string) (string, string, error) {
	if isCodesphereRegistry(server) && g.chooseInstallationKey(ctx, prompter, passwordKey) {
		return CodesphereRegistryUsername, "", nil
	}

	username := CodesphereRegistryUsername
	question := "OMS Portal API key"

	if !isCodesphereRegistry(server) {
		username = prompter.String("Registry username", "")
		question = "Registry password or token"
	}

	password, err := prompter.Secret(question)
	if err != nil {
		return "", "", fmt.Errorf("read registry credential: %w", err)
	}

	return username, password, nil
}

func (g *InstallConfig) collectAdditionalRegistry(ctx context.Context, prompter *prompt.StdinPrompter) error {
	server := prompter.String("Additional registry server", "")
	if server == "" {
		return fmt.Errorf("additional registry server is required")
	}

	server, err := NormalizeRegistry(server)
	if err != nil {
		return err
	}

	defaultName := ""
	if isCodesphereRegistry(server) {
		defaultName = files.CodesphereRegistryName
	}

	name := prompter.String("Additional registry name (used to name its vault entries)", defaultName)
	usernameKey := files.AdditionalRegistryUsernameSecret(name)

	passwordKey := files.AdditionalRegistryPasswordSecret(name)
	if name == "" || len(validation.IsConfigMapKey(usernameKey+".password")) != 0 || len(validation.IsConfigMapKey(passwordKey+".password")) != 0 {
		return fmt.Errorf("invalid additional registry name %q: it must produce valid Kubernetes Secret keys", name)
	}

	if isCodesphereRegistry(server) && g.Config.InCluster() && name != files.CodesphereRegistryName {
		return fmt.Errorf("name the additional Codesphere chart registry %q", files.CodesphereRegistryName)
	}

	if slices.ContainsFunc(g.Config.AdditionalRegistries, func(registry files.AdditionalRegistryConfig) bool { return registry.Name == name }) {
		return fmt.Errorf("additional registry name %q is already in use", name)
	}

	username, password, err := g.collectRegistryLogin(ctx, prompter, server, passwordKey)
	if err != nil {
		return err
	}

	if username == "" || (password == "" && !g.willGenerateRegistryPassword(passwordKey)) {
		return fmt.Errorf("credentials are required for additional registry %q", name)
	}

	g.Config.SetAdditionalRegistry(files.AdditionalRegistryConfig{Name: name, Registry: server})
	g.saveRegistryLogin(usernameKey, passwordKey, username, password)

	return nil
}

func (g *InstallConfig) saveRegistryLogin(usernameKey, passwordKey, username, password string) {
	if g.Vault == nil {
		g.Vault = &files.InstallVault{}
	}

	if username != "" {
		g.Vault.SetSecret(files.SecretEntry{Name: usernameKey, Fields: &files.SecretFields{Password: username}})
	}

	if password != "" {
		g.Vault.SetSecret(files.SecretEntry{Name: passwordKey, Fields: &files.SecretFields{Password: password}})
	}
}

func (g *InstallConfig) collectPostgresConfig(prompter prompt.Prompter) {
	log.Println("\n=== PostgreSQL Configuration ===")

	choices := []string{"install", "external", files.PostgresModeInCluster}
	defaultMode := "install"

	if g.Config.InCluster() {
		choices = []string{files.PostgresModeInCluster, "external"}

		defaultMode = files.PostgresModeInCluster

		if g.Config.Postgres.Mode == "external" {
			defaultMode = "external"
		}
	}

	g.Config.Postgres.Mode = g.collectChoice(prompter, "PostgreSQL setup", choices, defaultMode)

	switch g.Config.Postgres.Mode {
	case "install":
		if g.Config.Postgres.Primary == nil {
			g.Config.Postgres.Primary = &files.PostgresPrimaryConfig{}
		}

		defaultPrimaryIP := g.Config.Postgres.Primary.IP
		if defaultPrimaryIP == "" {
			defaultPrimaryIP = "10.50.0.2"
		}

		defaultPrimaryHostname := g.Config.Postgres.Primary.Hostname
		if defaultPrimaryHostname == "" {
			defaultPrimaryHostname = "pg-primary-node"
		}

		g.Config.Postgres.Primary.IP = g.collectString(prompter, "Primary PostgreSQL server IP", defaultPrimaryIP)
		g.Config.Postgres.Primary.Hostname = g.collectString(prompter, "Primary PostgreSQL hostname", defaultPrimaryHostname)

		hasReplica := prompter.Bool("Configure PostgreSQL replica", g.Config.Postgres.Replica != nil)
		if hasReplica {
			if g.Config.Postgres.Replica == nil {
				g.Config.Postgres.Replica = &files.PostgresReplicaConfig{}
			}

			g.Config.Postgres.Replica.IP = g.collectString(prompter, "Replica PostgreSQL server IP", "10.50.0.3")
			g.Config.Postgres.Replica.Name = g.collectString(prompter, "Replica name (lowercase alphanumeric + underscore only)", "replica1")
		} else {
			g.Config.Postgres.Replica = nil
		}
	case files.PostgresModeInCluster:
		g.Config.Postgres.Primary, g.Config.Postgres.Replica = nil, nil
	case "external":
		g.Config.Postgres.ServerAddress = g.collectString(prompter, "External PostgreSQL server address", cmp.Or(g.Config.Postgres.ServerAddress, "postgres.example.com:5432"))
	}
}

func (g *InstallConfig) collectCephConfig(prompter prompt.Prompter) {
	log.Println("\n=== Ceph Configuration ===")

	g.Config.Ceph.NodesSubnet = g.collectString(prompter, "Ceph nodes subnet (CIDR)", "10.53.101.0/24")

	if len(g.Config.Ceph.Hosts) == 0 {
		numHosts := prompter.Int("Number of Ceph hosts", 3)

		g.Config.Ceph.Hosts = make([]files.CephHost, numHosts)
		for i := 0; i < numHosts; i++ {
			log.Printf("\nCeph Host %d:\n", i+1)
			g.Config.Ceph.Hosts[i].Hostname = prompter.String("  Hostname (as shown by 'hostname' command)", fmt.Sprintf("ceph-node-%d", i))
			g.Config.Ceph.Hosts[i].IPAddress = prompter.String("  IP address", fmt.Sprintf("10.53.101.%d", i+2))
			g.Config.Ceph.Hosts[i].IsMaster = (i == 0)
		}
	} else {
		existingHosts := g.Config.Ceph.Hosts

		g.Config.Ceph.Hosts = make([]files.CephHost, len(existingHosts))
		for i, host := range existingHosts {
			g.Config.Ceph.Hosts[i] = files.CephHost(host)
		}
	}
}

func (g *InstallConfig) collectK8sConfig(prompter prompt.Prompter) {
	log.Println("\n=== Kubernetes Configuration ===")

	if g.Config.InCluster() {
		g.Config.Kubernetes.ManagedByCodesphere = false
	} else {
		g.Config.Kubernetes.ManagedByCodesphere = prompter.Bool("Use Codesphere-managed Kubernetes (k0s)", g.Config.Kubernetes.ManagedByCodesphere)
	}

	if g.Config.Kubernetes.ManagedByCodesphere {
		defaultAPIServerHost := g.Config.Kubernetes.APIServerHost
		if defaultAPIServerHost == "" {
			defaultAPIServerHost = "10.50.0.2"
		}

		g.Config.Kubernetes.APIServerHost = g.collectString(prompter, "Kubernetes API server host (LB/DNS/IP)", defaultAPIServerHost)

		defaultControlPlanes := k8sNodesToStringSlice(g.Config.Kubernetes.ControlPlanes)
		if len(defaultControlPlanes) == 0 {
			defaultControlPlanes = []string{"10.50.0.2"}
		}

		defaultWorkers := k8sNodesToStringSlice(g.Config.Kubernetes.Workers)

		controlPlaneIPs := g.collectStringSlice(prompter, "Control plane IP addresses (comma-separated)", defaultControlPlanes)
		workerIPs := g.collectStringSlice(prompter, "Worker node IP addresses (comma-separated)", defaultWorkers)

		g.Config.Kubernetes.ControlPlanes = stringSliceToK8sNodes(controlPlaneIPs)
		g.Config.Kubernetes.Workers = stringSliceToK8sNodes(workerIPs)
		g.Config.Kubernetes.NeedsKubeConfig = false
	} else {
		g.Config.Kubernetes.PodCIDR = g.collectString(prompter, "Pod CIDR of external cluster", cmp.Or(g.Config.Kubernetes.PodCIDR, files.DefaultKubernetesPodCIDR))

		g.Config.Kubernetes.ServiceCIDR = g.collectString(prompter, "Service CIDR of external cluster", cmp.Or(g.Config.Kubernetes.ServiceCIDR, files.DefaultKubernetesServiceCIDR))
		if g.Config.InCluster() {
			g.Config.Kubernetes.APIServerHost = ""
			g.Config.Kubernetes.ControlPlanes, g.Config.Kubernetes.Workers = nil, nil
		}

		g.Config.Kubernetes.NeedsKubeConfig = true

		log.Println("Note: You'll need to provide kubeconfig in the vault file for external Kubernetes")
	}
}

func (g *InstallConfig) collectGatewayConfig(prompter prompt.Prompter) {
	log.Println("\n=== Cluster Gateway Configuration ===")

	g.Config.Cluster.Gateway.ServiceType = g.collectChoice(prompter, "Gateway service type", []string{"LoadBalancer", "ExternalIP"}, "LoadBalancer")
	if g.Config.Cluster.Gateway.ServiceType == "ExternalIP" {
		g.Config.Cluster.Gateway.IPAddresses = g.collectStringSlice(prompter, "Gateway IP addresses (comma-separated)", []string{"10.51.0.2", "10.51.0.3"})
	}

	g.Config.Cluster.PublicGateway.ServiceType = g.collectChoice(prompter, "Public gateway service type", []string{"LoadBalancer", "ExternalIP"}, "LoadBalancer")
	if g.Config.Cluster.PublicGateway.ServiceType == "ExternalIP" {
		g.Config.Cluster.PublicGateway.IPAddresses = g.collectStringSlice(prompter, "Public gateway IP addresses (comma-separated)", []string{"10.52.0.2", "10.52.0.3"})
	}
}

func (g *InstallConfig) collectMetalLBConfig(prompter prompt.Prompter) {
	log.Println("\n=== MetalLB Configuration (Optional) ===")

	if g.Config.Cluster.MetalLB == nil {
		g.Config.Cluster.MetalLB = &files.MetalLBConfig{}
	}

	g.Config.Cluster.MetalLB.Enabled = prompter.Bool("Enable MetalLB", g.Config.Cluster.MetalLB.Enabled)

	if g.Config.Cluster.MetalLB.Enabled {
		defaultNumPools := len(g.Config.Cluster.MetalLB.Pools)
		if defaultNumPools == 0 {
			defaultNumPools = 1
		}

		numPools := prompter.Int("Number of MetalLB IP pools", defaultNumPools)

		existingPools := g.Config.Cluster.MetalLB.Pools

		g.Config.Cluster.MetalLB.Pools = make([]files.MetalLBPoolDef, numPools)
		for i := 0; i < numPools; i++ {
			log.Printf("\nMetalLB Pool %d:\n", i+1)

			defaultName := fmt.Sprintf("pool-%d", i+1)

			var defaultIPs []string

			if i < len(existingPools) {
				defaultName = existingPools[i].Name
				defaultIPs = existingPools[i].IPAddresses
			}

			if len(defaultIPs) == 0 {
				defaultIPs = []string{"10.10.10.100-10.10.10.200"}
			}

			poolName := prompter.String("  Pool name", defaultName)
			poolIPs := prompter.StringSlice("  IP addresses/ranges (comma-separated)", defaultIPs)
			g.Config.Cluster.MetalLB.Pools[i] = files.MetalLBPoolDef{
				Name:        poolName,
				IPAddresses: poolIPs,
			}
		}
	}
}

func (g *InstallConfig) collectACMEConfig(prompter prompt.Prompter) {
	log.Println("\n=== ACME Certificate Configuration (Optional) ===")

	certIssuer := g.Config.Codesphere.EnsureCertIssuer()

	// Initialize ACME config if it doesn't exist
	if certIssuer.Acme == nil {
		certIssuer.Acme = &files.ACMEConfig{}
	}

	acmeEnabled := prompter.Bool("Enable ACME certificate issuer (e.g., Let's Encrypt)", certIssuer.Type == files.CertIssuerTypeACME)
	if !acmeEnabled {
		certIssuer.Acme = nil
		certIssuer.Type = files.CertIssuerTypeSelfSigned

		return
	}

	certIssuer.Type = files.CertIssuerTypeACME

	defaultIssuerName := certIssuer.Acme.Name
	if defaultIssuerName == "" {
		defaultIssuerName = "acme-issuer"
	}

	certIssuer.Acme.Name = g.collectString(prompter, "ACME issuer name", defaultIssuerName)

	defaultEmail := certIssuer.Acme.Email
	if defaultEmail == "" {
		defaultEmail = "admin@example.com"
	}

	certIssuer.Acme.Email = g.collectString(prompter, "Email address for ACME account registration", defaultEmail)

	defaultServer := certIssuer.Acme.Server
	if defaultServer == "" {
		defaultServer = "https://acme-v02.api.letsencrypt.org/directory"
	}

	certIssuer.Acme.Server = g.collectString(prompter, "ACME server URL", defaultServer)

	// External Account Binding (EAB)
	log.Println("\n--- External Account Binding (Optional) ---")

	hasEAB := prompter.Bool("Configure External Account Binding (required by some ACME CAs)", certIssuer.Acme.EABKeyID != "")

	certIssuer.Acme.EABKeyID = ""
	if hasEAB {
		certIssuer.Acme.EABKeyID = g.collectString(prompter, "EAB Key ID", certIssuer.Acme.EABKeyID)
		existingEabKey := ""

		if g.Vault != nil {
			if s := g.Vault.GetSecret(files.SecretAcmeEabMacKey); s != nil && s.Fields != nil {
				existingEabKey = s.Fields.Password
			}
		}

		newEabKey := g.collectString(prompter, "EAB MAC Key", existingEabKey)
		if newEabKey != "" {
			if g.Vault == nil {
				g.Vault = &files.InstallVault{}
			}

			g.Vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeEabMacKey, Fields: &files.SecretFields{Password: newEabKey}})
		}
	}

	// External Account Binding (EAB) for custom domains
	log.Println("\n--- Custom Domains External Account Binding (Optional) ---")

	hasCustomDomainsEAB := prompter.Bool("Configure a separate External Account Binding for custom-domain certificates", certIssuer.Acme.CustomDomainsEABKeyID != "")

	certIssuer.Acme.CustomDomainsEABKeyID = ""
	if hasCustomDomainsEAB {
		certIssuer.Acme.CustomDomainsEABKeyID = g.collectString(prompter, "Custom Domains EAB Key ID", certIssuer.Acme.CustomDomainsEABKeyID)
		existingCustomDomainsEabKey := ""

		if g.Vault != nil {
			if s := g.Vault.GetSecret(files.SecretAcmeCustomDomainsEabMacKey); s != nil && s.Fields != nil {
				existingCustomDomainsEabKey = s.Fields.Password
			}
		}

		newCustomDomainsEabKey := g.collectString(prompter, "Custom Domains EAB MAC Key", existingCustomDomainsEabKey)
		if newCustomDomainsEabKey != "" {
			if g.Vault == nil {
				g.Vault = &files.InstallVault{}
			}

			g.Vault.SetSecret(files.SecretEntry{Name: files.SecretAcmeCustomDomainsEabMacKey, Fields: &files.SecretFields{Password: newCustomDomainsEabKey}})
		}
	}

	// DNS-01 Challenge Configuration
	log.Println("\n--- DNS-01 Challenge Configuration (Optional) ---")

	if certIssuer.Acme.Solver.DNS01 == nil {
		certIssuer.Acme.Solver.DNS01 = &files.ACMEDNS01Solver{}
	}

	useDNS01 := prompter.Bool("Configure DNS-01 challenge solver", certIssuer.Acme.Solver.DNS01.Provider != "")
	if !useDNS01 {
		certIssuer.Acme.Solver.DNS01 = nil
		return
	}

	providerOptions := []string{"route53", "cloudflare", "azure", "gcp", "other"}

	defaultProvider := certIssuer.Acme.Solver.DNS01.Provider
	if defaultProvider == "" {
		defaultProvider = "cloudflare"
	}

	certIssuer.Acme.Solver.DNS01.Provider = g.collectChoice(prompter, "DNS provider", providerOptions, defaultProvider)

	log.Println("Note: Additional DNS provider configuration will need to be added to the vault file.")
	log.Println("Provider config and secrets should be added manually after generation.")
}

func (g *InstallConfig) collectCodesphereConfig(prompter prompt.Prompter) {
	log.Println("\n=== Codesphere Application Configuration ===")

	defaultDomain := g.Config.Codesphere.Domain
	if defaultDomain == "" {
		defaultDomain = "codesphere.yourcompany.com"
	}

	defaultCustomDomain := g.Config.Codesphere.CustomDomains.CNameBaseDomain
	if defaultCustomDomain == "" {
		defaultCustomDomain = "custom.yourcompany.com"
	}

	defaultDNSServers := g.Config.Codesphere.DNSServers
	if len(defaultDNSServers) == 0 {
		defaultDNSServers = []string{"1.1.1.1", "8.8.8.8"}
	}

	g.Config.Codesphere.Domain = g.collectString(prompter, "Domain users visit to manage resources deployed on Codesphere", defaultDomain)

	workspaceDomain := g.Config.Codesphere.WorkspaceHostingBaseDomain
	if workspaceDomain == "" || (g.profileWorkspaceDomain && workspaceDomain == defaultWorkspaceDomain) {
		workspaceDomain = "ws." + g.Config.Codesphere.Domain
	}

	g.Config.Codesphere.WorkspaceHostingBaseDomain = g.collectString(prompter,
		"Workspace base domain (create a wildcard DNS record for *.<workspace base domain> pointing to the public gateway)",
		workspaceDomain)
	g.profileWorkspaceDomain = false
	g.Config.Codesphere.PublicIP = g.collectString(prompter, "Public IP custom domains' A records point to (public gateway IP)", g.Config.Codesphere.PublicIP)
	g.Config.Codesphere.CustomDomains.CNameBaseDomain = g.collectString(prompter,
		"Base domain for CNAME targets Codesphere gives users when they connect their own domains", defaultCustomDomain)
	log.Printf("Point the wildcard DNS record *.%d.%s to the public gateway so those CNAME targets resolve.",
		g.Config.Datacenter.ID, g.Config.Codesphere.CustomDomains.CNameBaseDomain)
	g.Config.Codesphere.DNSServers = g.collectStringSlice(prompter, "DNS servers (comma-separated)", defaultDNSServers)
	g.collectSSHWorkspaceProxyConfig(prompter)

	log.Println("\n=== Workspace Plans Configuration ===")

	if g.Config.Codesphere.WorkspaceImages == nil {
		g.Config.Codesphere.WorkspaceImages = &files.WorkspaceImagesConfig{}
	}

	if g.Config.Codesphere.WorkspaceImages.Agent == nil {
		g.Config.Codesphere.WorkspaceImages.Agent = &files.ImageRef{}
	}

	defaultBomRef := g.Config.Codesphere.WorkspaceImages.Agent.BomRef
	if defaultBomRef == "" {
		defaultBomRef = "workspace-agent-24.04"
	}

	g.Config.Codesphere.WorkspaceImages.Agent.BomRef = g.collectString(prompter, "Workspace agent image BOM reference", defaultBomRef)
	plans := &g.Config.Codesphere.Plans
	hostingPlan := plans.HostingPlans[1]
	hostingPlan.CPUTenth = g.collectInt(prompter, "Standard hosting plan CPU (tenths, e.g., 10 = 1 core)", hostingPlan.CPUTenth)
	hostingPlan.MemoryMb = g.collectInt(prompter, "Standard hosting plan memory (MB)", hostingPlan.MemoryMb)
	hostingPlan.StorageMb = g.collectInt(prompter, "Standard hosting plan storage (MB)", hostingPlan.StorageMb)
	hostingPlan.TempStorageMb = g.collectInt(prompter, "Standard hosting plan temp storage (MB)", hostingPlan.TempStorageMb)
	plans.HostingPlans[1] = hostingPlan

	workspacePlan := plans.WorkspacePlans[1]
	workspacePlan.Name = g.collectString(prompter, "Standard workspace plan name", workspacePlan.Name)
	workspacePlan.MaxReplicas = g.collectInt(prompter, "Max replicas per standard workspace", workspacePlan.MaxReplicas)
	plans.WorkspacePlans[1] = workspacePlan

	g.collectOpenBaoConfig(prompter)
	g.collectOpenfgaBackupsConfig(prompter)
}

func (g *InstallConfig) collectSSHWorkspaceProxyConfig(prompter prompt.Prompter) {
	service := g.Config.Codesphere.EnsureSSHWorkspaceProxyService()
	service.Type = g.collectChoice(prompter, "SSH workspace proxy service type", files.SSHWorkspaceProxyServiceTypes, service.ServiceType())

	nodePort := 0
	if service.IsNodePort() {
		nodePort = g.collectInt(prompter, "SSH workspace proxy node port", service.ServiceNodePort())
	}

	loadBalancerIP := ""
	if service.IsLoadBalancer() {
		loadBalancerIP = g.collectString(prompter, "SSH workspace proxy load balancer IP (empty to let the load balancer choose)", service.LoadBalancerIP)
	}

	service.NodePort = nodePort
	service.LoadBalancerIP = loadBalancerIP
}

func (g *InstallConfig) collectOpenfgaBackupsConfig(prompter prompt.Prompter) {
	log.Println("\n=== OpenFGA Database Backups (Optional) ===")

	hasBackups := prompter.Bool("Configure OpenFGA database backups", g.Config.Codesphere.OpenfgaBackups != nil && g.Config.Codesphere.OpenfgaBackups.Enabled)
	if !hasBackups {
		g.Config.Codesphere.OpenfgaBackups = nil
		return
	}

	if g.Config.Codesphere.OpenfgaBackups == nil {
		g.Config.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{}
	}

	ob := g.Config.Codesphere.OpenfgaBackups
	ob.Enabled = true

	ob.DestinationPath = g.collectString(prompter, "Backup destination (S3 URL, e.g. s3://backup-openfga)", ob.DestinationPath)
	ob.EndpointURL = g.collectString(prompter, "S3-compatible endpoint URL (e.g. https://storage.googleapis.com)", ob.EndpointURL)
	ob.Schedule = g.collectString(prompter, "Backup schedule (6-field cron, empty for chart default)", ob.Schedule)
	ob.RetentionPolicy = g.collectString(prompter, "Retention policy (e.g. 7d, empty for chart default)", ob.RetentionPolicy)

	accessKeyID := ""
	secretAccessKey := ""

	if g.Vault != nil {
		if s := g.Vault.GetSecret(files.SecretOpenfgaDbBackupAccessKeyID); s != nil && s.Fields != nil {
			accessKeyID = s.Fields.Password
		}

		if s := g.Vault.GetSecret(files.SecretOpenfgaDbBackupSecretAccessKey); s != nil && s.Fields != nil {
			secretAccessKey = s.Fields.Password
		}
	}

	accessKeyID = g.collectString(prompter, "S3 access key ID", accessKeyID)
	secretAccessKey = g.collectString(prompter, "S3 secret access key", secretAccessKey)

	if accessKeyID != "" || secretAccessKey != "" {
		if g.Vault == nil {
			g.Vault = &files.InstallVault{}
		}

		if accessKeyID != "" {
			g.Vault.SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupAccessKeyID, Fields: &files.SecretFields{Password: accessKeyID}})
		}

		if secretAccessKey != "" {
			g.Vault.SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupSecretAccessKey, Fields: &files.SecretFields{Password: secretAccessKey}})
		}
	}
}

func (g *InstallConfig) collectOpenBaoConfig(prompter prompt.Prompter) {
	log.Println("\n=== OpenBao Configuration (Optional) ===")

	hasOpenBao := prompter.Bool("Configure OpenBao integration", g.Config.Codesphere.OpenBao != nil && g.Config.Codesphere.OpenBao.URI != "")
	if !hasOpenBao {
		g.Config.Codesphere.OpenBao = nil
		return
	}

	if g.Config.Codesphere.OpenBao == nil {
		g.Config.Codesphere.OpenBao = &files.OpenBaoConfig{}
	}

	g.Config.Codesphere.OpenBao.URI = g.collectString(prompter, "OpenBao URI (e.g., https://openbao.example.com)", "")
	g.Config.Codesphere.OpenBao.Engine = g.collectString(prompter, "OpenBao engine name", "cs-secrets-engine")
	g.Config.Codesphere.OpenBao.User = g.collectString(prompter, "OpenBao username", "admin")

	openBaoPassword := g.collectString(prompter, "OpenBao password", "")
	if openBaoPassword != "" {
		if g.Vault == nil {
			g.Vault = &files.InstallVault{}
		}

		g.Vault.SetSecret(files.SecretEntry{Name: files.SecretOpenBaoPassword, Fields: &files.SecretFields{Password: openBaoPassword}})
	}
}
