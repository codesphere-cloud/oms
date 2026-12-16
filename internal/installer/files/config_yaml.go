// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package files

import (
	"cmp"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"
)

// InstallVault holds the named secrets used during installation.
type InstallVault struct {
	Secrets []SecretEntry `yaml:"secrets"`
}

// Marshal serializes the installation secrets as YAML.
func (v *InstallVault) Marshal() ([]byte, error) {
	data, err := yaml.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal install vault: %w", err)
	}

	return data, nil
}

// GetSecret returns the entry with the given name, or nil if not found.
func (v *InstallVault) GetSecret(name string) *SecretEntry {
	for i := range v.Secrets {
		if v.Secrets[i].Name == name {
			return &v.Secrets[i]
		}
	}

	return nil
}

// Password returns the password field of a vault entry, when present.
func (v *InstallVault) Password(name string) string {
	if secret := v.GetSecret(name); secret != nil && secret.Fields != nil {
		return secret.Fields.Password
	}

	return ""
}

// SetSecret adds or updates a secret entry in the vault.
func (v *InstallVault) SetSecret(entry SecretEntry) {
	for i, s := range v.Secrets {
		if s.Name == entry.Name {
			v.Secrets[i] = entry
			return
		}
	}

	v.Secrets = append(v.Secrets, entry)
}

// RemoveSecret deletes the entry with the given name and reports whether one was removed.
func (v *InstallVault) RemoveSecret(name string) bool {
	before := len(v.Secrets)
	v.Secrets = slices.DeleteFunc(v.Secrets, func(s SecretEntry) bool {
		return s.Name == name
	})

	return len(v.Secrets) != before
}

// Clone returns a deep copy of the vault, so callers can derive a new vault without
// aliasing the original's secret entries. A nil vault clones to nil, so a caller can pass
// on a vault that was never loaded instead of guarding every call site.
func (v *InstallVault) Clone() *InstallVault {
	if v == nil {
		return nil
	}

	clone := &InstallVault{Secrets: make([]SecretEntry, 0, len(v.Secrets))}
	for _, entry := range v.Secrets {
		copied := SecretEntry{Name: entry.Name}
		if entry.File != nil {
			file := *entry.File
			copied.File = &file
		}

		if entry.Fields != nil {
			fields := *entry.Fields
			copied.Fields = &fields
		}

		clone.Secrets = append(clone.Secrets, copied)
	}

	return clone
}

// Unmarshal loads installation secrets from YAML.
func (v *InstallVault) Unmarshal(data []byte) error {
	if err := yaml.Unmarshal(data, v); err != nil {
		return fmt.Errorf("unmarshal install vault: %w", err)
	}

	return nil
}

// SecretEntry stores a named secret as a file or a set of credentials.
type SecretEntry struct {
	Name   string        `yaml:"name"`
	File   *SecretFile   `yaml:"file,omitempty"`
	Fields *SecretFields `yaml:"fields,omitempty"`
}

// SecretFile holds a secret file's name and contents.
type SecretFile struct {
	Name    string `yaml:"name"`
	Content string `yaml:"content"`
}

// SecretFields holds a password and an optional username.
type SecretFields struct {
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password"`
}

// RootConfig represents the relevant parts of the configuration file
type RootConfig struct {
	Deployment             *DeploymentConfig             `yaml:"deployment,omitempty"`
	Datacenter             DatacenterConfig              `yaml:"dataCenter"`
	DataCenters            []DatacenterConfig            `yaml:"dataCenters,omitempty"`
	DefaultDataCenterID    int                           `yaml:"defaultDataCenterId,omitempty"`
	Secrets                SecretsConfig                 `yaml:"secrets"`
	Registry               *RegistryConfig               `yaml:"registry,omitempty"`
	AdditionalRegistries   []AdditionalRegistryConfig    `yaml:"additionalRegistries,omitempty"`
	Postgres               PostgresConfig                `yaml:"postgres"`
	Ceph                   CephConfig                    `yaml:"ceph"`
	Kubernetes             KubernetesConfig              `yaml:"kubernetes"`
	Cluster                ClusterConfig                 `yaml:"cluster"`
	Codesphere             CodesphereConfig              `yaml:"codesphere"`
	PcApps                 ChartValues                   `yaml:"pcApps,omitempty"`
	CsApps                 ChartValues                   `yaml:"csApps,omitempty"`
	ManagedServiceBackends *ManagedServiceBackendsConfig `yaml:"managedServiceBackends,omitempty"`
	Operations             *OperationsConfig             `yaml:"operations,omitempty"`
}

// OperationsConfig selects the installer package and steps to skip.
type OperationsConfig struct {
	Codesphere CodespherePackageConfig `yaml:"codesphere,omitempty"`
	Skip       []string                `yaml:"skip"`
}

// CodespherePackageConfig selects an installer version and optionally a build hash.
// YAML also accepts the legacy scalar form, e.g. codesphere: 1.111.0.
type CodespherePackageConfig struct {
	Version string `yaml:"version"`
	Hash    string `yaml:"hash,omitempty"`
}

// UnmarshalYAML accepts a legacy version string or an explicit version/hash object.
func (c *CodespherePackageConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		*c = CodespherePackageConfig{Version: node.Value}
		return nil
	}

	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("operations.codesphere must be a version string or an object with version and optional hash")
	}

	type packageConfig CodespherePackageConfig

	var decoded packageConfig
	if err := node.Decode(&decoded); err != nil {
		return fmt.Errorf("decode operations.codesphere: %w", err)
	}

	*c = CodespherePackageConfig(decoded)

	return nil
}

// FormatVersionForPortal expands plain releases to the portal tag format and preserves branch names.
func (c CodespherePackageConfig) FormatVersionForPortal() string {
	release := "v" + strings.TrimPrefix(c.Version, "v")
	if semver.IsValid(release) {
		version := "codesphere-" + release
		log.Printf("Using portal version %q for Codesphere version %q", version, c.Version)

		return version
	}

	return c.Version
}

// SetCodespherePackage updates the package selection without replacing operation skip steps.
func (c *RootConfig) SetCodespherePackage(version, hash string) {
	if c.Operations == nil {
		c.Operations = &OperationsConfig{}
	}

	c.Operations.Codesphere = CodespherePackageConfig{Version: version, Hash: hash}
}

// CodespherePackageVersion returns the portal version selected by operations.codesphere.
// Plain release versions are expanded to the portal's codesphere-v tag format.
func (c *RootConfig) CodespherePackageVersion() (string, error) {
	if c.Operations == nil || c.Operations.Codesphere.Version == "" {
		return "", fmt.Errorf("operations.codesphere is required when no package is specified")
	}

	return c.Operations.Codesphere.FormatVersionForPortal(), nil
}

// AllDataCenters returns .dataCenters, or only .dataCenter when .dataCenters is empty.
func (c *RootConfig) AllDataCenters() []DatacenterConfig {
	if len(c.DataCenters) == 0 {
		return []DatacenterConfig{c.Datacenter}
	}

	return c.DataCenters
}

// ValidateDataCenters checks that the data centers have unique ids, include .dataCenter unchanged
// and include .defaultDataCenterId if it is set.
func (c *RootConfig) ValidateDataCenters() error {
	byID, err := dataCentersByID(c.AllDataCenters())
	if err != nil {
		return err
	}

	ids := slices.Sorted(maps.Keys(byID))

	target, ok := byID[c.Datacenter.ID]
	if !ok {
		return fmt.Errorf(".dataCenters (ids: %v) is missing .dataCenter (id %d)", ids, c.Datacenter.ID)
	}

	if target != c.Datacenter {
		return fmt.Errorf(
			"the .dataCenters entry with id %d differs from .dataCenter: %+v vs %+v",
			c.Datacenter.ID,
			target,
			c.Datacenter,
		)
	}

	if c.DefaultDataCenterID == 0 {
		return nil
	}

	if _, ok := byID[c.DefaultDataCenterID]; !ok {
		return fmt.Errorf(
			".defaultDataCenterId %d is not one of the configured data centers (ids: %v)",
			c.DefaultDataCenterID,
			ids,
		)
	}

	return nil
}

// StandaloneRgwDeployed reports whether the install deploys the standalone rgw in Kubernetes: the
// config has Ceph hosts and sets cluster.rgw without disabling it. An unset Enabled is enabled.
func (c RootConfig) StandaloneRgwDeployed() bool {
	rgw := c.Cluster.Rgw

	return len(c.Ceph.Hosts) > 0 && rgw != nil && (rgw.Enabled == nil || *rgw.Enabled)
}

// ValidateCephEncryption checks ceph.encryption and the settings a strict install depends on.
func (c RootConfig) ValidateCephEncryption() error {
	mode := c.Ceph.Encryption
	if mode == "" || mode == CephEncryptionNone {
		return nil
	}

	if mode != CephEncryptionStrict {
		return fmt.Errorf("unknown ceph.encryption %q, must be %q or %q", mode, CephEncryptionNone, CephEncryptionStrict)
	}

	if c.InCluster() {
		return fmt.Errorf("ceph.encryption %q is not supported with deployment.mode %q", mode, DeploymentInCluster)
	}

	// Without the standalone rgw, rgw-load-balancer sends S3 to the rgw on the Ceph hosts over
	// plain HTTP, which strict can't encrypt.
	if !c.StandaloneRgwDeployed() {
		return fmt.Errorf("ceph.encryption %q requires the standalone rgw in Kubernetes: set ceph.hosts and cluster.rgw, and leave cluster.rgw.enabled unset or true", mode)
	}

	return nil
}

func dataCentersByID(dataCenters []DatacenterConfig) (map[int]DatacenterConfig, error) {
	byID := make(map[int]DatacenterConfig, len(dataCenters))
	for _, dc := range dataCenters {
		// 0 means an unset .defaultDataCenterId, so no data center may have it.
		if dc.ID < 1 {
			return nil, fmt.Errorf("data center %q has id %d, ids start at 1", dc.Name, dc.ID)
		}

		if _, ok := byID[dc.ID]; ok {
			return nil, fmt.Errorf("duplicate data center id %d in .dataCenters", dc.ID)
		}

		byID[dc.ID] = dc
	}

	return byID, nil
}

// DatacenterConfig describes one data center. RootConfig.Datacenter is the data center an installer
// run installs; RootConfig.DataCenters lists every data center of the installation, which the
// installer needs to render the platform's data center picker. Both are the same in a
// single-data-center installation, where DataCenters may be left empty: the installer then defaults
// it to the local data center. DefaultDataCenterID likewise defaults to Datacenter.ID.
type DatacenterConfig struct {
	ID          int    `yaml:"id"`
	Name        string `yaml:"name"`
	City        string `yaml:"city"`
	CountryCode string `yaml:"countryCode"`
}

// SecretsConfig locates the directory containing installation secrets.
type SecretsConfig struct {
	BaseDir string `yaml:"baseDir"`
}

// RegistryPullSecretName is the registry pull secret OMS creates for ArgoCD and cluster-config
// creates in the Codesphere namespaces.
const RegistryPullSecretName = "docker-regcred"

// RegistryConfig controls where the installer loads and mirrors container images.
type RegistryConfig struct {
	Server              string `yaml:"server"`
	ReplaceImagesInBom  bool   `yaml:"replaceImagesInBom"`
	LoadContainerImages bool   `yaml:"loadContainerImages"`
}

// CodesphereRegistryName identifies the registry used to pull Codesphere prerequisite charts.
const CodesphereRegistryName = "codesphere"

// AdditionalRegistryConfig is a named registry the installation logs in to, independent of
// RegistryConfig, which describes the registry the installation's images are served from. Its
// credentials are kept in the vault under AdditionalRegistryUsernameSecret and
// AdditionalRegistryPasswordSecret.
type AdditionalRegistryConfig struct {
	Name     string `yaml:"name"`
	Registry string `yaml:"registry"`
}

// Credentials reads this registry's username and password from the install vault.
func (r AdditionalRegistryConfig) Credentials(vault *InstallVault) (string, string, error) {
	if vault == nil {
		return "", "", fmt.Errorf("vault is required for additional registry %s", r.Name)
	}

	username := vault.GetSecret(AdditionalRegistryUsernameSecret(r.Name))
	if username == nil || username.Fields == nil || username.Fields.Password == "" {
		return "", "", fmt.Errorf("username of additional registry %s is required", r.Name)
	}

	password := vault.GetSecret(AdditionalRegistryPasswordSecret(r.Name))
	if password == nil || password.Fields == nil || password.Fields.Password == "" {
		return "", "", fmt.Errorf("password of additional registry %s is required", r.Name)
	}

	return username.Fields.Password, password.Fields.Password, nil
}

// SetAdditionalRegistry adds the registry or replaces the one with the same name.
func (c *RootConfig) SetAdditionalRegistry(registry AdditionalRegistryConfig) {
	for i, existing := range c.AdditionalRegistries {
		if existing.Name == registry.Name {
			c.AdditionalRegistries[i] = registry
			return
		}
	}

	c.AdditionalRegistries = append(c.AdditionalRegistries, registry)
}

// WorkspaceImage is the name, without tag, that a flavor built from a Dockerfile is pushed under.
func (r RegistryConfig) WorkspaceImage(imageKey, flavorKey string) string {
	return fmt.Sprintf("%s/%s-%s", strings.TrimRight(r.Server, "/"), imageKey, flavorKey)
}

// PostgresPort is the port the Postgres installed by OMS listens on.
const PostgresPort = 5432

// PostgreSQL provisioning and migration modes for CloudNativePG installations.
const (
	PostgresModeInCluster  = "in-cluster"
	MigrationModeExposed   = "exposed"
	MigrationModeInCluster = "in-cluster"
)

// K8sManagedPostgresConfig overrides the CNPG cluster defaults.
type K8sManagedPostgresConfig struct {
	Version             string            `yaml:"version,omitempty"`
	Instances           int               `yaml:"instances,omitempty"`
	StorageSize         string            `yaml:"storageSize,omitempty"`
	Requests            map[string]string `yaml:"requests,omitempty"`
	Limits              map[string]string `yaml:"limits,omitempty"`
	SynchronousReplicas *int              `yaml:"synchronousReplicas,omitempty"`
	PodAntiAffinityType string            `yaml:"podAntiAffinityType,omitempty"`
	StorageClass        string            `yaml:"storageClass,omitempty"`
}

// PostgresConfig describes the installation's PostgreSQL topology.
type PostgresConfig struct {
	UseSSL           *bool                     `yaml:"useSsl,omitempty"`
	K8sManagedConfig *K8sManagedPostgresConfig `yaml:"k8sManagedConfig,omitempty"`
	MigrationMode    string                    `yaml:"migrationMode,omitempty"`
	RolesPrefix      string                    `yaml:"rolesPrefix,omitempty"`
	Mode             string                    `yaml:"mode,omitempty"`
	CACertPem        string                    `yaml:"caCertPem,omitempty"`
	Primary          *PostgresPrimaryConfig    `yaml:"primary,omitempty"`
	Replica          *PostgresReplicaConfig    `yaml:"replica,omitempty"`
	ServerAddress    string                    `yaml:"serverAddress,omitempty"`
	AltName          string                    `yaml:"altName,omitempty"`
	Port             int                       `yaml:"port,omitempty"`
	Database         string                    `yaml:"database,omitempty"`
}

// ValidateForInClusterDeployment checks the database selection for a Kubernetes-only install.
func (pg PostgresConfig) ValidateForInClusterDeployment() error {
	switch pg.Mode {
	case "", PostgresModeInCluster:
		return nil
	case "external":
		if pg.ServerAddress == "" {
			return fmt.Errorf("postgres server address is required when mode is 'external'")
		}

		return nil
	default:
		return fmt.Errorf("deployment.mode in-cluster requires postgres.mode in-cluster or external, got %q", pg.Mode)
	}
}

// ValidateMigrationMode checks that the migration selection applies to this database.
func (pg PostgresConfig) ValidateMigrationMode() error {
	switch pg.MigrationMode {
	case "":
		return nil
	case MigrationModeExposed, MigrationModeInCluster:
		if pg.Mode != PostgresModeInCluster {
			return fmt.Errorf("postgres.migrationMode requires postgres.mode in-cluster")
		}

		return nil
	default:
		return fmt.Errorf("unknown postgres.migrationMode %q (use exposed or in-cluster)", pg.MigrationMode)
	}
}

// PostgresPrimaryConfig configures the primary PostgreSQL host.
type PostgresPrimaryConfig struct {
	SSLConfig SSLConfig `yaml:"sslConfig"`
	IP        string    `yaml:"ip"`
	Hostname  string    `yaml:"hostname"`
}

// PostgresReplicaConfig configures a PostgreSQL replica.
type PostgresReplicaConfig struct {
	IP        string    `yaml:"ip"`
	Name      string    `yaml:"name"`
	SSLConfig SSLConfig `yaml:"sslConfig"`
}

// SSLConfig supplies the PEM certificate used to verify the server.
type SSLConfig struct {
	ServerCertPem string `yaml:"serverCertPem"`
}

// CephConfig describes the hosts and storage devices in a Ceph cluster.
type CephConfig struct {
	CsiKubeletDir string     `yaml:"csiKubeletDir,omitempty"`
	CephAdmSSHKey CephSSHKey `yaml:"cephAdmSshKey"`
	// SSHUser is the account cephadm uses to log in to the Ceph hosts. Empty means root.
	// A non-root account needs passwordless sudo and ceph.cephAdmSshKey.publicKey in its
	// authorized_keys on every Ceph host, for installations where root SSH logins are forbidden.
	SSHUser     string                `yaml:"sshUser,omitempty"`
	NodesSubnet string                `yaml:"nodesSubnet"`
	Hosts       []CephHost            `yaml:"hosts"`
	OSDs        []CephOSD             `yaml:"osds"`
	Volumes     map[string]CephVolume `yaml:"volumes,omitempty"`
	// Encryption is the storage encryption mode. Empty means CephEncryptionNone. The TS installer
	// reads the same key (toCephConfig in codesphere-monorepo
	// packages/script-lib/src/ts/private-cloud/ceph.ts).
	Encryption CephEncryption `yaml:"encryption,omitempty"`
}

// CephEncryption selects how Ceph storage traffic and data are protected.
type CephEncryption string

// Supported storage encryption modes.
const (
	// CephEncryptionNone keeps the default storage setup.
	CephEncryptionNone CephEncryption = "none"
	// CephEncryptionStrict asks for encryption in transit and at rest on every storage path.
	CephEncryptionStrict CephEncryption = "strict"
)

// CephVolume is a CephFS volume for workspace storage, named by its key in CephConfig.Volumes.
type CephVolume struct {
	MDS CephMDS `yaml:"mds"`
}

// CephMDS sets how many metadata servers a CephFS volume runs and how many of them are active.
type CephMDS struct {
	Active int `yaml:"active"`
}

// CephSSHKey holds the public key for SSH access to Ceph hosts.
type CephSSHKey struct {
	PublicKey string `yaml:"publicKey"`
}

// CephHost identifies a Ceph host and its role.
type CephHost struct {
	Hostname  string `yaml:"hostname"`
	IPAddress string `yaml:"ipAddress"`
	IsMaster  bool   `yaml:"isMaster"`
}

// CephOSD selects hosts and devices for a Ceph OSD specification.
type CephOSD struct {
	SpecID      string          `yaml:"specId"`
	Placement   CephPlacement   `yaml:"placement"`
	DataDevices CephDataDevices `yaml:"dataDevices"`
	DBDevices   CephDBDevices   `yaml:"dbDevices"`
}

// CephPlacement matches hosts for OSD placement.
type CephPlacement struct {
	HostPattern string `yaml:"host_pattern"`
}

// CephDataDevices selects disks for OSD data.
type CephDataDevices struct {
	Size  string `yaml:"size"`
	Limit int    `yaml:"limit,omitempty"`
}

// CephDBDevices selects disks for OSD metadata.
type CephDBDevices struct {
	Size  string `yaml:"size"`
	Limit int    `yaml:"limit,omitempty"`
}

// Default Kubernetes pod and service CIDRs.
const (
	DefaultKubernetesPodCIDR     = "100.96.0.0/11"
	DefaultKubernetesServiceCIDR = "100.64.0.0/13"
)

// WorkspacesNamespace is the namespace workspaces run in.
const WorkspacesNamespace = "workspaces"

// KubernetesConfig describes cluster ownership, node roles and network settings.
type KubernetesConfig struct {
	ManagedByCodesphere bool      `yaml:"managedByCodesphere"`
	APIServerHost       string    `yaml:"apiServerHost,omitempty"`
	ControlPlanes       []K8sNode `yaml:"controlPlanes,omitempty"`
	Workers             []K8sNode `yaml:"workers,omitempty"`
	MaxPods             *int32    `yaml:"maxPods,omitempty"`
	PodCIDR             string    `yaml:"podCidr,omitempty"`
	ServiceCIDR         string    `yaml:"serviceCidr,omitempty"`

	// Internal flag
	NeedsKubeConfig bool `yaml:"-"`
}

// CIDRs returns the cluster CIDRs, falling back to the defaults on a Codesphere-managed cluster.
func (k KubernetesConfig) CIDRs() (pod, service string) {
	if !k.ManagedByCodesphere {
		return k.PodCIDR, k.ServiceCIDR
	}

	return cmp.Or(k.PodCIDR, DefaultKubernetesPodCIDR), cmp.Or(k.ServiceCIDR, DefaultKubernetesServiceCIDR)
}

// K8sNode identifies a Kubernetes host by IP address.
type K8sNode struct {
	IPAddress string `yaml:"ipAddress"`
}

// ClusterConfig configures the services installed alongside Codesphere.
type ClusterConfig struct {
	ClusterConfig       *ChartOverrideConfig       `yaml:"clusterConfig,omitempty"`
	Certificates        ClusterCertificates        `yaml:"certificates"`
	CertManager         *CertManagerConfig         `yaml:"certManager,omitempty"`
	TrustManager        *TrustManagerConfig        `yaml:"trustManager,omitempty"`
	Monitoring          *MonitoringConfig          `yaml:"monitoring,omitempty"`
	Gateway             GatewayConfig              `yaml:"gateway"`
	PublicGateway       GatewayConfig              `yaml:"publicGateway"`
	MetalLB             *MetalLBConfig             `yaml:"metallb,omitempty"`
	RookExternalCluster *RookExternalClusterConfig `yaml:"rookExternalCluster,omitempty"`
	PgOperator          *PgOperatorConfig          `yaml:"pgOperator,omitempty"`
	// Deprecated: use ManagedServiceBackendsConfig.BarmanCloudPlugin. The PC installer never
	// read this key; Unmarshal moves it to managedServiceBackends.barmanCloudPlugin.
	LegacyBarmanCloudPlugin *BarmanCloudPluginConfig `yaml:"BarmanCloudPluginConfig,omitempty"`
	Rgw                     *RgwConfig               `yaml:"rgw,omitempty"`
	RgwLoadBalancer         *RgwLoadBalancerConfig   `yaml:"rgwLoadBalancer,omitempty"`
	Kyverno                 *KyvernoConfig           `yaml:"kyverno,omitempty"`
}

// ClusterCertificates configures certificates for cluster services.
type ClusterCertificates struct {
	CA       CAConfig      `yaml:"ca"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// CAConfig specifies the cluster certificate authority settings.
type CAConfig struct {
	Algorithm   string `yaml:"algorithm"`
	KeySizeBits int    `yaml:"keySizeBits"`
	CertPem     string `yaml:"certPem"`
}

// ACMEConfig configures the ACME account and certificate challenges.
type ACMEConfig struct {
	Name                 string     `yaml:"name,omitempty"`
	Email                string     `yaml:"email,omitempty"`
	Server               string     `yaml:"server,omitempty"`
	PrivateKeySecretName string     `yaml:"-"`
	Solver               ACMESolver `yaml:"-"`

	EABKeyID              string `yaml:"eabKeyId,omitempty"`
	CustomDomainsEABKeyID string `yaml:"customDomainsEabKeyId,omitempty"`
}

// ACMESolver selects how to prove control of a domain.
type ACMESolver struct {
	DNS01 *ACMEDNS01Solver `yaml:"dns01,omitempty"`
}

// ACMEDNS01Solver configures DNS validation for ACME challenges.
type ACMEDNS01Solver struct {
	Provider string         `yaml:"provider"`
	Config   map[string]any `yaml:"config,omitempty"`

	Secrets map[string]string `yaml:"-"`
}

// GatewayConfig configures a cluster gateway.
type GatewayConfig struct {
	GatewayAPI  *GatewayAPIConfig `yaml:"gatewayApi,omitempty"`
	ServiceType string            `yaml:"serviceType"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
	IPAddresses []string          `yaml:"ipAddresses,omitempty"`
	Override    ChartOverride     `yaml:"override,omitempty"`
}

// GatewayAPIConfig switches the gateway to the Gateway API. Use defaults to true when Enabled is set.
type GatewayAPIConfig struct {
	Enabled bool  `yaml:"enabled"`
	Use     *bool `yaml:"use,omitempty"`
}

// ChartOverrideConfig preserves Helm values supplied through legacy component settings.
type ChartOverrideConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// CertManagerConfig overrides the cert-manager chart values.
type CertManagerConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// TrustManagerConfig overrides the trust-manager chart values.
type TrustManagerConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// RookExternalClusterConfig configures the connection to an external Ceph cluster.
type RookExternalClusterConfig struct {
	Enabled bool `yaml:"enabled"`
}

// PgOperatorConfig overrides the PostgreSQL operator chart values.
type PgOperatorConfig struct {
	Enabled bool `yaml:"enabled"`
	// ManagedExternally marks a disabled operator as installed by something other than the
	// PC installer, such as bootstrap-local, so its CRDs exist even though Enabled is false.
	ManagedExternally bool          `yaml:"managedExternally,omitempty"`
	Override          ChartOverride `yaml:"override,omitempty"`
}

// BarmanCloudPluginConfig configures the Barman plugin for PostgreSQL backups.
type BarmanCloudPluginConfig struct {
	Enabled  bool          `yaml:"enabled"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// RgwConfig is the opt-in standalone rgw, deployed only when set. An unset Enabled is enabled.
type RgwConfig struct {
	Enabled  *bool         `yaml:"enabled,omitempty"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// RgwLoadBalancerConfig is the rgw load balancer, deployed with ceph. An unset Enabled is enabled.
type RgwLoadBalancerConfig struct {
	Enabled  *bool         `yaml:"enabled,omitempty"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// KyvernoConfig controls policy enforcement through Kyverno.
type KyvernoConfig struct {
	Enabled bool `yaml:"enabled"`
}

// MetalLBConfig configures load balancer address pools and advertisements.
type MetalLBConfig struct {
	Enabled bool             `yaml:"enabled"`
	Pools   []MetalLBPoolDef `yaml:"pools"`
	L2      []MetalLBL2      `yaml:"l2,omitempty"`
	BGP     []MetalLBBGP     `yaml:"bgp,omitempty"`
}

// MetalLBPoolDef defines an address pool for MetalLB.
type MetalLBPoolDef struct {
	Name        string   `yaml:"name"`
	IPAddresses []string `yaml:"ipAddresses"`
}

// MetalLBL2 selects pools for layer 2 advertisement.
type MetalLBL2 struct {
	Name          string              `yaml:"name"`
	Pools         []string            `yaml:"pools"`
	NodeSelectors []map[string]string `yaml:"nodeSelectors,omitempty"`
}

// MetalLBBGP associates address pools and nodes with a BGP peer.
type MetalLBBGP struct {
	Name          string              `yaml:"name"`
	Pools         []string            `yaml:"pools"`
	Config        MetalLBBGPConfig    `yaml:"config"`
	NodeSelectors []map[string]string `yaml:"nodeSelectors,omitempty"`
}

// MetalLBBGPConfig specifies local and peer BGP settings.
type MetalLBBGPConfig struct {
	MyASN       int    `yaml:"myASN"`
	PeerASN     int    `yaml:"peerASN"`
	PeerAddress string `yaml:"peerAddress"`
	BFDProfile  string `yaml:"bfdProfile,omitempty"`
}

// WorkspacePVCStorageFlag stores workspaces on PVCs instead of CephFS.
const WorkspacePVCStorageFlag = "workspace-pvc-storage"

// CodesphereConfig configures the Codesphere installation and workspace services.
type CodesphereConfig struct {
	MaintenanceMode            *bool                    `yaml:"maintenanceMode,omitempty"`
	Domain                     string                   `yaml:"domain"`
	WorkspaceHostingBaseDomain string                   `yaml:"workspaceHostingBaseDomain"`
	PublicIP                   string                   `yaml:"publicIp"`
	Branding                   *BrandingConfig          `yaml:"branding,omitempty"`
	CertIssuer                 *CertIssuerConfig        `yaml:"certIssuer,omitempty"`
	CustomCertificate          *CustomCertificate       `yaml:"customCertificate,omitempty"`
	SSHWorkspaceProxy          *SSHWorkspaceProxyConfig `yaml:"sshWorkspaceProxy,omitempty"`
	VPNLeftPeerID              string                   `yaml:"vpnLeftPeerId,omitempty"`
	CustomDomains              CustomDomainsConfig      `yaml:"customDomains"`
	DNSServers                 []string                 `yaml:"dnsServers"`
	// Deprecated: use Internal.
	Experiments                   []string               `yaml:"experiments,omitempty"`
	Internal                      []string               `yaml:"internal"`
	Preview                       map[string]bool        `yaml:"preview"`
	Features                      map[string]bool        `yaml:"features"`
	ClusterAdminEmail             string                 `yaml:"clusterAdminEmail,omitempty"`
	ReleaseName                   string                 `yaml:"releaseName,omitempty"`
	ExtraCAPem                    string                 `yaml:"extraCaPem,omitempty"`
	ExtraWorkspaceEnvVars         map[string]string      `yaml:"extraWorkspaceEnvVars,omitempty"`
	ExtraWorkspaceFiles           []ExtraWorkspaceFile   `yaml:"extraWorkspaceFiles,omitempty"`
	WorkspaceImages               *WorkspaceImagesConfig `yaml:"workspaceImages,omitempty"`
	DeployConfig                  DeployConfig           `yaml:"deployConfig"`
	PrePullImages                 *bool                  `yaml:"prePullImages,omitempty"`
	IPService                     *IPServiceConfig       `yaml:"ipService,omitempty"`
	Plans                         PlansConfig            `yaml:"plans"`
	SignUp                        *SignUpConfig          `yaml:"signUp,omitempty"`
	Email                         *EmailConfig           `yaml:"email,omitempty"`
	UnderprovisionFactors         *UnderprovisionFactors `yaml:"underprovisionFactors,omitempty"`
	GitProviders                  *GitProvidersConfig    `yaml:"gitProviders,omitempty"`
	OAuth                         *OAuthProvidersConfig  `yaml:"oauth,omitempty"`
	ManagedServices               []ManagedServiceConfig `yaml:"managedServices,omitempty"`
	ManagedServiceWorkspacePlanID *int                   `yaml:"managedServiceWorkspacePlanId,omitempty"`
	OpenBao                       *OpenBaoConfig         `yaml:"openBao,omitempty"`
	OpenfgaBackups                *OpenfgaBackupsConfig  `yaml:"openfgaBackups,omitempty"`
	OpenFga                       *OpenFgaConfig         `yaml:"openFga,omitempty"`
	SkipDatabaseSetup             bool                   `yaml:"skipDatabaseSetup,omitempty"`
	Migration                     *MigrationConfig       `yaml:"migration,omitempty"`
	TelemetryExport               *TelemetryExport       `yaml:"telemetryExport,omitempty"`
	Override                      ChartOverride          `yaml:"override,omitempty"`
}

// BrandingConfig customizes how the Codesphere UI presents the installation.
type BrandingConfig struct {
	Desc        string `yaml:"desc,omitempty"`
	DocsURL     string `yaml:"docsUrl,omitempty"`
	FaviconHref string `yaml:"faviconHref,omitempty"`
	Title       string `yaml:"title,omitempty"`
	TosURL      string `yaml:"tosUrl,omitempty"`
}

// CustomCertificate is a PEM certificate and key served instead of an issued one.
type CustomCertificate struct {
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
}

// SSHWorkspaceProxyConfig configures the SSH proxy into workspaces.
type SSHWorkspaceProxyConfig struct {
	// BaseDomain defaults to the Codesphere domain in the chart.
	BaseDomain string `yaml:"baseDomain,omitempty"`
	// Service configures the Kubernetes service exposing the proxy. The install turns it into
	// the ssh-workspace-proxy pc-applications values (see pcapps.SSHWorkspaceProxyPcAppsValues).
	Service *SSHWorkspaceProxyServiceConfig `yaml:"service,omitempty"`
}

// SSHWorkspaceProxyServiceConfig configures the Kubernetes service of the SSH workspace proxy.
type SSHWorkspaceProxyServiceConfig struct {
	// Type is the Kubernetes service type. Defaults to LoadBalancer.
	Type string `yaml:"type,omitempty"`
	// NodePort is the node port SSH is served on. Defaults to 30022. Only used for NodePort.
	NodePort int `yaml:"nodePort,omitempty"`
	// LoadBalancerIP requests a fixed IP for a LoadBalancer service. Unset by default.
	LoadBalancerIP string `yaml:"loadBalancerIP,omitempty"`
	// Annotations are added to the service, e.g. to pin the IP of a cloud or MetalLB load balancer:
	//   MetalLB: https://metallb.universe.tf/usage/
	//   GKE: https://docs.cloud.google.com/kubernetes-engine/docs/concepts/service-load-balancer-parameters#spd-static-ip
	//   AKS: https://learn.microsoft.com/en-us/azure/aks/static-ip#create-a-service-using-the-static-ip-address
	//   AWS EKS: https://kubernetes-sigs.github.io/aws-load-balancer-controller/latest/guide/service/annotations/
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

// IPServiceConfig selects the load balancer that gives workspace services their IP addresses.
type IPServiceConfig struct {
	LoadBalancerKind string   `yaml:"loadBalancerKind"`
	AddressPools     []string `yaml:"addressPools,omitempty"`
}

// SignUpConfig restricts who can sign up.
type SignUpConfig struct {
	Email *SignUpEmailConfig `yaml:"email,omitempty"`
}

// SignUpEmailConfig restricts sign-up by email address.
type SignUpEmailConfig struct {
	AllowedDomains []string `yaml:"allowedDomains,omitempty"`
}

// EmailConfig configures how Codesphere sends emails.
type EmailConfig struct {
	Provider string     `yaml:"provider"`
	SMTP     SMTPConfig `yaml:"smtp"`
}

// SMTPConfig is the SMTP server Codesphere sends emails through. The password comes from the vault.
type SMTPConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Secure   bool   `yaml:"secure"`
	Username string `yaml:"username,omitempty"`
}

// MigrationConfig groups settings for installation migrations.
type MigrationConfig struct {
	Postgres *MigrationPostgresConfig `yaml:"postgres,omitempty"`
}

// MigrationPostgresConfig configures PostgreSQL migration.
type MigrationPostgresConfig struct {
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	Database string `yaml:"database,omitempty"`
	AltName  string `yaml:"altName,omitempty"`
}

// OpenBaoConfig configures the OpenBao secrets service.
type OpenBaoConfig struct {
	Engine string `yaml:"engine,omitempty"`
	URI    string `yaml:"uri,omitempty"`
	User   string `yaml:"user,omitempty"`
}

// OpenfgaBackupsConfig configures the backups of the OpenFGA database. The install turns it
// into the openfga pc-applications values (see pcapps.OpenFgaPcAppsValues).
type OpenfgaBackupsConfig struct {
	Enabled bool `yaml:"enabled"`
	// Schedule is an optional 6-field cron expression. When empty the chart default applies.
	Schedule string `yaml:"schedule,omitempty"`
	// DestinationPath is the S3-style backup target (e.g. s3://backup-openfga-dev). Required when enabled.
	DestinationPath string `yaml:"destinationPath,omitempty"`
	// EndpointURL is the S3-compatible endpoint (e.g. https://s3.de.io.cloud.ovh.net). Required when enabled.
	EndpointURL string `yaml:"endpointURL,omitempty"`
	// RetentionPolicy is optional (e.g. "7d"). When empty the chart default of "7d" applies.
	RetentionPolicy string `yaml:"retentionPolicy,omitempty"`
}

// OpenFgaConfig configures the authorization store. One OpenFGA instance serves a whole
// installation, so in a multi-data-center setup exactly one data center deploys and exposes
// it (Deploy + Expose) and every other one only points at it (APIURL).
type OpenFgaConfig struct {
	// Deploy controls whether pc-applications deploys OpenFGA in this data center.
	// Defaults to true when unset, matching the pc-applications chart.
	Deploy *bool `yaml:"deploy,omitempty"`
	// APIURL is the URL the Codesphere services reach OpenFGA at. Defaults to the
	// in-cluster service of a locally deployed OpenFGA; required when Deploy is false.
	APIURL string `yaml:"apiUrl,omitempty"`
	// Expose publishes the deployed OpenFGA through the Codesphere gateway so the other
	// data centers can reach it.
	Expose *OpenFgaExposeConfig `yaml:"expose,omitempty"`
}

// OpenFgaExposeConfig publishes a locally deployed OpenFGA through the Codesphere gateway.
type OpenFgaExposeConfig struct {
	Enabled bool `yaml:"enabled"`
	// Host OpenFGA is served under. Must resolve to this data center's public IP and
	// is what the other data centers put in their APIURL.
	Host string `yaml:"host,omitempty"`
}

// DeploysOpenFga reports whether pc-applications should deploy OpenFGA in this data center.
func (c *OpenFgaConfig) DeploysOpenFga() bool {
	return c == nil || c.Deploy == nil || *c.Deploy
}

// ExposesOpenFga reports whether the deployed OpenFGA is published through the gateway.
func (c *OpenFgaConfig) ExposesOpenFga() bool {
	return c != nil && c.Expose != nil && c.Expose.Enabled
}

// OAuthProvidersConfig lists authentication providers for Codesphere.
type OAuthProvidersConfig struct {
	Oidc *OidcOAuthProvider `yaml:"oidc,omitempty"`
}

// DefaultOidcProviderName names an OIDC provider the config leaves unnamed.
const DefaultOidcProviderName = "OIDC"

// OidcOAuthProvider configures an OpenID Connect provider.
type OidcOAuthProvider struct {
	Type      string   `yaml:"type"`
	Enabled   bool     `yaml:"enabled"`
	Name      string   `yaml:"name"`
	IssuerURL string   `yaml:"issuerUrl"`
	Scopes    []string `yaml:"scopes,omitempty"`
}

// CertIssuerType identifies the mechanism used to issue certificates.
type CertIssuerType string

// Supported certificate issuer types.
const (
	CertIssuerTypeSelfSigned CertIssuerType = "self-signed"
	CertIssuerTypeACME       CertIssuerType = "acme"
)

// CertIssuerConfig selects and configures a certificate issuer.
type CertIssuerConfig struct {
	Type CertIssuerType `yaml:"type,omitempty"`
	Acme *ACMEConfig    `yaml:"acme,omitempty"`
}

// CustomDomainsConfig controls support for custom workspace domains.
type CustomDomainsConfig struct {
	CNameBaseDomain                 string                   `yaml:"cNameBaseDomain"`
	InsecureSkipDomainControlVerify *bool                    `yaml:"insecureSkipDomainControlVerify,omitempty"`
	Cert                            *CustomDomainsCertConfig `yaml:"cert,omitempty"`
}

// CustomDomainsCertConfig sets the key algorithm and size of certificates issued for custom domains.
type CustomDomainsCertConfig struct {
	Algorithm string `yaml:"algorithm,omitempty"`
	Size      int    `yaml:"size,omitempty"`
}

// ExtraWorkspaceFile describes a file injected into a workspace.
type ExtraWorkspaceFile struct {
	Name    string `yaml:"name"`
	Content string `yaml:"content"`
	Encoded bool   `yaml:"encoded"`
}

// WorkspaceImagesConfig selects images used to run workspaces.
type WorkspaceImagesConfig struct {
	Agent    *ImageRef `yaml:"agent,omitempty"`
	AgentGpu *ImageRef `yaml:"agentGpu,omitempty"`
	Server   *ImageRef `yaml:"server,omitempty"`
	VPN      *ImageRef `yaml:"vpn,omitempty"`
}

// DeployConfig maps deployment image names to available flavors.
type DeployConfig struct {
	Images map[string]ImageConfig `yaml:"images"`
}

// ImageConfig groups the flavors of a deployment image.
type ImageConfig struct {
	Name           string                  `yaml:"name"`
	SupportedUntil string                  `yaml:"supportedUntil"`
	Default        *bool                   `yaml:"default,omitempty"`
	Flavors        map[string]FlavorConfig `yaml:"flavors"`
}

// FlavorConfig describes one variant of a deployment image.
type FlavorConfig struct {
	// Image can be a referenced image or a plain string
	Image ImageRef    `yaml:"image"`
	Pool  map[int]int `yaml:"pool"`
}

// TelemetryExport selects telemetry signals and their export destinations.
type TelemetryExport struct {
	RemoteEndpoint string `yaml:"remoteEndpoint"`
	RemoteExport   bool   `yaml:"remoteExport"`
	Traces         bool   `yaml:"traces"`
	TraceEndpoint  string `yaml:"traceEndpoint,omitempty"`
	SpanMetrics    bool   `yaml:"spanMetrics"`
}

type (
	// ChartOverride holds Helm values a component override in the install config sets.
	ChartOverride = map[string]any
	// ChartValues holds Helm values passed to a chart.
	ChartValues = map[string]any
)

// ImageRef identifies an image directly or through a bill of materials reference.
type ImageRef struct {
	BomRef     string `yaml:"bomRef,omitempty"`
	Dockerfile string `yaml:"dockerfile,omitempty"`
	// ImageName Contains the image name when it's just a plain string
	ImageName string `yaml:"-"`
}

// Type alias to avoid recursion in yaml handling
type imageRefAlias ImageRef

// UnmarshalYAML implements custom unmarshaling to support both string and object formats
func (i *ImageRef) UnmarshalYAML(node *yaml.Node) error {
	// Try to unmarshal as a plain string first
	var imageStr string
	if err := node.Decode(&imageStr); err == nil {
		i.ImageName = imageStr
		return nil
	}

	// If that fails, unmarshal as a struct with BomRef/Dockerfile
	var ref imageRefAlias
	if err := node.Decode(&ref); err != nil {
		return fmt.Errorf("decode image reference: %w", err)
	}

	i.BomRef = ref.BomRef
	i.Dockerfile = ref.Dockerfile

	return nil
}

// MarshalYAML implements custom marshaling
func (i ImageRef) MarshalYAML() (any, error) {
	// If it's a plain string, marshal as string
	if i.ImageName != "" {
		return i.ImageName, nil
	}
	// Otherwise, marshal as object
	return imageRefAlias(i), nil
}

// GetImageReference returns the actual image reference
func (i *ImageRef) GetImageReference() string {
	if i.ImageName != "" {
		return i.ImageName
	}

	return i.BomRef
}

// PlansConfig defines the available resource plans.
type PlansConfig struct {
	HostingPlans   map[int]HostingPlan   `yaml:"hostingPlans"`
	WorkspacePlans map[int]WorkspacePlan `yaml:"workspacePlans"`
}

// HostingPlan specifies the resource allocation for hosting.
type HostingPlan struct {
	CPUTenth        int  `yaml:"cpuTenth"`
	GPUParts        int  `yaml:"gpuParts"`
	MemoryMb        int  `yaml:"memoryMb"`
	StorageMb       int  `yaml:"storageMb"`
	TempStorageMb   int  `yaml:"tempStorageMb"`
	PooledInstances *int `yaml:"pooledInstances,omitempty"`
}

// WorkspacePlan configures a workspace resource plan.
type WorkspacePlan struct {
	Name          string `yaml:"name"`
	HostingPlanID int    `yaml:"hostingPlanId"`
	MaxReplicas   int    `yaml:"maxReplicas"`
	OnDemand      bool   `yaml:"onDemand"`
}

// UnderprovisionFactors scales CPU and memory requests relative to plan limits.
type UnderprovisionFactors struct {
	CPU    float64 `yaml:"cpu"`
	Memory float64 `yaml:"memory"`
}

// GitProvidersConfig groups source control integrations.
type GitProvidersConfig struct {
	GitHub      *GitProviderConfig `yaml:"github,omitempty"`
	GitLab      *GitProviderConfig `yaml:"gitlab,omitempty"`
	Bitbucket   *GitProviderConfig `yaml:"bitbucket,omitempty"`
	AzureDevOps *GitProviderConfig `yaml:"azureDevOps,omitempty"`
	SCMManager  *SCMManagerConfig  `yaml:"scmManager,omitempty"`
}

// SCMManagerConfig connects an SCM-Manager instance as a git provider.
type SCMManagerConfig struct {
	Enabled bool       `yaml:"enabled"`
	URL     string     `yaml:"url,omitempty"`
	API     *APIConfig `yaml:"api,omitempty"`
}

// GitProviderConfig configures access to a Git provider.
type GitProviderConfig struct {
	Enabled bool        `yaml:"enabled"`
	URL     string      `yaml:"url"`
	API     APIConfig   `yaml:"api"`
	OAuth   OAuthConfig `yaml:"oauth"`
}

// APIConfig specifies a provider's API endpoint.
type APIConfig struct {
	BaseURL string `yaml:"baseUrl"`
}

// OAuthConfig configures OAuth access to a provider.
type OAuthConfig struct {
	Issuer                string `yaml:"issuer"`
	AuthorizationEndpoint string `yaml:"authorizationEndpoint"`
	TokenEndpoint         string `yaml:"tokenEndpoint"`
	ClientAuthMethod      string `yaml:"clientAuthMethod,omitempty"`
	Scope                 string `yaml:"scope,omitempty"`
	RedirectURI           string `yaml:"redirectUri,omitempty"`
	InstallationURI       string `yaml:"installationUri,omitempty"`
}

// ManagedServiceConfig describes a managed service and its available plans.
type ManagedServiceConfig struct {
	Name               string                    `yaml:"name"`
	Scope              string                    `yaml:"scope,omitempty"`
	Author             string                    `yaml:"author,omitempty"`
	Backups            map[string]any            `yaml:"backups,omitempty"`
	Capabilities       map[string]any            `yaml:"capabilities,omitempty"`
	Category           string                    `yaml:"category,omitempty"`
	ConfigSchema       map[string]any            `yaml:"configSchema,omitempty"`
	DetailsSchema      map[string]any            `yaml:"detailsSchema,omitempty"`
	SecretsSchema      map[string]any            `yaml:"secretsSchema,omitempty"`
	Description        string                    `yaml:"description,omitempty"`
	DisplayName        string                    `yaml:"displayName,omitempty"`
	IconURL            string                    `yaml:"iconUrl,omitempty"`
	Labels             any                       `yaml:"labels,omitempty"`
	ResourceParameters map[string]*ResourceParam `yaml:"resourceParameters,omitempty"`
	Plans              []ServicePlan             `yaml:"plans,omitempty"`
	SchemaVersion      string                    `yaml:"schemaVersion"`
	TeamSingleton      *bool                     `yaml:"teamSingleton,omitempty"`
	DocumentationURL   string                    `yaml:"documentationUrl,omitempty"`
	Backend            map[string]any            `yaml:"backend,omitempty"`
	Versions           map[string]any            `yaml:"versions,omitempty"`
}

// ServicePlan defines the parameters for one managed service plan.
type ServicePlan struct {
	ID          int            `yaml:"id"`
	Description string         `yaml:"description"`
	Name        string         `yaml:"name"`
	Parameters  map[string]any `yaml:"parameters"`
}

// ResourceParam defines the schema for provider plan parameters.
type ResourceParam struct {
	PricedAs string         `yaml:"pricedAs,omitempty"`
	Schema   map[string]any `yaml:"schema"`
}

// ManagedServiceBackendsConfig configures the infrastructure behind managed services.
type ManagedServiceBackendsConfig struct {
	Postgres          *PgManagedServiceConfig  `yaml:"postgres,omitempty"`
	S3                *S3ManagedServiceConfig  `yaml:"s3,omitempty"`
	BarmanCloudPlugin *BarmanCloudPluginConfig `yaml:"barmanCloudPlugin,omitempty"`
}

// MonitoringConfig groups the cluster monitoring components.
type MonitoringConfig struct {
	Prometheus        *PrometheusConfig       `yaml:"prometheus,omitempty"`
	BlackboxExporter  *BlackboxExporterConfig `yaml:"blackboxExporter,omitempty"`
	PushGateway       *PushGatewayConfig      `yaml:"pushGateway,omitempty"`
	Loki              *LokiConfig             `yaml:"loki,omitempty"`
	Grafana           *GrafanaConfig          `yaml:"grafana,omitempty"`
	GrafanaAlloy      *GrafanaAlloyConfig     `yaml:"grafanaAlloy,omitempty"`
	CentralOtelExport *CentralOtelConfig      `yaml:"centralOtelExport,omitempty"`
}

// PrometheusConfig configures metrics collection and remote writes.
type PrometheusConfig struct {
	RemoteWrite *RemoteWriteConfig `yaml:"remoteWrite,omitempty"`
	Override    ChartOverride      `yaml:"override,omitempty"`
}

// RemoteWriteConfig specifies the destination for Prometheus samples.
type RemoteWriteConfig struct {
	Enabled     bool   `yaml:"enabled"`
	ClusterName string `yaml:"clusterName,omitempty"`
	URL         string `yaml:"url,omitempty"`
	Username    string `yaml:"username,omitempty"`
	Password    string `yaml:"-"`
}

// BlackboxExporterConfig configures monitoring probes for external endpoints.
type BlackboxExporterConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// PushGatewayConfig configures the gateway for pushed metrics.
type PushGatewayConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// LokiConfig configures log storage with Loki.
type LokiConfig struct {
	Enabled  bool          `yaml:"enabled"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// GrafanaConfig configures the Grafana deployment.
type GrafanaConfig struct {
	Enabled  bool          `yaml:"enabled"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// GrafanaAlloyConfig configures the Grafana Alloy collector.
type GrafanaAlloyConfig struct {
	Enabled  bool                  `yaml:"enabled"`
	Loki     *LokiConnectionConfig `yaml:"loki,omitempty"`
	Override ChartOverride         `yaml:"override,omitempty"`
}

// LokiConnectionConfig specifies how to connect to Loki.
type LokiConnectionConfig struct {
	Endpoint string `yaml:"endpoint"`
	User     string `yaml:"user,omitempty"`

	Password string `yaml:"-"`
}

// CentralOtelConfig configures the central OpenTelemetry collector.
type CentralOtelConfig struct {
	Enabled  bool          `yaml:"enabled"`
	Username string        `yaml:"username,omitempty"`
	Password string        `yaml:"-"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// CephHostConfig identifies a Ceph host and whether it is the master.
type CephHostConfig struct {
	Hostname  string
	IPAddress string
	IsMaster  bool
}

// MetalLBPool holds the addresses assigned to a named MetalLB pool.
type MetalLBPool struct {
	Name        string
	IPAddresses []string
}

// PgManagedServiceConfig overrides the PostgreSQL managed service chart values.
type PgManagedServiceConfig struct {
	Override ChartOverride `yaml:"override,omitempty"`
}

// S3ManagedServiceConfig controls the S3 managed service and its chart values.
type S3ManagedServiceConfig struct {
	Enabled  *bool         `yaml:"enabled,omitempty"`
	Override ChartOverride `yaml:"override,omitempty"`
}

// Marshal serializes the RootConfig to YAML
func (c *RootConfig) Marshal() ([]byte, error) {
	c.buildACMEOverride()

	data, err := yaml.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("marshal install config: %w", err)
	}

	return data, nil
}

// Clone returns a deep copy of the config, so a caller can derive a new config without sharing
// the original's maps, slices and pointers. It round-trips through YAML, so — like any other
// load of this config — keys the struct does not model are not carried over.
func (c *RootConfig) Clone() (*RootConfig, error) {
	data, err := c.Marshal()
	if err != nil {
		return nil, fmt.Errorf("marshal config for cloning: %w", err)
	}

	clone := NewRootConfig()
	if err := clone.Unmarshal(data); err != nil {
		return nil, fmt.Errorf("unmarshal cloned config: %w", err)
	}

	return &clone, nil
}

// Unmarshal deserializes YAML data into the RootConfig
func (c *RootConfig) Unmarshal(data []byte) error {
	if err := yaml.Unmarshal(data, c); err != nil {
		return fmt.Errorf("unmarshal install config: %w", err)
	}

	c.extractACMESolverFromOverride()
	c.migrateLegacyBarmanCloudPlugin()

	return nil
}

// NewRootConfig initializes an install config with writable component settings.
func NewRootConfig() RootConfig {
	return RootConfig{
		Registry:               &RegistryConfig{},
		PcApps:                 ChartValues{},
		ManagedServiceBackends: &ManagedServiceBackendsConfig{},
	}
}

// EnsureCertIssuer returns the issuer settings, initializing them if absent.
func (c *CodesphereConfig) EnsureCertIssuer() *CertIssuerConfig {
	if c.CertIssuer == nil {
		c.CertIssuer = &CertIssuerConfig{}
	}

	return c.CertIssuer
}

// EnsureRegistry returns the registry config, creating an empty one first if the config does
// not have a registry section.
func (c *RootConfig) EnsureRegistry() *RegistryConfig {
	if c.Registry == nil {
		c.Registry = &RegistryConfig{}
	}

	return c.Registry
}

// ExtractBomRefs collects the BOM references used by deployment image flavors.
func (c *RootConfig) ExtractBomRefs() []string {
	var bomRefs []string

	for _, imageConfig := range c.Codesphere.DeployConfig.Images {
		for _, flavor := range imageConfig.Flavors {
			if flavor.Image.BomRef != "" {
				bomRefs = append(bomRefs, flavor.Image.BomRef)
			}
		}
	}

	return bomRefs
}

// Capitalize removes underscores and uppercases the first character.
func Capitalize(s string) string {
	if s == "" {
		return ""
	}

	s = strings.ReplaceAll(s, "_", "")

	return strings.ToUpper(s[:1]) + s[1:]
}

// buildACMEOverride populates cluster.certificates.override with the ACME solver
// configuration from codesphere.certIssuer.acme.solver, matching the documented
// config.yaml structure.
func (c *RootConfig) buildACMEOverride() {
	if c.Codesphere.CertIssuer == nil || c.Codesphere.CertIssuer.Acme == nil || c.Codesphere.CertIssuer.Acme.Solver.DNS01 == nil {
		return
	}

	dns01 := c.Codesphere.CertIssuer.Acme.Solver.DNS01

	acmeOverride := map[string]any{}

	// Build dnsSolver section
	if dns01.Provider != "" {
		solverConfig := map[string]any{}

		if dns01.Config != nil {
			maps.Copy(solverConfig, dns01.Config)
		}

		acmeOverride["dnsSolver"] = map[string]any{
			dns01.Provider: solverConfig,
		}
	}

	if c.Cluster.Certificates.Override == nil {
		c.Cluster.Certificates.Override = map[string]any{}
	}

	issuers, ok := c.Cluster.Certificates.Override["issuers"].(map[string]any)
	if !ok {
		issuers = map[string]any{}
	}

	// Merge with existing acme override (don't clobber user-provided fields like solverSecret)
	existingAcme, ok := issuers["acme"].(map[string]any)
	if !ok {
		existingAcme = map[string]any{}
	}

	maps.Copy(existingAcme, acmeOverride)

	issuers["acme"] = existingAcme
	c.Cluster.Certificates.Override["issuers"] = issuers
}

const (
	legacyBarmanCloudPluginKey  = "BarmanCloudPluginConfig"
	barmanCloudPluginKey        = "barmanCloudPlugin"
	legacyBarmanCloudPluginPath = "cluster.BarmanCloudPluginConfig"
	barmanCloudPluginPath       = "managedServiceBackends.barmanCloudPlugin"
)

// migrateLegacyBarmanCloudPlugin moves cluster.BarmanCloudPluginConfig to
// managedServiceBackends.barmanCloudPlugin.
func (c *RootConfig) migrateLegacyBarmanCloudPlugin() {
	legacy := c.Cluster.LegacyBarmanCloudPlugin
	if legacy == nil {
		return
	}

	c.Cluster.LegacyBarmanCloudPlugin = nil

	if c.ManagedServiceBackends == nil {
		c.ManagedServiceBackends = &ManagedServiceBackendsConfig{}
	}

	c.ManagedServiceBackends.BarmanCloudPlugin = mergeLegacyBarmanCloudPlugin(legacy, c.ManagedServiceBackends.BarmanCloudPlugin)
}

// mergeLegacyBarmanCloudPlugin returns the barmanCloudPlugin entry once the legacy one is
// moved in. The new key wins when both are set.
func mergeLegacyBarmanCloudPlugin(legacy, current *BarmanCloudPluginConfig) *BarmanCloudPluginConfig {
	if current != nil {
		logLegacyBarmanCloudPluginIgnored()
		return current
	}

	logLegacyBarmanCloudPluginMoved(legacy.Enabled)
	// The PC installer never read the legacy key, so every install that has it runs the
	// plugin; its enabled: false, which the dev profile wrote by accident, must not now
	// stop installing the plugin that database backups depend on.
	return &BarmanCloudPluginConfig{
		Enabled:  true,
		Override: legacy.Override,
	}
}

// MigrateLegacyBarmanCloudPluginKey applies Unmarshal's barman plugin migration to a raw config
// map, for a map that reaches the PC installer without passing through RootConfig.
func MigrateLegacyBarmanCloudPluginKey(config map[string]any) error {
	cluster, ok := config["cluster"].(map[string]any)
	if !ok {
		return nil
	}

	legacyValue, ok := cluster[legacyBarmanCloudPluginKey]
	if !ok {
		return nil
	}

	delete(cluster, legacyBarmanCloudPluginKey)

	var legacy *BarmanCloudPluginConfig
	if err := convertThroughYAML(legacyValue, &legacy); err != nil {
		return fmt.Errorf("read %s: %w", legacyBarmanCloudPluginPath, err)
	}

	if legacy == nil {
		return nil
	}

	backends, ok := config["managedServiceBackends"].(map[string]any)
	if !ok {
		backends = map[string]any{}
		config["managedServiceBackends"] = backends
	}

	var current *BarmanCloudPluginConfig
	if err := convertThroughYAML(backends[barmanCloudPluginKey], &current); err != nil {
		return fmt.Errorf("read %s: %w", barmanCloudPluginPath, err)
	}

	migrated := mergeLegacyBarmanCloudPlugin(legacy, current)
	// A new key that wins stays as written, with any fields the struct does not model.
	if migrated == current {
		return nil
	}

	var migratedFields map[string]any
	if err := convertThroughYAML(migrated, &migratedFields); err != nil {
		return fmt.Errorf("write %s: %w", barmanCloudPluginPath, err)
	}

	backends[barmanCloudPluginKey] = migratedFields

	return nil
}

// convertThroughYAML decodes value into target as yaml.Unmarshal would decode it from a file.
func convertThroughYAML(value, target any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}

	if err := yaml.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decode: %w", err)
	}

	return nil
}

func logLegacyBarmanCloudPluginMoved(legacyEnabled bool) {
	log.Printf("Moved %s to %s, the key the PC installer reads", legacyBarmanCloudPluginPath, barmanCloudPluginPath)

	if !legacyEnabled {
		log.Printf("Warning: %s had enabled: false, which the PC installer never applied; %s is set to enabled: true so the plugin stays installed", legacyBarmanCloudPluginPath, barmanCloudPluginPath)
	}
}

func logLegacyBarmanCloudPluginIgnored() {
	log.Printf("Warning: ignoring %s because %s is set", legacyBarmanCloudPluginPath, barmanCloudPluginPath)
}

// extractACMESolverFromOverride populates the ACMEConfig.Solver from
// cluster.certificates.override.issuers.acme.dnsSolver after unmarshaling.
func (c *RootConfig) extractACMESolverFromOverride() {
	if c.Codesphere.CertIssuer == nil || c.Codesphere.CertIssuer.Acme == nil {
		return
	}

	override := c.Cluster.Certificates.Override
	if override == nil {
		return
	}

	issuers, ok := override["issuers"].(map[string]any)
	if !ok {
		return
	}

	acmeIssuer, ok := issuers["acme"].(map[string]any)
	if !ok {
		return
	}

	dnsSolver, ok := acmeIssuer["dnsSolver"].(map[string]any)
	if !ok {
		return
	}

	// The dnsSolver map has the provider name as key
	for provider, cfg := range dnsSolver {
		solver := &ACMEDNS01Solver{
			Provider: provider,
		}
		if cfgMap, ok := cfg.(map[string]any); ok && len(cfgMap) > 0 {
			solver.Config = cfgMap
		}

		c.Codesphere.CertIssuer.Acme.Solver.DNS01 = solver

		break // only one provider expected
	}
}
