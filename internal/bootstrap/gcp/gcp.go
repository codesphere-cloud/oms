// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package gcp bootstraps Codesphere environments on Google Cloud Platform.
package gcp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/bootstrap/datacenter"
	"github.com/codesphere-cloud/oms/internal/clusteradmin"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/github"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/node"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/testuser"
	"github.com/codesphere-cloud/oms/internal/util"
	"golang.org/x/crypto/ssh"
)

// InstallerArchiveName is the package artifact bootstrapping downloads and installs.
const InstallerArchiveName = "installer-lite.tar.gz"

// remoteK0sConfigScriptPath is where each data center's k0s configuration script is placed on
// that data center's first control plane node. Data centers have separate nodes, so the path can
// be the same for all of them.
const remoteK0sConfigScriptPath = "/root/configure-k0s.sh"

// remotePCAppsValuesDir is where the --pc-apps-values files are copied to on the jumpbox.
const remotePCAppsValuesDir = "/root/pc-apps-values"

// installerNodeSecretsDir is where the Codesphere installer uploads a data center's age key on
// every one of that data center's nodes. The path is fixed even though the installer reads the key
// from the data center's own secrets.baseDir on the jumpbox, and the installer only creates
// baseDir on the node — so for a data center whose baseDir differs, the upload target would not
// exist. Creating it up front is harmless: data centers have separate nodes, so a node only ever
// holds its own data center's key.
const installerNodeSecretsDir = "/etc/codesphere/secrets"

// vpcSubnetCIDR is the range of the project's single subnet, shared by all data centers. It is
// also each data center's ceph.nodesSubnet; their Ceph clusters stay separate because each has
// its own hosts, monitors and FSID.
const vpcSubnetCIDR = "10.10.0.0/20"

// The firewall rules that cut an installation using the local container registry off from the
// internet: every VM except the jumpbox, which hosts the registry.
const (
	airgappedAllowJumpboxEgressRule  = "allow-jumpbox-egress"
	airgappedAllowInternalEgressRule = "allow-internal-egress"
	airgappedDenyEgressRule          = "deny-external-egress"
)

// CheckOMSManagedLabel checks if the given labels map indicates an OMS-managed project.
// A project is considered OMS-managed if it has the 'oms-managed' label set to "true".
func CheckOMSManagedLabel(labels map[string]string) bool {
	if labels == nil {
		return false
	}

	value, exists := labels[OMSManagedLabel]

	return exists && value == "true"
}

// DefaultInternalFlags lists the internal feature flags enabled by default.
// This should ALWAYS be empty. Internal flags are for internal feature
// development and not intended for customer use.
// Atm. it's not empty as the internal flags below are likely preview or
// feature flags, but are still in the internal bucket for historical
// reasons (before we only had one "experiments" bucket).
var DefaultInternalFlags = []string{
	"headless-services",
	"vcluster",
	"vcluster-helm-integration",
	"custom-service-image",
	"ms-in-ls",
}

// DefaultPreviewFlags lists the preview feature flags enabled by default.
var DefaultPreviewFlags = []string{
	"openfga-authz",
	"secret-management",
	"sub-path-mount",
	"workspace-ssh",
	"virtual-machines",
}

// DefaultFeatureFlags lists the feature flags enabled by default.
var DefaultFeatureFlags = []string{}

// Bootstrapper provisions the GCP infrastructure for a Codesphere environment and installs Codesphere on it.
type Bootstrapper struct {
	ctx       context.Context
	stlog     *bootstrap.StepLogger
	fw        util.FileIO
	icg       installer.InstallConfigManager
	Time      util.Time
	GCPClient ClientManager
	// Environment
	Env               *CodesphereEnvironment
	vaultTransferCopy string
	// SSH command runner
	NodeClient         node.Client
	PortalClient       portal.Portal
	GitHubClient       github.Client
	InstallVaultLoader InstallVaultLoader
	installVault       *files.InstallVault
}

// primaryDC returns the first data center, which owns the shared PostgreSQL server and the
// platform gateway that codesphere.domain resolves to.
func (b *Bootstrapper) primaryDC() *datacenter.DataCenter {
	return b.Env.DataCenters[0]
}

// secondaryDCs returns every data center apart from the primary one.
func (b *Bootstrapper) secondaryDCs() []*datacenter.DataCenter {
	return b.Env.DataCenters[1:]
}

// allNodes returns every node of the project: the jumpbox, the shared postgres node and all
// data centers' Ceph and k0s nodes.
func (b *Bootstrapper) allNodes() []*node.Node {
	nodes := []*node.Node{b.Env.Jumpbox}
	if b.Env.PostgreSQLNode != nil {
		nodes = append(nodes, b.Env.PostgreSQLNode)
	}

	return append(nodes, b.clusterNodes()...)
}

// clusterNodes returns every Ceph and k0s node of all data centers, i.e. all nodes except the
// jumpbox and the shared postgres node.
func (b *Bootstrapper) clusterNodes() []*node.Node {
	nodes := []*node.Node{}
	for _, dc := range b.Env.DataCenters {
		nodes = append(nodes, dc.ControlPlaneNodes...)
		nodes = append(nodes, dc.CephNodes...)
	}

	return nodes
}

// roleOf returns the role whose host OS the node boots: Ceph for the Ceph nodes of any data
// center, k0s for every other node.
func (b *Bootstrapper) roleOf(n *node.Node) VMRole {
	for _, dc := range b.Env.DataCenters {
		for _, cephNode := range dc.CephNodes {
			if cephNode.GetName() == n.GetName() {
				return VMRoleCeph
			}
		}
	}

	return VMRoleK0s
}

// hostOSSettingsOf returns the settings of the host OS the node boots.
func (b *Bootstrapper) hostOSSettingsOf(n *node.Node) (hostOSSettings, error) {
	return b.Env.settingsFor(b.roleOf(n))
}

// CodesphereEnvironment holds the configuration and state of a bootstrapped Codesphere environment.
type CodesphereEnvironment struct {
	ProjectID      string     `json:"project_id"`
	ProjectTTL     string     `json:"project_ttl"`
	ProjectName    string     `json:"project_name"`
	DNSProjectID   string     `json:"dns_project_id"`
	Jumpbox        *node.Node `json:"jumpbox"`
	PostgreSQLNode *node.Node `json:"postgres_node"`
	DeploymentMode string     `json:"deployment_mode,omitempty"`
	// MultiDC bootstraps two data centers that share the PostgreSQL server but run separate
	// Kubernetes and Ceph clusters.
	MultiDC     bool   `json:"multi_dc"`
	SingleVM    bool   `json:"single_vm,omitempty"`
	MaxPods     int32  `json:"-"`
	MachineType string `json:"machine_type,omitempty"`
	// HostOS is the operating system of every role without its own selection (--os). Existing VMs
	// keep the one they were created with.
	HostOS HostOS `json:"host_os,omitempty"`
	// CephHostOS and K0sHostOS are the operating systems of the Ceph VMs and of all other VMs
	// (--ceph-os, --k0s-os), as resolved by ResolveHostOSes.
	CephHostOS HostOS `json:"ceph_host_os,omitempty"`
	K0sHostOS  HostOS `json:"k0s_host_os,omitempty"`
	// DataCenters holds the per-data-center state. It always has at least one entry.
	DataCenters []*datacenter.DataCenter `json:"datacenters"`
	// DNSRecords records the DNS records the bootstrap created, so cleanup deletes exactly
	// those instead of recomputing the list.
	DNSRecords []DNSRecordName `json:"dns_records,omitempty"`
	// ControlPlaneNodes, CephNodes, GatewayIP, PublicGatewayIP and SSHProxyIP are where the
	// primary data center's nodes and addresses lived before multi-DC support. Nothing writes
	// them any more; they are only read, by ensureDataCenters, so an infra file written by an
	// earlier OMS still yields a usable primary data center.
	ControlPlaneNodes []*node.Node `json:"control_plane_nodes,omitempty"`
	CephNodes         []*node.Node `json:"ceph_nodes,omitempty"`
	// ContainerRegistryURL is the resolved registry server all data centers pull images from.
	ContainerRegistryURL          string       `json:"container_registry_url,omitempty"`
	RegistryUsername              string       `json:"-"`
	RegistryPassword              string       `json:"-"`
	ExistingConfigUsed            bool         `json:"-"`
	InstallVersion                string       `json:"install_version"`
	InstallLocal                  string       `json:"install_local"`
	InstallHash                   string       `json:"install_hash"`
	InstallSkipSteps              []string     `json:"install_skip_steps"`
	InstallCodesphereOnly         bool         `json:"-"`
	CodesphereViaArgoCD           bool         `json:"-"`
	Preemptible                   bool         `json:"preemptible"`
	SpotVMs                       bool         `json:"spot_vms"`
	SpotOnly                      bool         `json:"spot_only,omitempty"`
	WriteConfig                   bool         `json:"-"`
	RecoverConfig                 bool         `json:"-"`
	GatewayIP                     string       `json:"gateway_ip,omitempty"`
	PublicGatewayIP               string       `json:"public_gateway_ip,omitempty"`
	SSHProxyIP                    string       `json:"ssh_proxy_ip,omitempty"`
	RegistryType                  RegistryType `json:"registry_type"`
	Airgapped                     bool         `json:"airgapped,omitempty"`
	GitHubPAT                     string       `json:"-"`
	GitHubAppName                 string       `json:"-"`
	GitHubTeamOrg                 string       `json:"github_team_org"`
	GitHubTeamSlug                string       `json:"github_team_slug"`
	RegistryUser                  string       `json:"-"`
	InternalFlags                 []string     `json:"internal"`
	PreviewFlags                  []string     `json:"preview"`
	FeatureFlags                  []string     `json:"feature_flags"`
	ExternalLokiEndpoint          string       `json:"external_loki_endpoint,omitempty"`
	ExternalLokiSecret            string       `json:"-"`
	ExternalLokiUser              string       `json:"external_loki_user,omitempty"`
	PrometheusRemoteWriteUser     string       `json:"prometheus_remote_write_user,omitempty"`
	PrometheusRemoteWritePassword string       `json:"-"`
	PrometheusRemoteWriteURL      string       `json:"prometheus_remote_write_url,omitempty"`
	ClusterAdminEmail             string       `json:"cluster_admin_email,omitempty"`

	// ACME Issuer
	GoogleACMEIssuer bool `json:"google_acme_issuer,omitempty"`
	ACMEStaging      bool `json:"acme_staging,omitempty"`

	// OpenBao
	OpenBaoURI      string `json:"-"`
	OpenBaoEngine   string `json:"-"`
	OpenBaoUser     string `json:"-"`
	OpenBaoPassword string `json:"-"`

	CentralOtelEndpoint    string `json:"-"`
	CentralOtelUsername    string `json:"-"`
	CentralOtelPassword    string `json:"-"`
	CentralOtelSpanMetrics bool   `json:"-"`
	LocalTraceEndpoint     string `json:"-"`

	// Codesphere registry, written to the "codesphere" entry of additionalRegistries.
	CodesphereRegistry         string `json:"-"`
	CodesphereRegistryPassword string `json:"-"`

	// Config
	InstallConfigPath         string              `json:"-"`
	InstallConfigTemplatePath string              `json:"-"`
	InstallConfigs            []string            `json:"-"`
	InstallVaultPath          string              `json:"-"`
	InstallVaultPrivKey       string              `json:"-"`
	SecretsFilePath           string              `json:"-"`
	AgeKey                    string              `json:"-"`
	InstallConfig             *files.RootConfig   `json:"-"`
	Secrets                   *files.InstallVault `json:"-"`

	// GCP Specific
	ProjectDisplayName         string `json:"project_display_name"`
	BillingAccount             string `json:"billing_account"`
	BaseDomain                 string `json:"base_domain"`
	GitHubAppClientID          string `json:"-"`
	GitHubAppClientSecret      string `json:"-"`
	GitLabAppClientID          string `json:"-"`
	GitLabAppClientSecret      string `json:"-"`
	BitbucketAppClientID       string `json:"-"`
	BitbucketAppClientSecret   string `json:"-"`
	AzureDevOpsAppClientID     string `json:"-"`
	AzureDevOpsAppClientSecret string `json:"-"`
	OidcProviderName           string `json:"-"`
	OidcIssuerURL              string `json:"-"`
	OidcClientID               string `json:"-"`
	OidcClientSecret           string `json:"-"`
	SecretsDir                 string `json:"secrets_dir"`
	FolderID                   string `json:"folder_id"`
	SSHPublicKeyPath           string `json:"-"`
	SSHPrivateKeyPath          string `json:"-"`
	DatacenterID               int    `json:"-"`
	DatacenterName             string `json:"-"`
	// DatacenterIDExplicit records whether --datacenter-id was set on the command line. The
	// value alone cannot distinguish the default 1 from an explicit 1.
	DatacenterIDExplicit bool   `json:"-"`
	CustomPgIP           string `json:"custom_pg_ip"`
	Region               string `json:"region"`
	Zone                 string `json:"zone"`
	DNSZoneName          string `json:"dns_zone_name"`

	// Test user creation
	CreateTestUser bool   `json:"-"`
	OmsWorkdir     string `json:"-"`
	RootDiskSize   int64  `json:"root_disk_size"`
	// Local OMS binary copied to the jumpbox instead of installing a release.
	RemoteOmsBinaryPath string `json:"-"`
	// PCAppsValues are local pc-apps values files. They are copied to the jumpbox unchanged and
	// passed to the install command in the given order, so later files win.
	PCAppsValues []string `json:"-"`

	// OpenFGA database backups. The bucket lives in the project and is removed
	// together with the project on cleanup. Access key/secret are populated only
	// when a new HMAC key is created.
	OpenfgaBackupBucket      string `json:"openfga_backup_bucket"`
	OpenfgaBackupAccessKeyID string `json:"-"`
	OpenfgaBackupSecret      string `json:"-"`

	// K0s
	K0sVersion string `json:"k0s_version"`
}

// NewBootstrapper creates a Bootstrapper with the given dependencies.
func NewBootstrapper(
	ctx context.Context,
	_ env.Env,
	stlog *bootstrap.StepLogger,
	CodesphereEnv *CodesphereEnvironment,
	icg installer.InstallConfigManager,
	gcpClient ClientManager,
	fw util.FileIO,
	sshRunner node.Client,
	portalClient portal.Portal,
	time util.Time,
	gitHubClient github.Client,
) (*Bootstrapper, error) {
	return &Bootstrapper{
		ctx:                ctx,
		stlog:              stlog,
		fw:                 fw,
		icg:                icg,
		GCPClient:          gcpClient,
		Env:                CodesphereEnv,
		NodeClient:         sshRunner,
		PortalClient:       portalClient,
		Time:               time,
		GitHubClient:       gitHubClient,
		InstallVaultLoader: &sopsInstallVaultLoader{fileIO: fw},
	}, nil
}

const defaultStepMaxRetries = 3

// Bootstrap runs all steps to provision the infrastructure and install Codesphere.
func (b *Bootstrapper) Bootstrap() error {
	err := b.stlog.Step("Validate input", b.ValidateInput)
	if err != nil {
		return fmt.Errorf("invalid input: %w", err)
	}

	err = b.stlog.Step("Ensure install config", b.EnsureInstallConfig)
	if err != nil {
		return fmt.Errorf("failed to ensure install config: %w", err)
	}

	err = b.stlog.Step("Ensure secrets", b.EnsureSecrets)
	if err != nil {
		return fmt.Errorf("failed to ensure secrets: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure project", b.EnsureProject, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure GCP project: %w", err)
	}

	err = b.stlog.Step("Write infrastructure file", b.WriteInfraFile)
	if err != nil {
		return fmt.Errorf("failed to write infrastructure file: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure billing", b.EnsureBilling, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure billing is enabled: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure APIs enabled", b.EnsureAPIsEnabled, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to enable required APIs: %w", err)
	}

	if b.Env.RegistryType == RegistryTypeArtifactRegistry {
		err = b.stlog.Step("Ensure artifact registry", b.EnsureArtifactRegistry)
		if err != nil {
			return fmt.Errorf("failed to ensure artifact registry: %w", err)
		}
	}

	err = b.stlog.StepWithRetry("Ensure service accounts", b.EnsureServiceAccounts, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure service accounts: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure IAM roles", b.EnsureIAMRoles, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure IAM roles: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure openfga backup bucket", b.EnsureOpenfgaBackupBucket, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure openfga backup bucket: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure VPC", b.EnsureVPC, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure VPC: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure firewall rules", b.EnsureFirewallRules, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure firewall rules: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure compute instances", b.EnsureComputeInstances, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure compute instances: %w", err)
	}

	err = b.stlog.StepWithRetry("Ensure gateway IP addresses", b.EnsureGatewayIPAddresses, defaultStepMaxRetries)
	if err != nil {
		return fmt.Errorf("failed to ensure external IP addresses: %w", err)
	}

	err = b.stlog.Step("Ensure root login enabled", b.EnsureRootLoginEnabled)
	if err != nil {
		return fmt.Errorf("failed to ensure root login is enabled: %w", err)
	}

	err = b.stlog.Step("Ensure jumpbox configured", b.EnsureJumpboxConfigured)
	if err != nil {
		return fmt.Errorf("failed to ensure jumpbox is configured: %w", err)
	}

	// Air-gapped nodes install the packages the host OS lacks through the package proxy.
	if b.Env.Airgapped {
		err = b.stlog.Step("Ensure package proxy", b.EnsurePackageProxy)
		if err != nil {
			return fmt.Errorf("failed to ensure package proxy: %w", err)
		}
	}

	err = b.stlog.Step("Ensure hosts are configured", b.EnsureHostsConfigured)
	if err != nil {
		return fmt.Errorf("failed to ensure hosts are configured: %w", err)
	}

	if b.Env.RegistryType == RegistryTypeLocalContainer {
		err = b.stlog.Step("Ensure local container registry", b.EnsureLocalContainerRegistry)
		if err != nil {
			return fmt.Errorf("failed to ensure local container registry: %w", err)
		}
	}

	if b.Env.RegistryType == RegistryTypeGitHub {
		err = b.stlog.Step("Ensure GitHub access configured", b.EnsureGitHubAccessConfigured)
		if err != nil {
			return fmt.Errorf("failed to update install config: %w", err)
		}
	}

	if b.Env.WriteConfig {
		err = b.WritePrimaryDataCenterConfig()
		if err != nil {
			return err
		}
	}

	// Secondary data centers fall back to deriving their config and vault from the primary one,
	// so this has to run after the primary's secrets were generated above.
	for _, dc := range b.secondaryDCs() {
		err = b.stlog.Step(dc.StepName("Ensure install config"), func() error {
			return b.ensureInstallConfig(dc)
		})
		if err != nil {
			return fmt.Errorf("failed to ensure install config of data center %d: %w", dc.ID, err)
		}

		err = b.stlog.Step(dc.StepName("Ensure secrets"), func() error {
			return b.ensureSecrets(dc)
		})
		if err != nil {
			return fmt.Errorf("failed to ensure secrets of data center %d: %w", dc.ID, err)
		}

		err = b.stlog.Step(dc.StepName("Derive config and vault"), func() error {
			return b.seedSecondaryDataCenter(b.primaryDC(), dc)
		})
		if err != nil {
			return fmt.Errorf("failed to derive data center %d: %w", dc.ID, err)
		}

		if b.Env.WriteConfig {
			err = b.writeDataCenterConfig(dc)
			if err != nil {
				return err
			}
		}
	}

	err = b.stlog.Step("Ensure DNS records", b.EnsureDNSRecords)
	if err != nil {
		return fmt.Errorf("failed to ensure DNS records: %w", err)
	}

	if b.Env.InstallVersion != "" || b.Env.InstallLocal != "" {
		err = b.InstallK0sAndCodesphere()
		if err != nil {
			return err
		}
	}

	if b.Env.CreateTestUser {
		if err := b.createTestUser(); err != nil {
			log.Printf("warning: failed to create test user: %v", err)
		}
	}

	return nil
}

// createTestUser creates a test user in the shared PostgreSQL instance using the testuser package
// and logs the credentials. The user's team is homed in the primary data center.
func (b *Bootstrapper) createTestUser() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	if b.Env.PostgreSQLNode == nil {
		return fmt.Errorf("postgres node not found in bootstrap environment")
	}

	pgHost := b.Env.PostgreSQLNode.GetExternalIP()
	if pgHost == "" {
		return fmt.Errorf("postgres node has no external IP")
	}

	primary := b.primaryDC()
	if primary.InstallConfig == nil {
		return fmt.Errorf("install config not found in bootstrap environment")
	}

	pgPasswordSecret := primary.ConfigManager.GetVault().GetSecret(files.SecretPostgresPassword)
	if pgPasswordSecret == nil || pgPasswordSecret.Fields == nil {
		return fmt.Errorf("postgres admin password not found in vault")
	}

	pgPassword := pgPasswordSecret.Fields.Password

	result, err := testuser.CreateTestUser(testuser.CreateTestUserOpts{
		Host:         pgHost,
		Port:         testuser.DefaultPort,
		User:         testuser.DefaultUser,
		Password:     pgPassword,
		DBName:       testuser.DefaultDBName,
		SSLMode:      "require",
		DatacenterID: primary.ID,
		SeedAuthz:    primary.InstallConfig.Codesphere.Preview["openfga-authz"],
	})
	if err != nil {
		return fmt.Errorf("failed to create test user: %w", err)
	}

	testuser.LogAndPersistResult(result, b.Env.OmsWorkdir)

	return nil
}

// ValidateInput checks the environment configuration for invalid or conflicting options.
func (b *Bootstrapper) ValidateInput() error {
	if b.Env.GoogleACMEIssuer && b.Env.ACMEStaging {
		return fmt.Errorf("acme-staging cannot be combined with google-acme-issuer")
	}

	err := b.validateCodesphereOnly()
	if err != nil {
		return err
	}

	if err := b.validateBootstrapFiles(); err != nil {
		return err
	}

	for _, valuesFile := range b.Env.PCAppsValues {
		if !b.fw.Exists(valuesFile) {
			return fmt.Errorf("pc-apps values file not found at path: %s", valuesFile)
		}
	}

	err = b.validateInstallVersion()
	if err != nil {
		return err
	}

	err = b.validateVMProvisioningOptions()
	if err != nil {
		return err
	}

	err = b.validateGitHubParams()
	if err != nil {
		return err
	}

	err = b.validateRegistryParams()
	if err != nil {
		return err
	}

	err = b.validateGitProviderParams()
	if err != nil {
		return err
	}

	err = b.validateOidcParams()
	if err != nil {
		return err
	}

	err = b.validateExternalLokiParams()
	if err != nil {
		return err
	}

	err = b.validatePrometheusRemoteWriteParams()
	if err != nil {
		return err
	}

	err = b.validateClusterAdminEmail()
	if err != nil {
		return err
	}

	err = b.validateMultiDC()
	if err != nil {
		return err
	}

	return b.validateTelemetryExportParams()
}

// validateCodesphereOnly rejects a Codesphere-only install that has nothing to install, or that
// would upload a vault other than the jumpbox's: the bootstrap copies its vault to the jumpbox,
// and only the jumpbox's copy holds the kubeconfig "oms install k0s" added, which a
// Codesphere-only install does not add again.
func (b *Bootstrapper) validateCodesphereOnly() error {
	if !b.Env.InstallCodesphereOnly {
		return nil
	}

	if b.Env.InstallVersion == "" && b.Env.InstallLocal == "" {
		return fmt.Errorf("install-codesphere-only requires install-version or install-local")
	}

	if !b.Env.RecoverConfig {
		return fmt.Errorf("install-codesphere-only requires recover-config, so the install keeps the jumpbox's config and vault")
	}

	return nil
}

// validateMultiDC rejects flag combinations a multi-data-center bootstrap cannot satisfy.
func (b *Bootstrapper) validateMultiDC() error {
	if !b.Env.MultiDC {
		return nil
	}

	// A secondary data center's config and vault are derived from the primary's, which only
	// happens when configs are written.
	if !b.Env.WriteConfig {
		return fmt.Errorf("multi-dc requires write-config to be enabled")
	}

	// The data center IDs are derived (1 and 2) and drive the workspace hosting domains.
	if b.Env.DatacenterIDExplicit {
		return fmt.Errorf("datacenter-id cannot be combined with multi-dc, the IDs are derived")
	}

	// The k0s cluster is named codesphere-<datacenter name>, so both names must be set and
	// distinct. BuildDataCenters derives the second one by suffixing the first.
	if b.Env.DatacenterName == "" {
		return fmt.Errorf("datacenter-name is required with multi-dc")
	}

	// Every data center gets its own local config and vault, derived by suffixing these paths.
	for name, path := range map[string]string{
		"install-config": b.Env.InstallConfigPath,
		"secrets-file":   b.Env.SecretsFilePath,
	} {
		if path == "" {
			return fmt.Errorf("cannot derive a per-data-center path: %s is empty", name)
		}
	}

	return nil
}

func (b *Bootstrapper) validateClusterAdminEmail() error {
	if b.Env.ClusterAdminEmail == "" {
		return nil
	}

	// The email reaches the cluster via the install config, which is only
	// updated when the config is written.
	if !b.Env.WriteConfig {
		return fmt.Errorf("cluster admin email requires write-config to be enabled")
	}

	email, err := clusteradmin.NormalizeEmail(b.Env.ClusterAdminEmail)
	if err != nil {
		return fmt.Errorf("invalid cluster admin email: %w", err)
	}

	b.Env.ClusterAdminEmail = email

	return nil
}

// validateInstallVersion checks if the specified install version exists and contains the required installer artifact
func (b *Bootstrapper) validateInstallVersion() error {
	if b.Env.InstallLocal != "" {
		if b.Env.InstallVersion != "" || b.Env.InstallHash != "" {
			return fmt.Errorf("cannot specify both install-local and install-version/install-hash")
		}

		if !b.fw.Exists(b.Env.InstallLocal) {
			return fmt.Errorf("local installer package not found at path: %s", b.Env.InstallLocal)
		}

		return nil
	}

	if b.Env.InstallVersion == "" {
		return nil
	}

	build, err := b.PortalClient.GetBuild(portal.CodesphereProduct, b.codesphereVersionForPortal(), b.Env.InstallHash)
	if err != nil {
		return fmt.Errorf("failed to get codesphere package: %w", err)
	}

	// Persist the resolved hash so config, archive paths and registry mirroring
	// all refer to the same build when no hash was supplied.
	b.Env.InstallHash = build.Hash

	requiredFilename := InstallerArchiveName
	filenames := []string{}
	// Validate required file exists in package artifacts
	for _, artifact := range build.Artifacts {
		filenames = append(filenames, artifact.Filename)
		if artifact.Filename == requiredFilename {
			return nil
		}
	}

	return fmt.Errorf("specified package does not contain required installer artifact %s. Existing artifacts: %s", requiredFilename, strings.Join(filenames, ", "))
}

// validateGitProviderParams checks that git provider credentials are fully specified (both client ID and secret, or neither)
func (b *Bootstrapper) validateGitProviderParams() error {
	providers := []struct {
		name   string
		id     string
		secret string
	}{
		{"GitLab", b.Env.GitLabAppClientID, b.Env.GitLabAppClientSecret},
		{"Bitbucket", b.Env.BitbucketAppClientID, b.Env.BitbucketAppClientSecret},
		{"Azure DevOps", b.Env.AzureDevOpsAppClientID, b.Env.AzureDevOpsAppClientSecret},
	}

	for _, p := range providers {
		if p.id != "" && p.secret == "" {
			return fmt.Errorf("%s client ID is set but client secret is missing", p.name)
		}

		if p.secret != "" && p.id == "" {
			return fmt.Errorf("%s client secret is set but client ID is missing", p.name)
		}
	}

	return nil
}

// validateOidcParams checks that OIDC OAuth provider credentials are fully specified (all or none of issuer URL, client ID, client secret)
func (b *Bootstrapper) validateOidcParams() error {
	oidcParams := []string{b.Env.OidcIssuerURL, b.Env.OidcClientID, b.Env.OidcClientSecret}
	if slices.Contains(oidcParams, "") && strings.Join(oidcParams, "") != "" {
		return fmt.Errorf("OIDC OAuth provider credentials are not fully specified (all or none of OidcIssuerURL, OidcClientID, OidcClientSecret must be set)")
	}

	return nil
}

func (b *Bootstrapper) validateExternalLokiParams() error {
	if b.Env.ExternalLokiEndpoint != "" {
		return nil
	}

	if b.Env.ExternalLokiSecret != "" || b.Env.ExternalLokiUser != "" {
		return fmt.Errorf("external Loki endpoint is required when external Loki secret or user is set")
	}

	return nil
}

func (b *Bootstrapper) validatePrometheusRemoteWriteParams() error {
	if b.Env.PrometheusRemoteWriteURL != "" && (b.Env.PrometheusRemoteWriteUser == "" || b.Env.PrometheusRemoteWritePassword == "") {
		return fmt.Errorf("prometheus remote write username and password must both be set when remote write URL is specified")
	}

	if (b.Env.PrometheusRemoteWriteUser != "" || b.Env.PrometheusRemoteWritePassword != "") && b.Env.PrometheusRemoteWriteURL == "" {
		return fmt.Errorf("prometheus remote write URL is required when remote write username or password is set")
	}

	return nil
}

func (b *Bootstrapper) validateTelemetryExportParams() error {
	if b.Env.CentralOtelEndpoint != "" && b.Env.CentralOtelPassword == "" {
		return fmt.Errorf("central OTel password is required when central OTel endpoint is set")
	}

	if b.Env.CentralOtelUsername != "" && b.Env.CentralOtelPassword == "" {
		return fmt.Errorf("central OTel username is set but password is missing")
	}

	if b.Env.CentralOtelPassword != "" && b.Env.CentralOtelUsername == "" {
		return fmt.Errorf("central OTel password is set but username is missing")
	}

	return nil
}

// EnsureVPC creates the VPC network, subnet, router and NAT gateway of the project.
func (b *Bootstrapper) EnsureVPC() error {
	networkName := fmt.Sprintf("%s-vpc", b.Env.ProjectID)
	subnetName := fmt.Sprintf("%s-%s-subnet", b.Env.ProjectID, b.Env.Region)
	routerName := fmt.Sprintf("%s-router", b.Env.ProjectID)
	natName := fmt.Sprintf("%s-nat-gateway", b.Env.ProjectID)

	// Create VPC
	err := b.GCPClient.CreateVPC(b.Env.ProjectID, b.Env.Region, networkName, subnetName, routerName, natName)
	if err != nil {
		return fmt.Errorf("failed to ensure VPC: %w", err)
	}

	return nil
}

// EnsureFirewallRules creates the firewall rules required by the environment.
func (b *Bootstrapper) EnsureFirewallRules() error {
	network := fmt.Sprintf("projects/%s/global/networks/%s-vpc", b.Env.ProjectID, b.Env.ProjectID)

	rules := baseFirewallRules()
	if b.Env.DeploymentMode == files.DeploymentInCluster {
		rules = slices.DeleteFunc(rules, func(rule *computepb.Firewall) bool {
			return rule.GetName() == "allow-ingress-postgres"
		})
	}

	if b.Env.SingleVM {
		for _, rule := range rules {
			if rule.GetName() == "allow-ingress-web" {
				rule.Allowed[0].Ports = append(rule.Allowed[0].Ports, "2222")
			}
		}
	}

	err := b.createFirewallRules(network, rules)
	if err != nil {
		return err
	}

	return b.ensureAirgappedEgressRules(network)
}

// baseFirewallRules returns the firewall rules every installation gets, whatever its registry type.
func baseFirewallRules() []*computepb.Firewall {
	return []*computepb.Firewall{
		{
			Name:         protoString("allow-ssh-ext"),
			Direction:    protoString("INGRESS"),
			Priority:     protoInt32(1000),
			Allowed:      []*computepb.Allowed{{IPProtocol: protoString("tcp"), Ports: []string{"22"}}},
			SourceRanges: []string{"0.0.0.0/0"},
			TargetTags:   []string{"ssh"},
			Description:  protoString("Allow external SSH to Jumpbox"),
		},
		{
			Name:         protoString("allow-internal"),
			Direction:    protoString("INGRESS"),
			Priority:     protoInt32(1000),
			Allowed:      []*computepb.Allowed{{IPProtocol: protoString("all")}},
			SourceRanges: []string{vpcSubnetCIDR},
			Description:  protoString("Allow all internal traffic"),
		},
		{
			Name:              protoString("allow-all-egress"),
			Direction:         protoString("EGRESS"),
			Priority:          protoInt32(1000),
			Allowed:           []*computepb.Allowed{{IPProtocol: protoString("all")}},
			DestinationRanges: []string{"0.0.0.0/0"},
			Description:       protoString("Allow all egress"),
		},
		{
			Name:         protoString("allow-ingress-web"),
			Direction:    protoString("INGRESS"),
			Priority:     protoInt32(1000),
			Allowed:      []*computepb.Allowed{{IPProtocol: protoString("tcp"), Ports: []string{"80", "443"}}},
			SourceRanges: []string{"0.0.0.0/0"},
			Description:  protoString("Allow HTTP/HTTPS ingress"),
		},
		{
			Name:         protoString("allow-ingress-postgres"),
			Direction:    protoString("INGRESS"),
			Priority:     protoInt32(1000),
			Allowed:      []*computepb.Allowed{{IPProtocol: protoString("tcp"), Ports: []string{"5432"}}},
			SourceRanges: []string{"0.0.0.0/0"},
			TargetTags:   []string{"postgres"},
			Description:  protoString("Allow external access to PostgreSQL"),
		},
	}
}

// airgappedEgressRules returns the firewall rules that cut every VM but the jumpbox off from the
// internet. The deny applies to all VMs, so a VM type added later is air-gapped as well; the
// higher priority allows keep traffic inside the VPC and give the jumpbox its internet access.
// All of them take precedence over allow-all-egress.
func airgappedEgressRules() []*computepb.Firewall {
	return []*computepb.Firewall{
		{
			Name:              protoString(airgappedAllowJumpboxEgressRule),
			Direction:         protoString("EGRESS"),
			Priority:          protoInt32(800),
			Allowed:           []*computepb.Allowed{{IPProtocol: protoString("all")}},
			DestinationRanges: []string{"0.0.0.0/0"},
			TargetTags:        []string{jumpboxTag},
			Description:       protoString("Allow internet egress of the jumpbox, which hosts the local container registry"),
		},
		{
			Name:              protoString(airgappedAllowInternalEgressRule),
			Direction:         protoString("EGRESS"),
			Priority:          protoInt32(800),
			Allowed:           []*computepb.Allowed{{IPProtocol: protoString("all")}},
			DestinationRanges: []string{vpcSubnetCIDR},
			Description:       protoString("Allow egress of air-gapped VMs inside the VPC"),
		},
		{
			Name:      protoString("allow-google-apis-egress"),
			Direction: protoString("EGRESS"), Priority: protoInt32(800),
			Allowed:           []*computepb.Allowed{{IPProtocol: protoString("tcp"), Ports: []string{"443"}}},
			DestinationRanges: []string{"199.36.153.8/30"}, TargetTags: []string{"k0s"},
			Description: protoString("Allow cloud controller HTTPS to the private Google API VIP"),
		},
		{
			Name:              protoString(airgappedDenyEgressRule),
			Direction:         protoString("EGRESS"),
			Priority:          protoInt32(900),
			Denied:            []*computepb.Denied{{IPProtocol: protoString("all")}},
			DestinationRanges: []string{"0.0.0.0/0"},
			Description:       protoString("Simulate an air-gapped installation: block internet egress of all VMs but the jumpbox"),
		},
	}
}

// createFirewallRules creates the given rules in the project's VPC network.
func (b *Bootstrapper) createFirewallRules(network string, rules []*computepb.Firewall) error {
	for _, rule := range rules {
		rule.Network = protoString(network)

		err := b.GCPClient.CreateFirewallRule(b.Env.ProjectID, rule)
		if err != nil {
			return fmt.Errorf("failed to create %s firewall rule: %w", rule.GetName(), err)
		}
	}

	return nil
}

// ensureAirgappedEgressRules cuts all VMs but the jumpbox off from the internet for an airgapped
// installation. They keep reaching each other and the jumpbox inside the VPC, and the jumpbox keeps
// its internet access to download the package and mirror the images into its registry. Replies to
// inbound connections still pass, since GCP firewall rules are stateful. A local container registry
// alone does not cut the VMs off, as only airgapped installations stage the k0s airgap bundle.
// Without airgapping the rules are removed, so a re-run that switches it off can pull again.
func (b *Bootstrapper) ensureAirgappedEgressRules(network string) error {
	if b.Env.Airgapped {
		if err := b.GCPClient.EnsurePrivateGoogleAccess(b.Env.ProjectID, b.Env.Region, b.Env.ProjectID+"-vpc", b.Env.ProjectID+"-"+b.Env.Region+"-subnet"); err != nil {
			return fmt.Errorf("failed to configure private Google API access: %w", err)
		}

		return b.createFirewallRules(network, airgappedEgressRules())
	}

	// Delete the deny first, so the jumpbox and internal traffic are never blocked in between.
	for _, name := range []string{airgappedDenyEgressRule, airgappedAllowInternalEgressRule, airgappedAllowJumpboxEgressRule} {
		err := b.GCPClient.DeleteFirewallRule(b.Env.ProjectID, name)
		if err != nil {
			return fmt.Errorf("failed to delete %s firewall rule: %w", name, err)
		}
	}

	return nil
}

// EnsureGatewayIPAddresses reserves the static external IP addresses of every data center: the
// ingress controllers of its cluster (gateway and public gateway) and its SSH workspace proxy.
func (b *Bootstrapper) EnsureGatewayIPAddresses() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	for _, dc := range b.Env.DataCenters {
		if err := b.ensureGatewayIPAddresses(dc); err != nil {
			return err
		}
	}

	return nil
}

// ensureGatewayIPAddresses reserves one data center's static external IP addresses. Their names
// carry the data-center suffix, so the primary data center keeps the unsuffixed names.
func (b *Bootstrapper) ensureGatewayIPAddresses(dc *datacenter.DataCenter) error {
	var err error

	dc.GatewayIP, err = b.EnsureExternalIP("gateway" + dc.Suffix)
	if err != nil {
		return fmt.Errorf("failed to ensure gateway IP: %w", err)
	}

	dc.PublicGatewayIP, err = b.EnsureExternalIP("public-gateway" + dc.Suffix)
	if err != nil {
		return fmt.Errorf("failed to ensure public gateway IP: %w", err)
	}

	dc.SSHProxyIP, err = b.EnsureExternalIP("ssh-proxy" + dc.Suffix)
	if err != nil {
		return fmt.Errorf("failed to ensure ssh proxy IP: %w", err)
	}

	return nil
}

// EnsureExternalIP ensures that a static external IP address with the given name exists.
func (b *Bootstrapper) EnsureExternalIP(name string) (string, error) {
	desiredAddress := &computepb.Address{
		Name:        &name,
		AddressType: protoString("EXTERNAL"),
		Region:      &b.Env.Region,
	}

	// Figure out if address already exists and get IP
	address, err := b.GCPClient.GetAddress(b.Env.ProjectID, b.Env.Region, name)
	if err == nil && address != nil {
		return address.GetAddress(), nil
	}

	createdIP, err := b.GCPClient.CreateAddress(b.Env.ProjectID, b.Env.Region, desiredAddress)
	if err != nil && !IsAlreadyExistsError(err) {
		return "", fmt.Errorf("failed to create address %s: %w", name, err)
	}

	if createdIP != "" {
		return createdIP, nil
	}

	address, err = b.GCPClient.GetAddress(b.Env.ProjectID, b.Env.Region, name)

	if err == nil && address != nil {
		return address.GetAddress(), nil
	}

	return "", fmt.Errorf("failed to get address %s after creation", name)
}

// EnsureRootLoginEnabled enables root SSH login on all nodes.
func (b *Bootstrapper) EnsureRootLoginEnabled() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	for _, node := range b.allNodes() {
		err := b.stlog.Substep(fmt.Sprintf("Ensuring root login enabled on %s", node.GetName()), func() error {
			return b.ensureRootLoginEnabledInNode(node)
		})
		if err != nil {
			return fmt.Errorf("failed to enable root login on %s: %w", node.GetName(), err)
		}
	}

	return nil
}

const sshReadyTimeout = 5 * time.Minute

func (b *Bootstrapper) ensureRootLoginEnabledInNode(node *node.Node) error {
	err := node.NodeClient.WaitReady(node, sshReadyTimeout)
	if err != nil {
		return fmt.Errorf("timed out waiting for SSH service to start on %s: %w", node.GetName(), err)
	}

	hasRootLogin := node.HasRootLoginEnabled()
	if hasRootLogin {
		return nil
	}

	for i := range 3 {
		err := node.EnableRootLogin()
		if err == nil {
			break
		}

		if i == 2 {
			return fmt.Errorf("failed to enable root login on %s: %w", node.GetName(), err)
		}

		b.stlog.LogRetry()
		b.Time.Sleep(10 * time.Second)
	}

	return nil
}

// EnsureJumpboxConfigured configures SSH AcceptEnv on the jumpbox and ensures OMS and its dependencies are installed.
func (b *Bootstrapper) EnsureJumpboxConfigured() error {
	if !b.Env.Jumpbox.HasAcceptEnvConfigured() {
		err := b.Env.Jumpbox.ConfigureAcceptEnv()
		if err != nil {
			return fmt.Errorf("failed to configure AcceptEnv on jumpbox: %w", err)
		}
	}

	err := b.EnsureOmsInstalled()
	if err != nil {
		return fmt.Errorf("failed to ensure OMS is present on jumpbox: %w", err)
	}

	err = b.Env.Jumpbox.EnsureOmsDependencies()
	if err != nil {
		return fmt.Errorf("failed to ensure OMS dependencies on jumpbox: %w", err)
	}

	return nil
}

// EnsureOmsInstalled copies the local OMS binary to the jumpbox, or installs OMS there if it is missing.
func (b *Bootstrapper) EnsureOmsInstalled() (err error) {
	if b.Env.RemoteOmsBinaryPath != "" {
		err = b.Env.Jumpbox.NodeClient.CopyFile(b.Env.Jumpbox, b.Env.RemoteOmsBinaryPath, "/usr/local/bin/oms")
		if err != nil {
			return fmt.Errorf("failed to copy local OMS binary to jumpbox: %w", err)
		}

		err = b.Env.Jumpbox.RunSSHCommand("root", "chmod 0755 /usr/local/bin/oms")
		if err != nil {
			return fmt.Errorf("failed to make local OMS binary executable on jumpbox: %w", err)
		}

		return nil
	}

	if b.Env.Jumpbox.HasCommand("oms") {
		return nil
	}

	err = b.Env.Jumpbox.InstallOms()
	if err != nil {
		return fmt.Errorf("failed to install OMS on jumpbox: %w", err)
	}

	return nil
}

// EnsureHostsConfigured prepares the PostgreSQL and cluster nodes for the installation: package proxy,
// host packages, Docker, kernel settings and secrets directories.
func (b *Bootstrapper) EnsureHostsConfigured() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	allNodes := b.clusterNodes()
	if b.Env.PostgreSQLNode != nil {
		allNodes = append([]*node.Node{b.Env.PostgreSQLNode}, allNodes...)
	}

	for _, node := range allNodes {
		hostOSSettings, err := b.hostOSSettingsOf(node)
		if err != nil {
			return err
		}

		if err := b.ensureNodePackageProxy(node, hostOSSettings); err != nil {
			return fmt.Errorf("failed to ensure package proxy: %w", err)
		}

		if err := ensureHostPackages(node, hostOSSettings); err != nil {
			return fmt.Errorf("failed to ensure host packages: %w", err)
		}

		if err := b.ensureDocker(node, hostOSSettings); err != nil {
			return fmt.Errorf("failed to ensure Docker: %w", err)
		}

		if !node.HasInotifyWatchesConfigured() {
			err := node.ConfigureInotifyWatches()
			if err != nil {
				return fmt.Errorf("failed to configure inotify watches on %s: %w", node.GetName(), err)
			}
		}

		if !node.HasMemoryMapConfigured() {
			err := node.ConfigureMemoryMap()
			if err != nil {
				return fmt.Errorf("failed to configure memory map on %s: %w", node.GetName(), err)
			}
		}

		if err := ensureShortHostname(node); err != nil {
			return err
		}

		err = node.RunSSHCommand("root", "mkdir -p "+installerNodeSecretsDir)
		if err != nil {
			return fmt.Errorf("failed to create secrets directory on %s: %w", node.GetName(), err)
		}
	}

	// A secondary data center's secrets directory differs from the fixed path above, so create that
	// one too on its own nodes. Nodes belong to exactly one data center, so no node gets a foreign
	// data center's directory.
	for _, dc := range b.Env.DataCenters {
		if dc.SecretsDir == installerNodeSecretsDir {
			continue
		}

		for _, n := range append(append([]*node.Node{}, dc.ControlPlaneNodes...), dc.CephNodes...) {
			err := n.RunSSHCommand("root", "mkdir -p "+dc.SecretsDir)
			if err != nil {
				return fmt.Errorf("failed to create secrets directory on %s: %w", n.GetName(), err)
			}
		}
	}

	return nil
}

// ensureShortHostname sets the node's hostname to its VM name. Newer GCE images, such as Ubuntu
// 24.04, use the instance's internal FQDN, and k0s labels its etcd member with
// "k0s-ctrl-<hostname>", which exceeds the 63 characters of a label value once the project ID is
// long. cloud-init is told to keep the name across reboots.
func ensureShortHostname(n *node.Node) error {
	name := shellQuote(n.GetName())
	cmd := `[ "$(hostname)" = ` + name + ` ] || { hostnamectl set-hostname ` + name +
		` && mkdir -p /etc/cloud/cloud.cfg.d && printf 'preserve_hostname: true\n' > /etc/cloud/cloud.cfg.d/99-oms-hostname.cfg; }`

	if err := n.RunSSHCommand("root", cmd); err != nil {
		return fmt.Errorf("failed to set the hostname of %s: %w", n.GetName(), err)
	}

	return nil
}

// ensureHostPackages installs the packages the host OS lacks for Codesphere on the node. dnf and
// apt-get skip packages that are already installed, so this is safe to re-run.
func ensureHostPackages(n *node.Node, hostOSSettings hostOSSettings) error {
	if len(hostOSSettings.hostPackages) == 0 {
		return nil
	}

	for _, cmd := range hostOSSettings.installCommands(hostOSSettings.hostPackages) {
		err := n.RunSSHCommand("root", cmd)
		if err != nil {
			return fmt.Errorf("failed to install %s on %s: %w", strings.Join(hostOSSettings.hostPackages, ", "), n.GetName(), err)
		}
	}

	return nil
}

// ensureDocker installs and starts Docker on the node where the installer does not provide it.
// The installer's docker step only checks that Docker runs, so it has to be there before the
// installation starts. A node that already runs Docker is left alone, so a re-run neither needs the
// Docker repository to be reachable nor touches healthy hosts.
func (b *Bootstrapper) ensureDocker(n *node.Node, hostOSSettings hostOSSettings) error {
	if len(hostOSSettings.dockerInstallCommands) == 0 {
		return nil
	}

	if n.RunSSHCommand("root", hostOSSettings.dockerInstalledCommand) == nil {
		return nil
	}

	for _, cmd := range hostOSSettings.dockerInstallCommands {
		err := b.runDockerInstallCommand(n, cmd)
		if err != nil {
			return fmt.Errorf("failed to install Docker on %s: %w", n.GetName(), err)
		}
	}

	return nil
}

// runDockerInstallCommand retries RPM transaction lock contention caused by background
// updates. Other package failures and SSH transport errors fail immediately.
func (b *Bootstrapper) runDockerInstallCommand(n *node.Node, command string) error {
	deadline := b.Time.Now().Add(5 * time.Minute)

	for {
		err := n.RunSSHCommand("root", command)
		if err == nil {
			return nil
		}

		var exitErr *ssh.ExitError
		if !strings.HasPrefix(command, "dnf ") || !errors.As(err, &exitErr) ||
			!strings.Contains(err.Error(), "can't create transaction lock on ") ||
			!strings.Contains(err.Error(), "Resource temporarily unavailable") {
			return fmt.Errorf("docker installation command failed: %w", err)
		}

		if !b.Time.Now().Before(deadline) {
			return fmt.Errorf("RPM transaction lock remained busy for 5m: %w", err)
		}

		b.stlog.Logf("RPM transaction lock busy on %s; retrying Docker installation in 10s", n.GetName())
		b.Time.Sleep(10 * time.Second)
	}
}

// InstallK0sAndCodesphere configures k0s before installing Codesphere into every data center.
// A Codesphere-only install leaves k0s and its config script alone.
func (b *Bootstrapper) InstallK0sAndCodesphere() error {
	if b.Env.InstallCodesphereOnly {
		log.Printf("Warning: installing only Codesphere. k0s, PostgreSQL, Ceph and the database keep their current state, so installing an older version than the running one, e.g. for a rollback, can fail or leave the instance broken.")
	} else {
		err := b.EnsureK0s()
		if err != nil {
			return fmt.Errorf("failed to install k0s: %w", err)
		}
	}

	err := b.InstallCodesphere()
	if err != nil {
		return fmt.Errorf("failed to install Codesphere: %w", err)
	}

	return nil
}

// InstallCodesphere installs Codesphere into every data center from the shared jumpbox, in
// ascending data center order. The order matters: the primary data center's install creates the
// database, roles and schema that the secondary ones reuse.
func (b *Bootstrapper) InstallCodesphere() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	if err := b.ensureCodespherePackageOnJumpbox(); err != nil {
		return fmt.Errorf("failed to ensure Codesphere package on jumpbox: %w", err)
	}

	if err := b.CopyPCAppsValuesToJumpbox(); err != nil {
		return err
	}

	packageFilename := b.codespherePackageFilename()

	if b.Env.RegistryType == RegistryTypeLocalContainer {
		err := b.stlog.Step("Mirror package artifacts into the local registry", func() error {
			return b.mirrorPackageToLocalRegistry(packageFilename)
		})
		if err != nil {
			return fmt.Errorf("failed to mirror package artifacts into the local registry: %w", err)
		}
	}

	for _, dc := range b.Env.DataCenters {
		if err := b.ctx.Err(); err != nil {
			return fmt.Errorf("stopped before installing Codesphere in data center %d: %w", dc.ID, err)
		}

		err := b.stlog.Step(dc.StepName("Install Codesphere"), func() error {
			return b.runInstallCommand(dc, packageFilename)
		})
		if err != nil {
			return fmt.Errorf("failed to install Codesphere from jumpbox (data center %d): %w", dc.ID, err)
		}
	}

	return nil
}

func (b *Bootstrapper) codesphereVersionForPortal() string {
	return (files.CodespherePackageConfig{Version: b.Env.InstallVersion}).FormatVersionForPortal()
}

func (b *Bootstrapper) codespherePackageFilename() string {
	if b.Env.InstallLocal != "" {
		return "local-" + InstallerArchiveName
	}

	// oms on the jumpbox runs in /root without OMS_WORKDIR, so it finds the package in its default workdir.
	return filepath.Join(env.DefaultOmsWorkdir, portal.BuildPackageFilenameFromParts(b.codesphereVersionForPortal(), b.Env.InstallHash, InstallerArchiveName))
}

func (b *Bootstrapper) ensureCodespherePackageOnJumpbox() error {
	if b.Env.InstallLocal != "" {
		b.stlog.Logf("Copying local package %s to jumpbox...", b.Env.InstallLocal)

		err := b.Env.Jumpbox.NodeClient.CopyFile(b.Env.Jumpbox, b.Env.InstallLocal, "/root/"+b.codespherePackageFilename())
		if err != nil {
			return fmt.Errorf("failed to copy local install package to jumpbox: %w", err)
		}

		return nil
	}

	if b.Env.InstallVersion == "" {
		return errors.New("either install version or a local package must be specified to install Codesphere")
	}

	// Installation downloads from config itself. Only local-registry mirroring
	// needs the archive beforehand, because it runs before installation.
	if b.Env.RegistryType != RegistryTypeLocalContainer {
		return nil
	}

	if b.Env.InstallHash == "" {
		return fmt.Errorf("install hash must be set when install version is set")
	}

	b.stlog.Logf("Downloading Codesphere package...")
	downloadCmd := fmt.Sprintf("mkdir -p %[1]s && cd %[1]s && oms download package -f %[2]s -H %[3]s %[4]s",
		env.DefaultOmsWorkdir, InstallerArchiveName, b.Env.InstallHash, b.codesphereVersionForPortal())

	err := b.Env.Jumpbox.RunSSHCommand("root", downloadCmd)
	if err != nil {
		return fmt.Errorf("failed to download Codesphere package from jumpbox: %w", err)
	}

	return nil
}

func (b *Bootstrapper) runInstallCommand(dc *datacenter.DataCenter, packageFilename string) error {
	b.stlog.Logf("Installing Codesphere in data center %d...", dc.ID)

	if err := b.Env.Jumpbox.RunSSHCommand("root", b.InstallCommand(dc, packageFilename)); err != nil {
		return fmt.Errorf("failed to run install command: %w", err)
	}

	return nil
}

// InstallCommand returns the command that installs Codesphere into the given data center from
// the jumpbox. It is also printed for the operator when the bootstrap does not install itself.
func (b *Bootstrapper) InstallCommand(dc *datacenter.DataCenter, packageFilename string) string {
	packageArg := ""
	// Without a selected version this also renders the manual install command
	// with its package placeholder after an infrastructure-only bootstrap.
	if b.Env.InstallVersion == "" || b.Env.InstallLocal != "" {
		packageArg = " -p " + packageFilename
	}

	codesphereOnlyArg := ""
	if b.Env.InstallCodesphereOnly {
		codesphereOnlyArg = " --codesphere-only"
	}

	viaArgoCDArg := ""
	if b.Env.CodesphereViaArgoCD {
		viaArgoCDArg = " --codesphere-via-argocd"
	}

	// The jumpbox may reuse an OMS binary that defaults to running shared steps on a cluster host.
	return fmt.Sprintf("oms install codesphere --direct-connection=true -c %s -k %s --vault %s%s%s%s%s%s%s",
		dc.RemoteConfigPath, dc.RemoteAgeKeyPath(), dc.RemoteVaultPath(), packageArg,
		b.generateRegistryTrustArg(), b.generatePCAppsValuesArg(), b.generateSkipStepsArg(), codesphereOnlyArg, viaArgoCDArg)
}

// remotePCAppsValuesPath is where the i-th pc-apps values file is stored on the jumpbox. The index
// keeps files with the same name apart.
func remotePCAppsValuesPath(i int, localPath string) string {
	return fmt.Sprintf("%s/%d-%s", remotePCAppsValuesDir, i, filepath.Base(localPath))
}

// CopyPCAppsValuesToJumpbox copies the pc-apps values files to the jumpbox unchanged, so the
// install command can pass them on to the installer.
func (b *Bootstrapper) CopyPCAppsValuesToJumpbox() error {
	for i, valuesFile := range b.Env.PCAppsValues {
		remotePath := remotePCAppsValuesPath(i, valuesFile)
		b.stlog.Logf("Copying pc-apps values %s to jumpbox at %s...", valuesFile, remotePath)

		err := b.Env.Jumpbox.NodeClient.CopyFile(b.Env.Jumpbox, valuesFile, remotePath)
		if err != nil {
			return fmt.Errorf("failed to copy pc-apps values file %s to jumpbox: %w", valuesFile, err)
		}
	}

	return nil
}

func (b *Bootstrapper) generatePCAppsValuesArg() string {
	var arg strings.Builder
	for i, valuesFile := range b.Env.PCAppsValues {
		arg.WriteString(" --pc-apps-values " + remotePCAppsValuesPath(i, valuesFile))
	}

	return arg.String()
}

// generateRegistryTrustArg points the installation at the certificate authority of the local
// container registry, which EnsureLocalContainerRegistry leaves on the jumpbox. ArgoCD pulls the
// Helm charts from that registry and verifies its certificate inside its own containers, where the
// jumpbox's trust store does not reach.
func (b *Bootstrapper) generateRegistryTrustArg() string {
	if b.Env.RegistryType != RegistryTypeLocalContainer {
		return ""
	}

	arg := " --argo-registry-ca " + jumpboxRegistryCertFile
	if b.Env.DeploymentMode == files.DeploymentInCluster {
		// The parent Application reads this registry from Argo CD's repository Secret.
		arg += " --argo-registry-url " + b.Env.ContainerRegistryURL + installer.ChartsRepositoryPath
	}

	return arg
}

func (b *Bootstrapper) generateSkipStepsArg() string {
	// k0s is installed by OMS before the TypeScript installer runs, so the
	// TypeScript Kubernetes step must never run during GCP bootstrapping.
	skipSteps := []string{"kubernetes"}
	skipSteps = util.AppendUnique(skipSteps, b.Env.InstallSkipSteps...)

	skipSteps = util.AppendUnique(skipSteps, "load-container-images")

	if len(skipSteps) == 0 {
		return ""
	}

	return " -s " + strings.Join(skipSteps, ",")
}
