// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/bootstrap/datacenter"
	"github.com/codesphere-cloud/oms/internal/codesphere"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/util"
)

const remoteInstallConfigPath string = "/etc/codesphere/config.yaml"

// errRemoteConfigMissing reports that the jumpbox holds no config for a data center. Recovering
// a secondary data center tolerates this, since --multi-dc can add one to an existing project.
var errRemoteConfigMissing = errors.New("no install config found on the jumpbox")

// EnsureInstallConfig prepares the primary data center's install config. Secondary data centers
// are handled separately in Bootstrap, after the primary's secrets exist.
func (b *Bootstrapper) EnsureInstallConfig() error {
	err := b.ensureDataCenters()
	if err != nil {
		return err
	}

	err = b.ensureInstallConfig(b.primaryDC())
	if err != nil {
		return err
	}

	cfg := b.primaryDC().InstallConfig

	err = b.configureDeploymentMode(cfg)
	if err != nil {
		return err
	}

	err = b.validateAirgappedHostOSes()
	if err != nil {
		return err
	}

	if b.Env.InstallVersion == "" && b.Env.InstallLocal == "" && cfg != nil && cfg.Operations != nil && cfg.Operations.Codesphere.Version != "" {
		b.Env.InstallVersion = cfg.Operations.Codesphere.Version
		if b.Env.InstallHash == "" {
			b.Env.InstallHash = cfg.Operations.Codesphere.Hash
		}
		// Config is loaded after the initial validation. Validate the selected
		// package and installation credentials before provisioning infrastructure.
		return b.ValidateInput()
	}

	return nil
}

// ensureInstallConfig uses the data center's local config or recovers it from an existing
// jumpbox if desired. Else it applies the minimal profile to a new config.
func (b *Bootstrapper) ensureInstallConfig(dc *datacenter.DataCenter) error {
	// recovery will overwrite local config or create a new file
	if b.Env.RecoverConfig {
		err := b.recoverConfig(dc)
		if errors.Is(err, errRemoteConfigMissing) && !dc.IsPrimary() {
			// A secondary data center may not exist on the jumpbox yet, which is the case when
			// --multi-dc is used to add one to an existing single-DC project. Its config is
			// derived from the primary's instead.
			b.stlog.Logf("No config found on the jumpbox for data center %d, generating a new one", dc.ID)
		} else if err != nil {
			return fmt.Errorf("failed to recover config: %w", err)
		}
	}

	configExists := b.fw.Exists(dc.InstallConfigPath)
	if configExists {
		if err := b.loadVaultForConfigTemplating(dc); err != nil {
			return fmt.Errorf("failed to load vault templating: %w", err)
		}

		err := dc.ConfigManager.LoadInstallConfigFromFile(dc.InstallConfigPath)
		if err != nil {
			return fmt.Errorf("failed to load config file: %w", err)
		}

		dc.ExistingConfigUsed = true
		dc.InstallConfig = dc.ConfigManager.GetInstallConfig()
	} else if dc.IsPrimary() {
		err := dc.ConfigManager.ApplyProfile("minimal")
		if err != nil {
			return fmt.Errorf("failed to apply profile: %w", err)
		}

		dc.InstallConfig = dc.ConfigManager.GetInstallConfig()
	}
	// A secondary data center without a config of its own is left unset here, so
	// seedSecondaryDataCenter can derive it from the primary data center instead of the profile.

	if !dc.IsPrimary() {
		return nil
	}

	if err := b.loadInstallVault(dc.ConfigManager); err != nil {
		return err
	}

	if len(b.installInputPaths()) == 0 {
		return nil
	}

	if !configExists {
		if err := b.loadVaultForConfigTemplating(dc); err != nil {
			return err
		}
	}

	config, err := b.loadInstallInputs(*dc.InstallConfig, dc.ConfigManager)
	if err != nil {
		return err
	}

	dc.InstallConfig = &config
	dc.ConfigManager.SetInstallConfig(&config)

	return nil
}

func (b *Bootstrapper) loadVaultForConfigTemplating(dc *datacenter.DataCenter) error {
	if err := dc.ConfigManager.LoadVaultFromFileOrCreate(dc.SecretsFilePath); err != nil {
		return fmt.Errorf("failed to load vault from file: %w", err)
	}

	if dc.IsPrimary() {
		return b.loadInstallVault(dc.ConfigManager)
	}

	return nil
}

// recoverConfig downloads the config and secrets from the jumpbox if it exists.
// Since recovery is done when the project or VMs are not ensured, we need to search for the jumpbox IP first.
// Returns an error if project or jumpbox does not exist or downloading fails.
func (b *Bootstrapper) recoverConfig(dc *datacenter.DataCenter) error {
	existingProject, err := b.GCPClient.GetProjectByName(b.Env.FolderID, b.Env.ProjectName)
	if err != nil {
		return fmt.Errorf("failed to find gcp project for config recovery: %w", err)
	}

	b.Env.ProjectID = existingProject.ProjectId

	jumpbox, err := b.GetNodeByName("jumpbox")
	if err != nil {
		return fmt.Errorf("failed to find jumpbox node for config recovery: %w", err)
	}

	b.Env.Jumpbox = jumpbox

	// Only a secondary data center may legitimately be absent from the jumpbox, so only there is
	// it worth probing first; the primary's missing config stays a download failure.
	if !dc.IsPrimary() && !b.Env.Jumpbox.NodeClient.HasFile(jumpbox, dc.RemoteConfigPath) {
		return fmt.Errorf("%w at %s", errRemoteConfigMissing, dc.RemoteConfigPath)
	}

	err = b.Env.Jumpbox.NodeClient.DownloadFile(jumpbox, dc.RemoteConfigPath, dc.InstallConfigPath)
	if err != nil {
		return fmt.Errorf("failed to download install config from jumpbox: %w", err)
	}

	err = b.recoverVault(dc)
	if err != nil {
		return fmt.Errorf("failed to recover vault: %w", err)
	}

	return nil
}

// recoverVault unencrypts the secrets file on the jumpbox and download the file to the local destination
func (b *Bootstrapper) recoverVault(dc *datacenter.DataCenter) error {
	vaultCopyPath := fmt.Sprintf("/tmp/prod%s.vault.yaml", dc.Suffix)
	defer func() {
		err := b.Env.Jumpbox.RunSSHCommand("root", "rm -f "+vaultCopyPath)
		if err != nil {
			b.stlog.Logf("failed to remove unencrypted vault file for recovery: %s", err.Error())
		}
	}()

	err := b.decryptVault(dc, vaultCopyPath)
	if err != nil {
		return fmt.Errorf("failed to create decrypted vault for recovery: %w", err)
	}

	err = b.Env.Jumpbox.NodeClient.DownloadFile(b.Env.Jumpbox, vaultCopyPath, dc.SecretsFilePath)
	if err != nil {
		return fmt.Errorf("failed to download secrets file from jumpbox: %w", err)
	}

	return nil
}

// UpdateInstallConfig applies the environment to the primary data center's install config and
// vault, writes both locally and uploads them to the jumpbox. Secondary data centers go through
// updateInstallConfig directly, after their config and vault have been derived from the primary's.
func (b *Bootstrapper) UpdateInstallConfig() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	return b.updateInstallConfig(b.primaryDC())
}

// CodesphereRegistryName is the name of the Codesphere registry in additionalRegistries, which
// also prefixes its vault entries.
const CodesphereRegistryName = files.CodesphereRegistryName

// CodesphereRegistryUsername is the user every installation logs in to the Codesphere registry
// with; the OMS portal API key is its password.
const CodesphereRegistryUsername = "oms-gcp-bootstrap@codesphere.com"

// applyCodesphereRegistry adds the Codesphere registry to additionalRegistries and its
// credentials to the vault. Every installation logs in to the Codesphere registry, so both the
// registry and its password must be given. The username is always 'oms-gcp-bootstrap@codesphere.com'.
func (b *Bootstrapper) applyCodesphereRegistry(dc *datacenter.DataCenter) error {
	if b.Env.CodesphereRegistry == "" {
		return fmt.Errorf("codesphere registry is not set")
	}

	if b.Env.CodesphereRegistryPassword == "" {
		return fmt.Errorf("codesphere registry password is not set")
	}

	dc.InstallConfig.SetAdditionalRegistry(files.AdditionalRegistryConfig{
		Name:     CodesphereRegistryName,
		Registry: b.Env.CodesphereRegistry,
	})

	vault := dc.ConfigManager.GetVault()
	vault.SetSecret(files.SecretEntry{
		Name:   files.AdditionalRegistryUsernameSecret(CodesphereRegistryName),
		Fields: &files.SecretFields{Password: CodesphereRegistryUsername},
	})
	vault.SetSecret(files.SecretEntry{
		Name:   files.AdditionalRegistryPasswordSecret(CodesphereRegistryName),
		Fields: &files.SecretFields{Password: b.Env.CodesphereRegistryPassword},
	})

	return nil
}

func (b *Bootstrapper) updateInstallConfig(dc *datacenter.DataCenter) error {
	if b.Env.InstallVersion != "" {
		dc.InstallConfig.SetCodespherePackage(b.Env.InstallVersion, b.Env.InstallHash)
	}
	// Update install config with necessary values
	dc.InstallConfig.Datacenter = datacenterConfig(dc)
	// Each data center reads and writes its own vault. The installer resolves the vault from
	// secrets.baseDir, so sharing a directory would let one data center's ceph and kubernetes
	// steps overwrite another's credentials.
	dc.InstallConfig.Secrets.BaseDir = dc.SecretsDir
	if b.Env.ContainerRegistryURL != "" {
		dc.InstallConfig.Registry.Server = b.Env.ContainerRegistryURL
	}

	if b.Env.RegistryUsername != "" || b.Env.RegistryPassword != "" {
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: b.Env.RegistryUsername}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: b.Env.RegistryPassword}})
	}

	dc.InstallConfig.Registry.LoadContainerImages = false

	dc.InstallConfig.Registry.ReplaceImagesInBom = b.Env.RegistryType != RegistryTypeGitHub
	if err := b.applyCodesphereRegistry(dc); err != nil {
		return fmt.Errorf("failed to apply codesphere registry: %w", err)
	}

	// The pc-applications chart pulls the chart of every application it creates from
	// chartsRegistry and defaults it to GHCR. Only a local container registry is filled with the
	// package's artifacts, so only it can serve those charts as well. The bootstrap owns that
	// registry's address and rewrites registry.server on every run, so chartsRegistry follows it
	// too: a value kept from an earlier run would still name a previous jumpbox's IP.
	if b.Env.RegistryType == RegistryTypeLocalContainer {
		if dc.InstallConfig.PcApps == nil {
			dc.InstallConfig.PcApps = files.ChartValues{}
		}

		chartsRegistry, err := installer.ChartRegistryURL(dc.InstallConfig.Registry.Server)
		if err != nil {
			return fmt.Errorf("resolving pc-apps chart registry: %w", err)
		}

		if existing, _ := dc.InstallConfig.PcApps["chartsRegistry"].(string); existing != "" && existing != chartsRegistry {
			b.stlog.Logf("Replacing pcApps.chartsRegistry %s from the install config with the local registry at %s", existing, chartsRegistry)
		}

		dc.InstallConfig.PcApps["chartsRegistry"] = chartsRegistry
	}

	previousPrimaryIP, previousPrimaryHostname := b.applyPostgresConfig(dc)
	b.applyDataCenterTopology(dc)

	if !dc.InstallConfig.InCluster() {
		configureExternalCeph(dc)
	}

	dc.InstallConfig.Kubernetes = files.KubernetesConfig{
		MaxPods:             dc.InstallConfig.Kubernetes.MaxPods,
		ManagedByCodesphere: true,
		APIServerHost:       dc.ControlPlaneNodes[0].GetInternalIP(),
		ControlPlanes: []files.K8sNode{
			{
				IPAddress: dc.ControlPlaneNodes[0].GetInternalIP(),
			},
		},
		Workers: []files.K8sNode{
			{
				IPAddress: dc.ControlPlaneNodes[0].GetInternalIP(),
			},

			{
				IPAddress: dc.ControlPlaneNodes[1].GetInternalIP(),
			},
			{
				IPAddress: dc.ControlPlaneNodes[2].GetInternalIP(),
			},
		},
	}

	dc.InstallConfig.Cluster.Kyverno = &files.KyvernoConfig{
		Enabled: false,
	}

	dc.InstallConfig.Cluster.Gateway.ServiceType = "LoadBalancer"
	dc.InstallConfig.Cluster.Gateway.Annotations = map[string]string{
		"cloud.google.com/load-balancer-ipv4": dc.GatewayIP,
	}
	dc.InstallConfig.Cluster.PublicGateway.ServiceType = "LoadBalancer"
	dc.InstallConfig.Cluster.PublicGateway.Annotations = map[string]string{
		"cloud.google.com/load-balancer-ipv4": dc.PublicGatewayIP,
	}

	// Set the reserved IP when Helm creates the service, before the cloud controller
	// sees it. Support both ingress-nginx and the Gateway API chart services.
	dc.InstallConfig.Cluster.Gateway.Override = gatewayIPOverride(dc.InstallConfig.Cluster.Gateway.Override, dc.GatewayIP)
	dc.InstallConfig.Cluster.PublicGateway.Override = gatewayIPOverride(dc.InstallConfig.Cluster.PublicGateway.Override, dc.PublicGatewayIP)

	b.applyPcAppsDefaults(dc)
	b.applyManagedServiceDefaults(dc)

	if err := b.applyCertificateConfig(dc); err != nil {
		return err
	}

	// The platform is served from one domain shared by all data centers, while workspaces and
	// custom domains resolve to the data center hosting them.
	dc.InstallConfig.Codesphere.Domain = "cs." + b.Env.BaseDomain
	dc.InstallConfig.Codesphere.WorkspaceHostingBaseDomain = dc.WorkspaceHostingBaseDomain

	dc.InstallConfig.Codesphere.CustomDomains = files.CustomDomainsConfig{
		CNameBaseDomain: dc.WorkspaceHostingBaseDomain,
	}
	// Custom domains' A records point to the public gateway, like the workspace domain does. The
	// k0s nodes have no external IP, so they cannot serve as the public IP.
	if dc.PublicGatewayIP == "" {
		return fmt.Errorf("data center %d has no public gateway IP for codesphere.publicIp", dc.ID)
	}

	dc.InstallConfig.Codesphere.PublicIP = dc.PublicGatewayIP

	dc.InstallConfig.Codesphere.DNSServers = []string{"8.8.8.8"}
	dc.InstallConfig.Codesphere.DeployConfig = bootstrap.DefaultCodesphereDeployConfig()
	dc.InstallConfig.Codesphere.Plans = bootstrap.DefaultCodespherePlans()

	dc.InstallConfig.Codesphere.GitProviders = &files.GitProvidersConfig{}
	if b.Env.GitHubAppName != "" && b.Env.GitHubAppClientID != "" && b.Env.GitHubAppClientSecret != "" {
		dc.InstallConfig.Codesphere.GitProviders.GitHub = &files.GitProviderConfig{
			Enabled: true,
			URL:     "https://github.com",
			API: files.APIConfig{
				BaseURL: "https://api.github.com",
			},
			OAuth: files.OAuthConfig{
				Issuer:                "https://github.com",
				AuthorizationEndpoint: "https://github.com/login/oauth/authorize",
				TokenEndpoint:         "https://github.com/login/oauth/access_token",
				ClientAuthMethod:      "client_secret_post",
				RedirectURI:           "https://cs." + b.Env.BaseDomain + "/ide/auth/github/callback",
				InstallationURI:       "https://github.com/apps/" + b.Env.GitHubAppName + "/installations/new",
			},
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretGithubAppsClientID, Fields: &files.SecretFields{Password: b.Env.GitHubAppClientID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretGithubAppsClientSecret, Fields: &files.SecretFields{Password: b.Env.GitHubAppClientSecret}})
	}

	if b.Env.GitLabAppClientID != "" && b.Env.GitLabAppClientSecret != "" {
		dc.InstallConfig.Codesphere.GitProviders.GitLab = &files.GitProviderConfig{
			Enabled: true,
			URL:     "https://gitlab.com",
			API: files.APIConfig{
				BaseURL: "https://gitlab.com",
			},
			OAuth: files.OAuthConfig{
				Issuer:                "https://gitlab.com",
				AuthorizationEndpoint: "https://gitlab.com/oauth/authorize",
				TokenEndpoint:         "https://gitlab.com/oauth/token",
				ClientAuthMethod:      "client_secret_post",
				RedirectURI:           "https://cs." + b.Env.BaseDomain + "/ide/auth/gitlab/callback",
			},
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretGitlabAppClientID, Fields: &files.SecretFields{Password: b.Env.GitLabAppClientID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretGitlabAppClientSecret, Fields: &files.SecretFields{Password: b.Env.GitLabAppClientSecret}})
	}

	if b.Env.BitbucketAppClientID != "" && b.Env.BitbucketAppClientSecret != "" {
		dc.InstallConfig.Codesphere.GitProviders.Bitbucket = &files.GitProviderConfig{
			Enabled: true,
			URL:     "https://bitbucket.org",
			API: files.APIConfig{
				BaseURL: "https://api.bitbucket.org/2.0",
			},
			OAuth: files.OAuthConfig{
				Issuer:                "https://bitbucket.org",
				AuthorizationEndpoint: "https://bitbucket.org/site/oauth2/authorize",
				TokenEndpoint:         "https://bitbucket.org/site/oauth2/access_token",
				ClientAuthMethod:      "client_secret_post",
				RedirectURI:           "https://cs." + b.Env.BaseDomain + "/ide/auth/bitbucket/callback",
			},
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretBitbucketAppsClientID, Fields: &files.SecretFields{Password: b.Env.BitbucketAppClientID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretBitbucketAppsClientSecret, Fields: &files.SecretFields{Password: b.Env.BitbucketAppClientSecret}})
	}

	if b.Env.AzureDevOpsAppClientID != "" && b.Env.AzureDevOpsAppClientSecret != "" {
		dc.InstallConfig.Codesphere.GitProviders.AzureDevOps = &files.GitProviderConfig{
			Enabled: true,
			URL:     "https://dev.azure.com",
			API: files.APIConfig{
				BaseURL: "https://dev.azure.com",
			},
			OAuth: files.OAuthConfig{
				Issuer:                "https://login.microsoftonline.com/common/v2.0",
				AuthorizationEndpoint: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
				TokenEndpoint:         "https://login.microsoftonline.com/common/oauth2/v2.0/token",
				ClientAuthMethod:      "client_secret_post",
				RedirectURI:           "https://cs." + b.Env.BaseDomain + "/ide/auth/azure-dev-ops/callback",
				Scope:                 "openid offline_access https://app.vssps.visualstudio.com/vso.code_full",
			},
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretAzureDevOpsAppClientID, Fields: &files.SecretFields{Password: b.Env.AzureDevOpsAppClientID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretAzureDevOpsAppClientSecret, Fields: &files.SecretFields{Password: b.Env.AzureDevOpsAppClientSecret}})
	}

	if b.Env.OidcIssuerURL != "" && b.Env.OidcClientID != "" && b.Env.OidcClientSecret != "" {
		name := b.Env.OidcProviderName
		if name == "" {
			name = files.DefaultOidcProviderName
		}

		dc.InstallConfig.Codesphere.OAuth = &files.OAuthProvidersConfig{
			Oidc: &files.OidcOAuthProvider{
				Type:      "oidc",
				Enabled:   true,
				Name:      name,
				IssuerURL: b.Env.OidcIssuerURL,
				Scopes:    []string{"openid", "profile", "email"},
			},
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretOidcClientID, Fields: &files.SecretFields{Password: b.Env.OidcClientID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretOidcClientSecret, Fields: &files.SecretFields{Password: b.Env.OidcClientSecret}})
	}

	if b.Env.CentralOtelPassword != "" || b.Env.LocalTraceEndpoint != "" {
		dc.InstallConfig.Codesphere.TelemetryExport = &files.TelemetryExport{
			RemoteEndpoint: b.Env.CentralOtelEndpoint,
			RemoteExport:   b.Env.CentralOtelPassword != "",
			Traces:         b.Env.LocalTraceEndpoint != "",
			TraceEndpoint:  b.Env.LocalTraceEndpoint,
			SpanMetrics:    b.Env.CentralOtelSpanMetrics,
		}
	}

	dc.InstallConfig.Codesphere.Internal = b.Env.InternalFlags
	dc.InstallConfig.Codesphere.Preview = util.StringSliceToBoolMap(b.Env.PreviewFlags)
	dc.InstallConfig.Codesphere.Features = util.StringSliceToBoolMap(b.Env.FeatureFlags)
	// Only set when the flag is provided so a recovered config keeps its value on re-runs.
	if b.Env.ClusterAdminEmail != "" {
		dc.InstallConfig.Codesphere.ClusterAdminEmail = b.Env.ClusterAdminEmail
	}

	b.applyExternalLokiConfig(dc)
	b.applyPrometheusRemoteWriteConfig(dc)
	b.applyOpenfgaBackupConfig(dc)

	// Secret generation is idempotent and also backfills secrets introduced after an existing
	// vault was created (for example the auth keys required by the ArgoCD pre-step). For a
	// secondary data center it is what regenerates the secrets dropped from the seeded vault: the
	// sentinels stop everything except its own ingress CA and cephadm key from being touched.
	if err := dc.ConfigManager.GenerateSecrets(secrets.DefaultSSHKeyType); err != nil {
		return fmt.Errorf("failed to generate secrets: %w", err)
	}

	if dc.ExistingConfigUsed {
		if err := b.regeneratePostgresCerts(dc, previousPrimaryIP, previousPrimaryHostname); err != nil {
			return err
		}
	}

	if !dc.IsPrimary() {
		if err := b.verifySecondaryDataCenterSecrets(b.primaryDC(), dc); err != nil {
			return err
		}
	}

	if b.Env.CentralOtelUsername != "" && b.Env.CentralOtelPassword != "" {
		if dc.InstallConfig.Cluster.Monitoring == nil {
			dc.InstallConfig.Cluster.Monitoring = &files.MonitoringConfig{}
		}

		dc.InstallConfig.Cluster.Monitoring.CentralOtelExport = &files.CentralOtelConfig{
			Enabled:  true,
			Username: b.Env.CentralOtelUsername,
			Password: b.Env.CentralOtelPassword,
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretCentralOtelCreds, Fields: &files.SecretFields{Username: b.Env.CentralOtelUsername, Password: b.Env.CentralOtelPassword}})
	}

	if b.Env.OpenBaoURI != "" {
		dc.InstallConfig.Codesphere.OpenBao = &files.OpenBaoConfig{
			Engine: b.Env.OpenBaoEngine,
			URI:    b.Env.OpenBaoURI,
			User:   b.Env.OpenBaoUser,
		}
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretOpenBaoPassword, Fields: &files.SecretFields{Password: b.Env.OpenBaoPassword}})
	}

	if err := dc.ConfigManager.WriteInstallConfig(dc.InstallConfigPath, true); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	if err := dc.ConfigManager.WriteVault(dc.SecretsFilePath, true); err != nil {
		return fmt.Errorf("failed to write vault file: %w", err)
	}

	return b.copyConfigAndVaultToJumpbox(dc)
}

func (b *Bootstrapper) copyConfigAndVaultToJumpbox(dc *datacenter.DataCenter) error {
	vaultTransferPath, err := b.vaultTransferPath(dc)
	if err != nil {
		return err
	}

	// CopyFile creates the destination directory, so a secondary data center's secrets
	// directory does not need to exist yet.
	if err := b.Env.Jumpbox.NodeClient.CopyFile(b.Env.Jumpbox, dc.InstallConfigPath, dc.RemoteConfigPath); err != nil {
		return fmt.Errorf("failed to copy install config to jumpbox: %w", err)
	}

	if err := b.Env.Jumpbox.NodeClient.CopyFile(b.Env.Jumpbox, vaultTransferPath, dc.RemoteVaultPath()); err != nil {
		return fmt.Errorf("failed to copy secrets file to jumpbox: %w", err)
	}

	return nil
}

// vaultTransferPath returns the local vault file to upload to the jumpbox. An encrypted vault is
// uploaded as a plaintext copy, which the jumpbox re-encrypts with its own key; the copy is
// recorded for removeVaultTransferCopy. The format is detected per data center, since a primary
// and a secondary vault may differ.
func (b *Bootstrapper) vaultTransferPath(dc *datacenter.DataCenter) (string, error) {
	encrypted, err := vault.IsEncryptedFile(b.fw, dc.SecretsFilePath)
	if err != nil {
		return "", fmt.Errorf("failed to detect vault type of data center %d: %w", dc.ID, err)
	}

	if !encrypted {
		return dc.SecretsFilePath, nil
	}

	transferPath, err := b.fw.CreateTemp(filepath.Dir(dc.SecretsFilePath), filepath.Base(dc.SecretsFilePath)+".plain*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary vault transfer file: %w", err)
	}

	b.vaultTransferCopy = transferPath

	if err := dc.ConfigManager.WriteUnencryptedVault(transferPath, true); err != nil {
		return "", errors.Join(
			fmt.Errorf("failed to write unencrypted vault for jumpbox transfer: %w", err),
			b.removeVaultTransferCopy(),
		)
	}

	return transferPath, nil
}

// removeVaultTransferCopy reports a failed removal because the file holds every secret in the clear.
func (b *Bootstrapper) removeVaultTransferCopy() error {
	transferPath := b.vaultTransferCopy
	if transferPath == "" {
		return nil
	}

	b.vaultTransferCopy = ""

	if err := b.fw.Remove(transferPath); err != nil {
		return fmt.Errorf("failed to remove unencrypted vault transfer file %s: %w", transferPath, err)
	}

	return nil
}

// applyCertificateConfig uses the existing ingress CA for airgapped installations.
// Connected installations use ACME, including the DNS-01
// solver override for Cloud DNS and, when the Google ACME issuer is used, the
// Google Public CA EAB credentials for the default and the custom-domains ACME
// accounts.
func (b *Bootstrapper) applyCertificateConfig(dc *datacenter.DataCenter) error {
	if b.Env.Airgapped {
		dc.InstallConfig.Codesphere.CertIssuer = &files.CertIssuerConfig{Type: files.CertIssuerTypeSelfSigned}
		dc.InstallConfig.Cluster.Certificates.Override = util.DeepMergeMaps(dc.InstallConfig.Cluster.Certificates.Override, files.ChartOverride{
			"issuers": files.ChartOverride{
				"acme":            files.ChartOverride{"enabled": false},
				"letsEncryptHttp": files.ChartOverride{"enabled": false},
			},
		})

		return nil
	}

	dnsProject := b.Env.DNSProjectID
	if dnsProject == "" {
		dnsProject = b.Env.ProjectID
	}

	dc.InstallConfig.Cluster.Certificates.Override = map[string]interface{}{
		"issuers": map[string]interface{}{
			"letsEncryptHttp": map[string]interface{}{
				"enabled": !b.Env.GoogleACMEIssuer,
			},
			"acme": map[string]interface{}{
				"dnsSolver": map[string]interface{}{
					"config": map[string]interface{}{
						"cloudDNS": map[string]interface{}{
							"project": dnsProject,
						},
					},
				},
			},
		},
	}

	acmeConfig := &files.ACMEConfig{
		Email:  "oms-testing@" + b.Env.BaseDomain,
		Server: "https://acme-v02.api.letsencrypt.org/directory",
	}
	if b.Env.ACMEStaging {
		acmeConfig.Server = "https://acme-staging-v02.api.letsencrypt.org/directory"
	}

	if b.Env.GoogleACMEIssuer {
		keyID, b64MacKey, err := b.GCPClient.CreatePublicCAExternalAccountKey(b.Env.ProjectID)
		if err != nil {
			return fmt.Errorf("failed to obtain Google Public CA EAB credentials: %w", err)
		}

		customDomainsKeyID, customDomainsB64MacKey, err := b.GCPClient.CreatePublicCAExternalAccountKey(b.Env.ProjectID)
		if err != nil {
			return fmt.Errorf("failed to obtain Google Public CA EAB credentials for custom domains: %w", err)
		}

		if customDomainsKeyID == keyID {
			return fmt.Errorf("google Public CA returned the same EAB key ID for the default and custom-domains ACME accounts")
		}

		acmeConfig.Server = "https://dv.acme-v02.api.pki.goog/directory"
		acmeConfig.EABKeyID = keyID
		acmeConfig.CustomDomainsEABKeyID = customDomainsKeyID

		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretAcmeEabMacKey, Fields: &files.SecretFields{Password: b64MacKey}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretAcmeCustomDomainsEabMacKey, Fields: &files.SecretFields{Password: customDomainsB64MacKey}})
	}

	dc.InstallConfig.Codesphere.CertIssuer = &files.CertIssuerConfig{
		Type: "acme",
		Acme: acmeConfig,
	}

	return nil
}

// datacenterConfig describes a data center the way the install config does. All data centers of a
// bootstrapped instance live in the same GCP region, so city and country code are the same for all
// of them.
func datacenterConfig(dc *datacenter.DataCenter) files.DatacenterConfig {
	return files.DatacenterConfig{
		ID:          dc.ID,
		Name:        dc.Name,
		City:        "Karlsruhe",
		CountryCode: "DE",
	}
}

// applyDataCenterTopology tells the platform about every data center of the installation. Without
// it, the installer defaults the list to the local data center, so each data center of a multi-DC
// instance would render as a single-data-center one. The list is identical in every data center's
// config; dataCenter stays the local one, so the platform still knows which data center it runs in.
//
// A single data center keeps the list unset and relies on the installer's default, so its config is
// unchanged from what OMS has always written.
func (b *Bootstrapper) applyDataCenterTopology(dc *datacenter.DataCenter) {
	if len(b.Env.DataCenters) < 2 {
		return
	}

	all := make([]files.DatacenterConfig, 0, len(b.Env.DataCenters))
	for _, other := range b.Env.DataCenters {
		all = append(all, datacenterConfig(other))
	}

	dc.InstallConfig.DataCenters = all
	// Clients land in the primary data center, which is also the one cs.<base-domain> resolves to.
	dc.InstallConfig.DefaultDataCenterID = b.primaryDC().ID

	b.dropAvailableDataCentersOverride(dc)
}

// dropAvailableDataCentersOverride removes the chart override OMS used to write before the
// installer supported dataCenters in the config. A recovered config may still carry it, where it
// would shadow the list above with a bare ID list. Any other override content is left alone.
func (b *Bootstrapper) dropAvailableDataCentersOverride(dc *datacenter.DataCenter) {
	global, ok := dc.InstallConfig.Codesphere.Override["global"].(map[string]interface{})
	if !ok {
		return
	}

	delete(global, "availableDataCenters")

	if len(global) == 0 {
		delete(dc.InstallConfig.Codesphere.Override, "global")
	}

	if len(dc.InstallConfig.Codesphere.Override) == 0 {
		dc.InstallConfig.Codesphere.Override = nil
	}
}

func configureExternalCeph(dc *datacenter.DataCenter) {
	dc.InstallConfig.Ceph.CsiKubeletDir = "/var/lib/k0s/kubelet"
	// All data centers share the project's subnet; their Ceph clusters stay separate because
	// each has its own hosts, monitors and FSID.
	dc.InstallConfig.Ceph.NodesSubnet = vpcSubnetCIDR
	dc.InstallConfig.Ceph.Hosts = []files.CephHost{
		{
			Hostname:  dc.CephNodes[0].GetName(),
			IsMaster:  true,
			IPAddress: dc.CephNodes[0].GetInternalIP(),
		},
		{
			Hostname:  dc.CephNodes[1].GetName(),
			IPAddress: dc.CephNodes[1].GetInternalIP(),
		},
		{
			Hostname:  dc.CephNodes[2].GetName(),
			IPAddress: dc.CephNodes[2].GetInternalIP(),
		},
	}
	dc.InstallConfig.Ceph.OSDs = []files.CephOSD{
		{
			SpecID: "default",
			Placement: files.CephPlacement{
				HostPattern: "*",
			},
			DataDevices: files.CephDataDevices{
				Size:  "50G:",
				Limit: 1,
			},
			DBDevices: files.CephDBDevices{
				Size:  "10G:50G",
				Limit: 1,
			},
		},
	}
}

// applyPostgresConfig points the data center at its PostgreSQL server. The primary data center
// installs the server on its own node; every other data center connects to that same server as
// an external one and skips the postgres install step.
//
// Returns the primary IP and hostname the config held before, so regeneratePostgresCerts can
// tell whether the server's identity changed.
func (b *Bootstrapper) applyPostgresConfig(dc *datacenter.DataCenter) (previousIP, previousHostname string) {
	if dc.InstallConfig.InCluster() {
		return "", ""
	}

	if dc.ExternalPostgres {
		dc.InstallConfig.Postgres = files.PostgresConfig{
			Mode: "external",
			// The server certificate carries only an IP SAN, so the address must be the IP.
			ServerAddress: b.Env.PostgreSQLNode.GetInternalIP(),
			// Secondary data centers connect to the installed server as an external one.
			Port: files.PostgresPort,
			// The CA certificate lives in the config, not the vault, and cannot be re-derived
			// from the CA key — so it has to be copied from the primary data center.
			CACertPem: b.primaryDC().InstallConfig.Postgres.CACertPem,
			Primary:   nil,
			Replica:   nil,
		}
		b.skipInstallerStep(dc, "postgres")

		return "", ""
	}

	if dc.InstallConfig.Postgres.Primary == nil {
		dc.InstallConfig.Postgres.Primary = &files.PostgresPrimaryConfig{
			Hostname: b.Env.PostgreSQLNode.GetName(),
		}
	}

	previousIP = dc.InstallConfig.Postgres.Primary.IP
	previousHostname = dc.InstallConfig.Postgres.Primary.Hostname
	dc.InstallConfig.Postgres.Primary.IP = b.Env.PostgreSQLNode.GetInternalIP()
	dc.InstallConfig.Postgres.Primary.Hostname = b.Env.PostgreSQLNode.GetName()

	return previousIP, previousHostname
}

// skipInstallerStep persists a skipped installer step in the data center's config, so manual
// `oms install codesphere` re-runs on the jumpbox skip it too.
func (b *Bootstrapper) skipInstallerStep(dc *datacenter.DataCenter, step string) {
	if dc.InstallConfig.Operations == nil {
		dc.InstallConfig.Operations = &files.OperationsConfig{}
	}

	if !slices.Contains(dc.InstallConfig.Operations.Skip, step) {
		dc.InstallConfig.Operations.Skip = append(dc.InstallConfig.Operations.Skip, step)
	}
}

// applySSHProxyServiceDefaults serves the SSH proxy on its reserved external IP, which needs a
// LoadBalancer service pinned to that IP. Annotations configured in the install config are kept.
func applySSHProxyServiceDefaults(dc *datacenter.DataCenter) {
	service := dc.InstallConfig.Codesphere.EnsureSSHWorkspaceProxyService()
	service.Type = "LoadBalancer"
	service.LoadBalancerIP = dc.SSHProxyIP

	if service.Annotations == nil {
		service.Annotations = map[string]string{}
	}

	service.Annotations["cloud.google.com/load-balancer-ipv4"] = dc.SSHProxyIP
}

func (b *Bootstrapper) applyPcAppsDefaults(dc *datacenter.DataCenter) {
	applySSHProxyServiceDefaults(dc)
	dc.InstallConfig.PcApps = util.DeepMergeMaps(dc.InstallConfig.PcApps, files.ChartValues{
		"applications": map[string]any{
			"rabbitmq-operator": map[string]any{
				"enabled": true,
			},
			"ms-backend-k8s": map[string]any{
				"enabled": true,
			},
			"ms-backend-opensearch": map[string]any{
				"enabled": true,
			},
			// KubeVirt and CDI are needed for VM image import/DataVolumes; the
			// pc-applications chart ships both disabled by default.
			"kubevirt-operator": map[string]any{
				"enabled": true,
			},
			"kubevirt-cr": map[string]any{
				"enabled": true,
			},
			"cdi-operator": map[string]any{
				"enabled": true,
			},
			"cdi-cr": map[string]any{
				"enabled": true,
			},
		},
	})

	if util.InstallVersionAtLeast(b.Env.InstallVersion, clickhouseMinInstallVersion) {
		dc.InstallConfig.PcApps = util.DeepMergeMaps(dc.InstallConfig.PcApps, files.ChartValues{
			"applications": map[string]any{
				"ms-backend-clickhouse": map[string]any{
					"enabled": true,
				},
			},
		})
	}

	if util.InstallVersionAtLeast(b.Env.InstallVersion, documentdbMinInstallVersion) {
		dc.InstallConfig.PcApps = util.DeepMergeMaps(dc.InstallConfig.PcApps, files.ChartValues{
			"applications": map[string]any{
				"ms-backend-postgres": map[string]any{
					"valuesObject": map[string]any{
						"documentdb": map[string]any{
							"enabled": true,
						},
					},
				},
			},
		})
	}

	// Flux installs the Helm releases of the vcluster-helm-integration flag. The pc-applications
	// chart ships it disabled by default.
	if util.InstallVersionAtLeast(b.Env.InstallVersion, bootstrap.FluxMinInstallVersion) {
		dc.InstallConfig.PcApps = util.DeepMergeMaps(dc.InstallConfig.PcApps, files.ChartValues{
			"applications": map[string]any{
				"flux2": map[string]any{
					"enabled": true,
				},
			},
		})
	}
}

const clickhouseMinInstallVersion = "v1.119.0"

const documentdbMinInstallVersion = "v1.119.0"

func (b *Bootstrapper) applyManagedServiceDefaults(dc *datacenter.DataCenter) {
	if dc.InstallConfig.Codesphere.ManagedServices == nil {
		ms := []files.ManagedServiceConfig{
			{Name: "postgres", SchemaVersion: "v1"},
			{Name: "babelfish", SchemaVersion: "v1"},
			{Name: "s3", SchemaVersion: "v1"},
			{Name: "virtual-k8s", SchemaVersion: "v1"},
			{Name: "ferretdb", SchemaVersion: "v0"},
			{Name: "opensearch", SchemaVersion: "v0"},
			{Name: "valkey", SchemaVersion: "v0"},
			{Name: "rabbitmq", SchemaVersion: "v0"},
		}

		if util.InstallVersionAtLeast(b.Env.InstallVersion, "v1.106.0") {
			ms = append(ms, files.ManagedServiceConfig{Name: "url-shortener", SchemaVersion: "v0"})
		}

		if util.InstallVersionAtLeast(b.Env.InstallVersion, clickhouseMinInstallVersion) {
			ms = append(ms, files.ManagedServiceConfig{Name: "clickhouse", SchemaVersion: "v1beta1"})
		}

		if util.InstallVersionAtLeast(b.Env.InstallVersion, documentdbMinInstallVersion) {
			ms = append(ms, files.ManagedServiceConfig{Name: "documentdb", SchemaVersion: "v1beta1"})
		}

		dc.InstallConfig.Codesphere.ManagedServices = ms
	}
}

// openfgaBackupSAName is the service account whose HMAC key authenticates OpenFGA
// database backups against the S3-compatible Cloud Storage endpoint.
const openfgaBackupSAName = "openfga-backup"

// EnsureOpenfgaBackupBucket creates the Cloud Storage bucket and HMAC key used for
// OpenFGA database backups. The bucket and HMAC key live in the project so they are
// removed together with the project on cleanup. The dedicated service account and
// its storage role are provisioned by EnsureServiceAccounts / EnsureIAMRoles.
//
// The HMAC secret is only returned at creation time, so it is persisted to the
// vault by applyOpenfgaBackupConfig. Creation is skipped when a real secret is
// already present in the vault (e.g. on re-runs or recovered configs).
func (b *Bootstrapper) EnsureOpenfgaBackupBucket() error {
	bucketName := fmt.Sprintf("%s-openfga-backup", b.Env.ProjectID)

	if err := b.GCPClient.EnsureStorageBucket(b.Env.ProjectID, bucketName, b.Env.Region); err != nil {
		return fmt.Errorf("failed to ensure openfga backup bucket: %w", err)
	}

	b.Env.OpenfgaBackupBucket = bucketName

	// The HMAC secret cannot be retrieved after creation, so only create a new key
	// when we don't already have a real one persisted in the vault.
	if existing := b.icg.GetVault().GetSecret(files.SecretOpenfgaDbBackupSecretAccessKey); existing != nil &&
		existing.Fields != nil && existing.Fields.Password != "" && existing.Fields.Password != "dummy" {
		return nil
	}

	saEmail := fmt.Sprintf("%s@%s.iam.gserviceaccount.com", openfgaBackupSAName, b.Env.ProjectID)

	accessID, secret, err := b.GCPClient.CreateHMACKey(b.Env.ProjectID, saEmail)
	if err != nil {
		return fmt.Errorf("failed to create openfga backup HMAC key: %w", err)
	}

	b.Env.OpenfgaBackupAccessKeyID = accessID
	b.Env.OpenfgaBackupSecret = secret

	return nil
}

// applyOpenfgaBackupConfig wires the bucket created by EnsureOpenfgaBackupBucket
// into the install config and persists the HMAC credentials to the vault. It is a
// no-op when no bucket was provisioned.
func (b *Bootstrapper) applyOpenfgaBackupConfig(dc *datacenter.DataCenter) {
	if b.Env.OpenfgaBackupBucket == "" {
		return
	}

	dc.InstallConfig.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{
		Enabled:         true,
		DestinationPath: "s3://" + b.Env.OpenfgaBackupBucket,
		EndpointURL:     "https://storage.googleapis.com",
	}

	// Only overwrite when a new HMAC key was created this run; otherwise the
	// existing secret loaded from the vault is kept.
	if b.Env.OpenfgaBackupAccessKeyID != "" {
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupAccessKeyID, Fields: &files.SecretFields{Password: b.Env.OpenfgaBackupAccessKeyID}})
		dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretOpenfgaDbBackupSecretAccessKey, Fields: &files.SecretFields{Password: b.Env.OpenfgaBackupSecret}})
	}
}

func (b *Bootstrapper) applyExternalLokiConfig(dc *datacenter.DataCenter) {
	if b.Env.ExternalLokiEndpoint == "" {
		return
	}

	if dc.InstallConfig.Cluster.Monitoring == nil {
		dc.InstallConfig.Cluster.Monitoring = &files.MonitoringConfig{}
	}

	if dc.InstallConfig.Cluster.Monitoring.GrafanaAlloy == nil {
		dc.InstallConfig.Cluster.Monitoring.GrafanaAlloy = &files.GrafanaAlloyConfig{}
	}

	loki := &files.LokiConnectionConfig{
		Endpoint: b.Env.ExternalLokiEndpoint,
		User:     b.Env.ExternalLokiUser,
		Password: b.Env.ExternalLokiSecret,
	}

	dc.InstallConfig.Cluster.Monitoring.GrafanaAlloy.Enabled = true
	dc.InstallConfig.Cluster.Monitoring.GrafanaAlloy.Loki = loki
	dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretLokiGatewayBasicAuthPassword, Fields: &files.SecretFields{Password: b.Env.ExternalLokiSecret}})
}

func (b *Bootstrapper) applyPrometheusRemoteWriteConfig(dc *datacenter.DataCenter) {
	if b.Env.PrometheusRemoteWriteURL == "" {
		return
	}

	if dc.InstallConfig.Cluster.Monitoring == nil {
		dc.InstallConfig.Cluster.Monitoring = &files.MonitoringConfig{}
	}

	if dc.InstallConfig.Cluster.Monitoring.Prometheus == nil {
		dc.InstallConfig.Cluster.Monitoring.Prometheus = &files.PrometheusConfig{}
	}

	if dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite == nil {
		dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite = &files.RemoteWriteConfig{}
	}

	dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite.Enabled = true
	dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite.URL = b.Env.PrometheusRemoteWriteURL
	dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite.ClusterName = dc.Name
	dc.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite.Username = b.Env.PrometheusRemoteWriteUser
	dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: "promRemoteWritePassword", Fields: &files.SecretFields{Password: b.Env.PrometheusRemoteWritePassword}})
	dc.ConfigManager.GetVault().SetSecret(files.SecretEntry{Name: "promRemoteWriteUser", Fields: &files.SecretFields{Password: b.Env.PrometheusRemoteWriteUser}})
}

// regeneratePostgresCerts regenerates PostgreSQL TLS certificates when the IP/hostname
// changed or no private key was loaded from the vault. It is a no-op for a data center that
// connects to an external server, since that server owns its own certificates.
func (b *Bootstrapper) regeneratePostgresCerts(dc *datacenter.DataCenter, previousPrimaryIP, previousPrimaryHostname string) error {
	if dc.InstallConfig.Postgres.Primary == nil {
		return nil
	}

	vault := dc.ConfigManager.GetVault()
	primaryKeySecret := vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem)
	primaryNeedsRegen := primaryKeySecret == nil || primaryKeySecret.File == nil ||
		previousPrimaryIP != dc.InstallConfig.Postgres.Primary.IP ||
		previousPrimaryHostname != dc.InstallConfig.Postgres.Primary.Hostname

	if primaryNeedsRegen {
		caSecret := vault.GetSecret(files.SecretPostgresCaKeyPem)
		if caSecret == nil || caSecret.File == nil {
			return fmt.Errorf("postgres CA key not found in vault")
		}

		primaryKeyPEM, primaryCertPEM, err := secrets.GenerateServerCertificate(
			caSecret.File.Content,
			dc.InstallConfig.Postgres.CACertPem,
			dc.InstallConfig.Postgres.Primary.Hostname,
			[]string{dc.InstallConfig.Postgres.Primary.IP})
		if err != nil {
			return fmt.Errorf("failed to generate primary server certificate: %w", err)
		}

		if err := secrets.ValidateCertKeyPair(primaryCertPEM, primaryKeyPEM); err != nil {
			return fmt.Errorf("primary PostgreSQL cert/key validation failed: %w", err)
		}

		vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresPrimaryServerKeyPem, File: &files.SecretFile{Name: "primary.key", Content: primaryKeyPEM}})

		dc.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem = primaryCertPEM
	}

	if dc.InstallConfig.Postgres.Replica != nil {
		replicaKeySecret := vault.GetSecret(files.SecretPostgresReplicaServerKeyPem)
		if replicaKeySecret == nil || replicaKeySecret.File == nil {
			caSecret := vault.GetSecret(files.SecretPostgresCaKeyPem)
			if caSecret == nil || caSecret.File == nil {
				return fmt.Errorf("postgres CA key not found in vault")
			}

			replicaKeyPEM, replicaCertPEM, err := secrets.GenerateServerCertificate(
				caSecret.File.Content,
				dc.InstallConfig.Postgres.CACertPem,
				dc.InstallConfig.Postgres.Replica.Name,
				[]string{dc.InstallConfig.Postgres.Replica.IP})
			if err != nil {
				return fmt.Errorf("failed to generate replica server certificate: %w", err)
			}

			if err := secrets.ValidateCertKeyPair(replicaCertPEM, replicaKeyPEM); err != nil {
				return fmt.Errorf("replica PostgreSQL cert/key validation failed: %w", err)
			}

			vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresReplicaServerKeyPem, File: &files.SecretFile{Name: "replica.key", Content: replicaKeyPEM}})

			dc.InstallConfig.Postgres.Replica.SSLConfig.ServerCertPem = replicaCertPEM
		}
	}

	return nil
}

// EnsureAgeKey generates the primary data center's age identity on the jumpbox.
func (b *Bootstrapper) EnsureAgeKey() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	return b.ensureAgeKey(b.primaryDC())
}

func (b *Bootstrapper) ensureAgeKey(dc *datacenter.DataCenter) error {
	if b.Env.Jumpbox.NodeClient.HasFile(b.Env.Jumpbox, dc.RemoteAgeKeyPath()) {
		return nil
	}

	err := b.Env.Jumpbox.RunSSHCommand("root", fmt.Sprintf("mkdir -p %s; age-keygen -o %s", dc.SecretsDir, dc.RemoteAgeKeyPath()))
	if err != nil {
		return fmt.Errorf("failed to generate age key on jumpbox: %w", err)
	}

	return nil
}

// EnsureSecrets loads the primary data center's vault if it already exists locally.
func (b *Bootstrapper) EnsureSecrets() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	return b.ensureSecrets(b.primaryDC())
}

func (b *Bootstrapper) ensureSecrets(dc *datacenter.DataCenter) error {
	if err := dc.ConfigManager.LoadVaultFromFileOrCreate(dc.SecretsFilePath); err != nil {
		return fmt.Errorf("failed to load vault file: %w", err)
	}

	if dc.IsPrimary() {
		if err := b.loadInstallVault(dc.ConfigManager); err != nil {
			return err
		}

		b.Env.Secrets = dc.ConfigManager.GetVault()
	}

	return nil
}

// EncryptVault encrypts the primary data center's vault on the jumpbox.
func (b *Bootstrapper) EncryptVault() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	return b.encryptVault(b.primaryDC())
}

// encryptVault encrypts the uploaded plaintext vault on the jumpbox. The ciphertext is written to
// a temporary file and swapped in, so no plaintext copy is kept: a backup left by earlier OMS
// versions is removed, and on failure the plaintext vault is removed too. The local vault stays
// authoritative and is uploaded again on the next run.
func (b *Bootstrapper) encryptVault(dc *datacenter.DataCenter) error {
	vaultPath := dc.RemoteVaultPath()
	encryptedPath := vaultPath + ".enc"

	err := b.Env.Jumpbox.RunSSHCommand("root", fmt.Sprintf(
		"sops --encrypt --age $(age-keygen -y %s) --output %s %s && mv %s %s",
		dc.RemoteAgeKeyPath(), encryptedPath, vaultPath, encryptedPath, vaultPath))
	if err != nil {
		return b.removePlaintextVault(fmt.Errorf("failed to encrypt vault on jumpbox: %w", err), vaultPath, encryptedPath)
	}

	err = b.Env.Jumpbox.RunSSHCommand("root", fmt.Sprintf("rm -f %s.bak", vaultPath))
	if err != nil {
		return fmt.Errorf("failed to remove plaintext vault backup from jumpbox: %w", err)
	}

	return nil
}

// removePlaintextVault removes the vault files left on the jumpbox after a failed encryption,
// so the secrets are not kept there in plaintext.
func (b *Bootstrapper) removePlaintextVault(encryptErr error, paths ...string) error {
	err := b.Env.Jumpbox.RunSSHCommand("root", "rm -f "+strings.Join(paths, " "))
	if err != nil {
		return errors.Join(encryptErr, fmt.Errorf("failed to remove plaintext vault from jumpbox: %w", err))
	}

	return encryptErr
}

// decryptVault creates an unencrypted copy of the data center's vault in dst on the jumpbox.
// Make sure to delete the unencrypted file when not needed anymore.
func (b *Bootstrapper) decryptVault(dc *datacenter.DataCenter, dst string) error {
	err := b.Env.Jumpbox.RunSSHCommand("root", fmt.Sprintf("cp %s %s", dc.RemoteVaultPath(), dst))
	if err != nil {
		return fmt.Errorf("failed to create tmp vault on jumpbox: %w", err)
	}

	err = b.Env.Jumpbox.NodeClient.RunCommand(b.Env.Jumpbox, "root", "chmod 600 "+dst)
	if err != nil {
		return fmt.Errorf("failed to make vault file readable only for root on jumpbox: %w", err)
	}

	err = b.Env.Jumpbox.RunSSHCommand("root", fmt.Sprintf("SOPS_AGE_KEY_FILE=%s sops --decrypt --in-place %s", dc.RemoteAgeKeyPath(), dst))
	if err != nil {
		return fmt.Errorf("failed to decrypt vault on jumpbox: %w", err)
	}

	return nil
}

// WritePrimaryDataCenterConfig writes the primary data center's install config and vault and
// places them, with the vault encrypted, on the jumpbox.
func (b *Bootstrapper) WritePrimaryDataCenterConfig() error {
	if err := b.ensureDataCenters(); err != nil {
		return err
	}

	return b.writeDataCenterConfig(b.primaryDC())
}

// writeDataCenterConfig writes the data center's install config and vault, then places the
// encrypted vault and its age identity on the jumpbox. The plaintext transfer copy is removed
// last, so a failed removal never keeps the jumpbox vault in plaintext.
func (b *Bootstrapper) writeDataCenterConfig(dc *datacenter.DataCenter) (err error) {
	defer func() { err = errors.Join(err, b.removeVaultTransferCopy()) }()

	err = b.stlog.Step(dc.StepName("Update install config"), func() error {
		return b.updateInstallConfig(dc)
	})
	if err != nil {
		return fmt.Errorf("failed to update install config of data center %d: %w", dc.ID, err)
	}

	err = b.stlog.Step(dc.StepName("Ensure age key"), func() error {
		return b.ensureAgeKey(dc)
	})
	if err != nil {
		return fmt.Errorf("failed to ensure age key of data center %d: %w", dc.ID, err)
	}

	err = b.stlog.Step(dc.StepName("Encrypt vault"), func() error {
		return b.encryptVault(dc)
	})
	if err != nil {
		return fmt.Errorf("failed to encrypt vault of data center %d: %w", dc.ID, err)
	}

	return nil
}

// seedSecondaryDataCenter derives a secondary data center's config and vault from the primary
// one's, for the parts it does not already have. Secrets tied to the shared database and to
// cross-data-center authentication are copied verbatim; the per-cluster ones are dropped so
// GenerateSecrets regenerates them for this data center.
//
// Anything the data center already loaded from its own files is kept, so re-runs do not rotate a
// live installation's secrets.
func (b *Bootstrapper) seedSecondaryDataCenter(primary, dc *datacenter.DataCenter) error {
	if dc.InstallConfig == nil {
		config, err := secrets.DeriveDataCenterConfig(primary.InstallConfig)
		if err != nil {
			return fmt.Errorf("failed to derive config from data center %d: %w", primary.ID, err)
		}

		dc.ConfigManager.SetInstallConfig(config)
		dc.InstallConfig = dc.ConfigManager.GetInstallConfig()
	}

	if len(dc.ConfigManager.GetVault().Secrets) == 0 {
		dc.ConfigManager.SetVault(secrets.DeriveDataCenterVault(primary.ConfigManager.GetVault()))
	}

	return nil
}

// verifySecondaryDataCenterSecrets fails the bootstrap if a secondary data center's secrets
// diverged from the primary's where they must match. Divergent PostgreSQL roles would let one
// data center's install rotate credentials the other one is using, and a divergent token key
// would break cross-data-center authentication — both only visible long after the fact.
func (b *Bootstrapper) verifySecondaryDataCenterSecrets(primary, dc *datacenter.DataCenter) error {
	primaryVault := primary.ConfigManager.GetVault()
	vault := dc.ConfigManager.GetVault()

	shared := []string{files.SecretTokenPrivateKey, files.SecretPostgresPassword}
	for _, svc := range codesphere.PostgresServices {
		shared = append(shared, files.PostgresUserSecretName(svc.Name), files.PostgresPasswordSecretName(svc.Name))
	}

	for _, name := range shared {
		expected := primaryVault.GetSecret(name)
		if expected == nil {
			continue
		}

		if !reflect.DeepEqual(vault.GetSecret(name), expected) {
			return fmt.Errorf("secret %q of data center %d differs from the primary data center, but both use the same database", name, dc.ID)
		}
	}

	if dc.InstallConfig.Postgres.CACertPem == "" {
		return fmt.Errorf("data center %d has no postgres CA certificate and could not verify the shared server", dc.ID)
	}

	for _, name := range []string{files.SecretKubeConfig, files.SecretCephSSHPrivateKey} {
		if vault.GetSecret(name) == nil {
			continue
		}

		if reflect.DeepEqual(vault.GetSecret(name), primaryVault.GetSecret(name)) {
			return fmt.Errorf("secret %q of data center %d is the primary data center's, but they run separate clusters", name, dc.ID)
		}
	}

	return nil
}

func gatewayIPOverride(existing files.ChartOverride, ip string) files.ChartOverride {
	return util.DeepMergeMaps(existing, files.ChartOverride{
		"ingress-nginx": map[string]any{"controller": map[string]any{"service": map[string]any{"loadBalancerIP": ip}}},
		"gateway":       map[string]any{"proxy": map[string]any{"service": map[string]any{"loadBalancerIP": ip}}},
	})
}
