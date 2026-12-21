// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"path/filepath"

	"github.com/codesphere-cloud/oms/internal/configtemplating"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/util"
)

// IsValidIP reports whether ip is a valid IPv4 or IPv6 address.
func IsValidIP(ip string) bool {
	return net.ParseIP(ip) != nil
}

// InstallConfigManager creates, loads, validates and writes the install config and its vault.
//
//mockery:generate: true
type InstallConfigManager interface {
	// Profile management
	ApplyProfile(profile string) error

	// Imports
	FetchFromAnsibleInventory(inventoryPath string) error

	// Configuration management
	LoadInstallConfigFromFile(configPath string) error
	LoadVaultFromFile(vaultPath string) error
	LoadVaultFromFileOrCreate(vaultPath string) error
	ValidateInstallConfig() []string
	ValidateVault() []string
	GetInstallConfig() *files.RootConfig
	GetVault() *files.InstallVault
	SetInstallConfig(config *files.RootConfig)
	SetVault(vault *files.InstallVault)
	GetSecretFilePath() string
	CollectInteractively(ctx context.Context) error

	// Output
	GenerateSecrets(sshKeyType secrets.SSHKeyType) error
	WriteInstallConfig(configPath string, withComments bool) error
	WriteVault(vaultPath string, withComments bool) error
	WriteUnencryptedVault(vaultPath string, withComments bool) error
}

// InstallConfig is the InstallConfigManager for an install config and its vault.
type InstallConfig struct {
	fileIO                 util.FileIO
	Config                 *files.RootConfig
	Vault                  *files.InstallVault
	vaultType              vault.Type
	vaultAgeKey            string
	pendingRegistryKey     *pendingRegistryKey
	profileWorkspaceDomain bool
}

// SetFileIO overrides the file I/O implementation (useful for testing).
func (g *InstallConfig) SetFileIO(fio util.FileIO) {
	g.fileIO = fio
}

// NewInstallConfigManager configures the vault backend from the user supplied vault type.
func NewInstallConfigManager(vaultType string, ageKey string) (InstallConfigManager, error) {
	t, err := vault.ParseType(vaultType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse vault type %s: %w", vaultType, err)
	}

	return newInstallConfigManager(t, ageKey)
}

// NewAutoInstallConfigManager reads and writes the vault in whatever format the file on disk
// already has, for bootstrap flows that accept plaintext or SOPS-encrypted vaults.
func NewAutoInstallConfigManager(ageKey string) (InstallConfigManager, error) {
	return newInstallConfigManager(vault.TypeAuto, ageKey)
}

func newInstallConfigManager(t vault.Type, ageKey string) (InstallConfigManager, error) {
	if err := vault.ValidateConfiguration(t, ageKey); err != nil {
		return nil, fmt.Errorf("failed to validate install config: %w", err)
	}

	config := files.NewRootConfig()

	return &InstallConfig{
		fileIO:      &util.FilesystemWriter{},
		Config:      &config,
		Vault:       &files.InstallVault{},
		vaultType:   t,
		vaultAgeKey: ageKey,
	}, nil
}

func (g *InstallConfig) vaultStore(path string, comments bool, t vault.Type) (vault.Vault, error) {
	vault, err := vault.New(t, vault.Options{Path: path, AgeKey: g.vaultAgeKey, WithComments: comments, FileIO: g.fileIO})
	if err != nil {
		return nil, fmt.Errorf("failed to read vault: %w", err)
	}

	return vault, nil
}

// LoadInstallConfigFromFile reads the install config at configPath, resolving its secret references from the vault.
func (g *InstallConfig) LoadInstallConfigFromFile(configPath string) error {
	data, err := g.fileIO.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", configPath, err)
	}

	store := vault.NewVaultTemplatingSecretStore(g.Vault)

	data, err = configtemplating.RenderInstallConfigTemplate(data, store)
	if err != nil {
		return fmt.Errorf("failed to render install config template: %w", err)
	}

	config := files.NewRootConfig()
	if err := config.Unmarshal(data); err != nil {
		return fmt.Errorf("failed to unmarshal %s: %w", configPath, err)
	}

	g.SetInstallConfig(&config)

	return nil
}

// LoadVaultFromFile loads vault content using the manager's configured backend.
func (g *InstallConfig) LoadVaultFromFile(vaultPath string) error {
	return g.loadVault(vaultPath, vault.Vault.Load)
}

// LoadVaultFromFileOrCreate is like LoadVaultFromFile, but yields an empty vault when no file
// exists yet.
func (g *InstallConfig) LoadVaultFromFileOrCreate(vaultPath string) error {
	return g.loadVault(vaultPath, vault.Vault.LoadOrCreate)
}

func (g *InstallConfig) loadVault(vaultPath string, load func(vault.Vault) (*files.InstallVault, error)) error {
	store, err := g.vaultStore(vaultPath, false, g.vaultType)
	if err != nil {
		return fmt.Errorf("failed to initialize vault backend: %w", err)
	}

	g.Vault, err = load(store)
	if err != nil {
		return fmt.Errorf("failed to load vault: %w", err)
	}

	return nil
}

// ValidateInstallConfig checks the install config and returns the problems found, if any.
func (g *InstallConfig) ValidateInstallConfig() []string {
	if g.Config == nil {
		return []string{"config not set, cannot validate"}
	}

	errors := []string{}

	if g.Config.Datacenter.ID == 0 {
		errors = append(errors, "datacenter ID is required")
	}

	if g.Config.Datacenter.Name == "" {
		errors = append(errors, "datacenter name is required")
	}

	err := g.Config.ValidateDataCenters()
	if err != nil {
		errors = append(errors, err.Error())
	}

	err = g.Config.Deployment.Validate()
	if err != nil {
		errors = append(errors, err.Error())
	}

	err = g.Config.Postgres.ValidateMigrationMode()
	if err != nil {
		errors = append(errors, err.Error())
	}

	errors = append(errors, validatePostgresDeployment(g.Config.Postgres, g.Config.InCluster())...)

	if !g.Config.InCluster() && len(g.Config.Ceph.Hosts) == 0 {
		errors = append(errors, "at least one Ceph host is required")
	}

	cephHosts := g.Config.Ceph.Hosts
	if g.Config.InCluster() {
		cephHosts = nil
	}

	for _, host := range cephHosts {
		if !IsValidIP(host.IPAddress) {
			errors = append(errors, fmt.Sprintf("invalid Ceph host IP: %s", host.IPAddress))
		}
	}

	if g.Config.Kubernetes.ManagedByCodesphere {
		if len(g.Config.Kubernetes.ControlPlanes) == 0 {
			errors = append(errors, "at least one K8s control plane node is required")
		}
	} else {
		if g.Config.Kubernetes.PodCIDR == "" {
			errors = append(errors, "pod CIDR is required for external Kubernetes")
		}

		if g.Config.Kubernetes.ServiceCIDR == "" {
			errors = append(errors, "service CIDR is required for external Kubernetes")
		}
	}

	if g.Config.Codesphere.Domain == "" {
		errors = append(errors, "Codesphere domain is required")
	}

	if err := g.Config.Codesphere.ValidatePublicIP(); err != nil {
		errors = append(errors, err.Error())
	}

	if err := g.Config.Codesphere.SSHWorkspaceProxy.ServiceConfig().Validate(); err != nil {
		errors = append(errors, err.Error())
	}

	if g.Config.Codesphere.OpenBao != nil {
		if g.Config.Codesphere.OpenBao.URI == "" {
			errors = append(errors, "OpenBao URI is required when OpenBao integration is enabled")
		}

		if _, err := url.ParseRequestURI(g.Config.Codesphere.OpenBao.URI); err != nil {
			errors = append(errors, "OpenBao URI must be a valid URL")
		}

		if g.Config.Codesphere.OpenBao.Engine == "" {
			errors = append(errors, "OpenBao engine name is required when OpenBao integration is enabled")
		}

		if g.Config.Codesphere.OpenBao.User == "" {
			errors = append(errors, "OpenBao username is required when OpenBao integration is enabled")
		}
	}

	if ob := g.Config.Codesphere.OpenfgaBackups; ob != nil && ob.Enabled {
		if ob.DestinationPath == "" {
			errors = append(errors, "openfga backups destinationPath is required when openfgaBackups is enabled")
		}

		if ob.EndpointURL == "" {
			errors = append(errors, "openfga backups endpointURL is required when openfgaBackups is enabled")
		}
	}

	if ci := g.Config.Codesphere.CertIssuer; ci != nil && ci.Acme != nil {
		acme := ci.Acme
		if acme.EABKeyID != "" && acme.CustomDomainsEABKeyID != "" && acme.EABKeyID == acme.CustomDomainsEABKeyID {
			errors = append(errors, "ACME EAB key ID and custom-domains EAB key ID must be different")
		}
	}

	errors = append(errors, validateOpenFga(g.Config.Codesphere.OpenFga)...)
	errors = append(errors, validatePooledInstances(g.Config.Codesphere)...)
	errors = append(errors, validateWorkspaceImageBuilds(g.Config)...)

	// OpenFGA's database is a CloudNativePG cluster; without the operator's CRDs ArgoCD cannot sync it.
	if pg := g.Config.Cluster.PgOperator; !g.Config.InCluster() && pg != nil && !pg.Enabled && !pg.ManagedExternally && g.Config.Codesphere.OpenFga.DeploysOpenFga() {
		errors = append(errors, "cluster.pgOperator.enabled must be true when this data center deploys OpenFGA (codesphere.openFga.deploy unset or true), unless cluster.pgOperator.managedExternally is true")
	}

	return errors
}

func validatePostgresDeployment(config files.PostgresConfig, inCluster bool) []string {
	if inCluster {
		err := config.ValidateForInClusterDeployment()
		if err != nil {
			return []string{err.Error()}
		}

		return nil
	}

	switch config.Mode {
	case "":
		return []string{"postgres mode is required (install, external or in-cluster)"}
	case "install":
		return validateInstalledPostgres(config)
	case "external":
		if config.ServerAddress == "" {
			return []string{"postgres server address is required when mode is 'external'"}
		}

		return nil
	case files.PostgresModeInCluster:
		return nil
	default:
		return []string{fmt.Sprintf("invalid postgres mode: %s (must be 'install', 'external' or 'in-cluster')", config.Mode)}
	}
}

func validateInstalledPostgres(config files.PostgresConfig) []string {
	var errors []string

	err := validatePostgresServerAddress(config)
	if err != nil {
		errors = append(errors, err.Error())
	}

	if config.Primary == nil {
		return append(errors, "postgres primary configuration is required when mode is 'install'")
	}

	if config.Primary.IP == "" {
		errors = append(errors, "postgres primary IP is required")
	}

	if config.Primary.Hostname == "" {
		errors = append(errors, "postgres primary hostname is required")
	}

	return errors
}

// validatePooledInstances rejects pool sizes in two places, as the old installer did.
func validatePooledInstances(config files.CodesphereConfig) []string {
	if config.DeployConfig.Images == nil {
		return nil
	}

	for _, plan := range config.Plans.HostingPlans {
		if plan.PooledInstances != nil && *plan.PooledInstances != 0 {
			return []string{"configuring .deployConfig AND .pooledInstances is ambiguous (remove the .pooledInstances config)"}
		}
	}

	return nil
}

func validateWorkspaceImageBuilds(config *files.RootConfig) []string {
	if config.Registry != nil && config.Registry.Server != "" {
		return nil
	}

	errors := []string{}

	for _, image := range workspaceAgentImages(config.Codesphere) {
		if image.Dockerfile != "" && image.ImageName == "" {
			errors = append(errors, fmt.Sprintf("workspace image Dockerfile %s requires registry.server to push the built image to", image.Dockerfile))
		}
	}

	return errors
}

func workspaceAgentImages(config files.CodesphereConfig) []files.ImageRef {
	images := []files.ImageRef{}
	if config.WorkspaceImages != nil && config.WorkspaceImages.Agent != nil {
		images = append(images, *config.WorkspaceImages.Agent)
	}

	if config.WorkspaceImages != nil && config.WorkspaceImages.AgentGpu != nil {
		images = append(images, *config.WorkspaceImages.AgentGpu)
	}

	for _, image := range config.DeployConfig.Images {
		for _, flavor := range image.Flavors {
			images = append(images, flavor.Image)
		}
	}

	return images
}

// validateOpenFga checks the codesphere.openFga block. A data center that does not deploy
// OpenFGA has nowhere to fall back to, so it must name the instance it uses; a data center that
// exposes one must say under which host.
func validateOpenFga(config *files.OpenFgaConfig) []string {
	if config == nil {
		return nil
	}

	errors := []string{}
	if !config.DeploysOpenFga() && config.APIURL == "" {
		errors = append(errors, "OpenFGA apiUrl is required when codesphere.openFga.deploy is false")
	}

	if config.APIURL != "" {
		if _, err := url.ParseRequestURI(config.APIURL); err != nil {
			errors = append(errors, "OpenFGA apiUrl must be a valid URL")
		}
	}

	if config.ExposesOpenFga() {
		if config.Expose.Host == "" {
			errors = append(errors, "OpenFGA expose host is required when codesphere.openFga.expose.enabled is true")
		}

		if !config.DeploysOpenFga() {
			errors = append(errors, "OpenFGA cannot be exposed by a data center that does not deploy it")
		}
	}

	return errors
}

func validatePostgresServerAddress(config files.PostgresConfig) error {
	if config.Mode != "install" {
		return nil
	}

	if config.ServerAddress == "" {
		return nil
	}

	return fmt.Errorf("postgres.serverAddress must not be set when postgres.mode is 'install'")
}

// ValidateVault checks that the vault contains all required secrets and returns the problems found, if any.
func (g *InstallConfig) ValidateVault() []string {
	if g.Vault == nil {
		return []string{"vault not set, cannot validate"}
	}

	errors := []string{}
	requiredSecrets := []string{files.SecretTokenPrivateKey, files.SecretTokenPublicKey, files.SecretCephSSHPrivateKey, files.SecretSelfSignedCaKeyPem, files.SecretDomainAuthPrivateKey, files.SecretDomainAuthPublicKey}
	foundSecrets := make(map[string]bool)

	for _, secret := range g.Vault.Secrets {
		foundSecrets[secret.Name] = true
	}

	for _, required := range requiredSecrets {
		if !foundSecrets[required] {
			errors = append(errors, fmt.Sprintf("required secret missing: %s", required))
		}
	}

	if g.Config.Codesphere.OpenBao != nil {
		if !foundSecrets[files.SecretOpenBaoPassword] {
			errors = append(errors, "required OpenBao secret missing: openBaoPassword")
		}
	}

	// check if for all given additional registries in the config, we also have entries for username and password in the vault
	for _, registry := range g.Config.AdditionalRegistries {
		for _, required := range []string{files.AdditionalRegistryUsernameSecret(registry.Name), files.AdditionalRegistryPasswordSecret(registry.Name)} {
			if !foundSecrets[required] {
				errors = append(errors, fmt.Sprintf("required secret for additional registry %s missing: %s", registry.Name, required))
			}
		}
	}

	return errors
}

// GetInstallConfig returns the managed install config.
func (g *InstallConfig) GetInstallConfig() *files.RootConfig {
	return g.Config
}

// GetVault returns the managed vault.
func (g *InstallConfig) GetVault() *files.InstallVault {
	return g.Vault
}

// SetInstallConfig replaces the managed config, so a caller can seed it from another source
// instead of a profile or a file.
func (g *InstallConfig) SetInstallConfig(config *files.RootConfig) {
	g.Config = config
	g.profileWorkspaceDomain = false
}

// SetVault replaces the managed vault, so a caller can seed it from another source instead of a
// file. GenerateSecrets then fills in whatever the seed is missing.
func (g *InstallConfig) SetVault(vault *files.InstallVault) {
	g.Vault = vault
}

// GetSecretFilePath returns the path of the vault file in the configured secrets directory.
func (g *InstallConfig) GetSecretFilePath() string {
	return filepath.Join(g.Config.Secrets.BaseDir, "prod.vault.yaml")
}

// WriteInstallConfig writes the install config to configPath, optionally with a header comment.
func (g *InstallConfig) WriteInstallConfig(configPath string, withComments bool) error {
	if g.Config == nil {
		return fmt.Errorf("no configuration provided - config is nil")
	}

	configYAML, err := g.Config.Marshal()
	if err != nil {
		return fmt.Errorf("failed to marshal config.yaml: %w", err)
	}

	if withComments {
		configYAML = AddConfigComments(configYAML)
	}

	if err := g.fileIO.CreateAndWrite(configPath, configYAML, "Configuration"); err != nil {
		return fmt.Errorf("failed to write config to %s: %w", configPath, err)
	}

	return nil
}

// WriteVault writes the vault using the manager's configured backend.
func (g *InstallConfig) WriteVault(vaultPath string, withComments bool) error {
	return g.writeVault(vaultPath, withComments, g.vaultType)
}

// WriteUnencryptedVault writes the vault as plaintext regardless of the configured vault type,
// for the bootstrap transfer copy that the jumpbox encrypts with its own age key.
func (g *InstallConfig) WriteUnencryptedVault(vaultPath string, withComments bool) error {
	return g.writeVault(vaultPath, withComments, vault.TypePlain)
}

func (g *InstallConfig) writeVault(vaultPath string, withComments bool, t vault.Type) error {
	store, err := g.vaultStore(vaultPath, withComments, t)
	if err != nil {
		return fmt.Errorf("failed to initialize vault backend: %w", err)
	}

	if g.pendingRegistryKey != nil {
		return g.writeVaultWithInstallationKey(store)
	}

	if err := store.Save(g.Vault); err != nil {
		return fmt.Errorf("failed to write vault: %w", err)
	}

	return nil
}

// AddConfigComments prepends the explanatory header comment to an install config YAML.
func AddConfigComments(yamlData []byte) []byte {
	header := `# Codesphere Installer Configuration
# Generated by OMS CLI
#
# This file contains the main configuration for installing Codesphere Private Cloud.
# Review and modify as needed before running the installer.
#
# For more information, see the installation documentation.

`

	return append([]byte(header), yamlData...)
}

// AddVaultComments prepends a header comment explaining how to encrypt the vault to a vault YAML.
func AddVaultComments(yamlData []byte) []byte {
	header := `# Codesphere Installer Secrets
# Generated by OMS CLI
#
# IMPORTANT: This file contains sensitive information!
#
# Before storing or transmitting this file:
# 1. Install SOPS and Age: brew install sops age
# 2. Generate an Age keypair: age-keygen -o age_key.txt
# 3. Encrypt this file:
#    age-keygen -y age_key.txt  # Get public key
#    sops --encrypt --age <PUBLIC_KEY> --in-place prod.vault.yaml
#
# Keep the Age private key (age_key.txt) extremely secure!
#
# To edit the encrypted file later:
#    export SOPS_AGE_KEY_FILE=/path/to/age_key.txt
#    sops prod.vault.yaml

`

	return append([]byte(header), yamlData...)
}

// ApplyProfile applies the common properties and the given profile (dev, prod or minimal) to the install config.
func (g *InstallConfig) ApplyProfile(profile string) error {
	g.applyCommonProperties()

	switch profile {
	case ProfileDev, ProfileDevelopment:
		return g.applyProfileDev()
	case ProfileProd, ProfileProduction:
		return g.applyProfileProd()

	case ProfileMinimal:
		return g.applyProfileMinimal()
	}

	return fmt.Errorf("unknown profile: %s, available profiles: dev, prod, minimal", profile)
}
