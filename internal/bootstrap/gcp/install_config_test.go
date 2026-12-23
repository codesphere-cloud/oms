// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"cloud.google.com/go/resourcemanager/apiv3/resourcemanagerpb"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/bootstrap/gcp"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/github"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/node"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// encryptedLocalVault is a vault with SOPS metadata, which is all the format detection inspects.
var encryptedLocalVault = []byte("secrets: []\nsops:\n    age: []\n")

// expectLocalVaults serves reads of the local vault files listed in vaults, keyed by path. A path
// listed without content reports a missing vault, which is treated like a plaintext one. Other
// paths are left to the test's own ReadFile expectations.
func expectLocalVaults(fw *util.MockFileIO, vaults map[string][]byte) {
	isLocalVault := func(path string) bool {
		_, ok := vaults[path]

		return ok
	}

	fw.EXPECT().ReadFile(mock.MatchedBy(isLocalVault)).RunAndReturn(func(path string) ([]byte, error) {
		if data := vaults[path]; data != nil {
			return data, nil
		}

		return nil, fs.ErrNotExist
	}).Maybe()
}

var _ = Describe("Installconfig & Secrets", func() {
	var (
		nodeClient *node.MockClient
		csEnv      *gcp.CodesphereEnvironment
		ctx        context.Context
		e          env.Env

		icg              *installer.MockInstallConfigManager
		gc               *gcp.MockClientManager
		fw               *util.MockFileIO
		stlog            *bootstrap.StepLogger
		mockPortalClient *portal.MockPortal
		mockGitHubClient *github.MockClient

		bs *gcp.Bootstrapper

		localVaults map[string][]byte
	)

	JustBeforeEach(func() {
		var err error

		bs, err = gcp.NewBootstrapper(
			ctx,
			e,
			stlog,
			csEnv,
			icg,
			gc,
			fw,
			nodeClient,
			mockPortalClient,
			util.NewFakeTime(),
			mockGitHubClient,
		)
		Expect(err).NotTo(HaveOccurred())
	})

	BeforeEach(func() {
		nodeClient = node.NewMockClient(GinkgoT())
		ctx = context.Background()
		e = env.NewEnv()
		icg = installer.NewMockInstallConfigManager(GinkgoT())
		gc = gcp.NewMockClientManager(GinkgoT())
		fw = util.NewMockFileIO(GinkgoT())
		localVaults = map[string][]byte{"fake-secret": nil, "fake-secret-dc2": nil}
		expectLocalVaults(fw, localVaults)

		mockPortalClient = portal.NewMockPortal(GinkgoT())
		mockGitHubClient = github.NewMockClient(GinkgoT())
		stlog = bootstrap.NewStepLogger(false)

		csEnv = &gcp.CodesphereEnvironment{
			GitHubAppName:              "fake-app",
			GitHubAppClientID:          "fake-client-id",
			GitHubAppClientSecret:      "fake-secret",
			InstallConfigPath:          "fake-config-file",
			SecretsFilePath:            "fake-secret",
			RecoverConfig:              false,
			ProjectName:                "test-project",
			ProjectTTL:                 "1h",
			SecretsDir:                 "/etc/codesphere/secrets",
			BillingAccount:             "test-billing-account",
			Region:                     "us-central1",
			Zone:                       "us-central1-a",
			DatacenterID:               1,
			DatacenterName:             "dev",
			BaseDomain:                 "example.com",
			DNSProjectID:               "dns-project",
			DNSZoneName:                "test-zone",
			SSHPublicKeyPath:           "key.pub",
			ProjectID:                  "pid",
			InternalFlags:              gcp.DefaultInternalFlags,
			PreviewFlags:               gcp.DefaultPreviewFlags,
			FeatureFlags:               gcp.DefaultFeatureFlags,
			CodesphereRegistry:         installer.CodesphereRegistryURL,
			CodesphereRegistryPassword: "portal-api-key",
			InstallConfig: &files.RootConfig{
				Registry: &files.RegistryConfig{},
				Postgres: files.PostgresConfig{
					Primary: &files.PostgresPrimaryConfig{},
				},
				Cluster: files.ClusterConfig{},
			},
			Jumpbox:           fakeNode("jumpbox", nodeClient),
			PostgreSQLNode:    fakeNode("postgres", nodeClient),
			ControlPlaneNodes: []*node.Node{fakeNode("k0s-1", nodeClient), fakeNode("k0s-2", nodeClient), fakeNode("k0s-3", nodeClient)},
			CephNodes:         []*node.Node{fakeNode("ceph-1", nodeClient), fakeNode("ceph-2", nodeClient), fakeNode("ceph-3", nodeClient)},
		}
	})

	Describe("EnsureInstallConfig", func() {
		DescribeTable("selects the configured package unless an explicit source overrides it",
			func(version, hash, local, configuredHash, expectedVersion, expectedHash string, resolve bool) {
				cfg := files.NewRootConfig()
				cfg.SetCodespherePackage("1.111.0", configuredHash)

				csEnv.InstallVersion, csEnv.InstallHash, csEnv.InstallLocal = version, hash, local
				csEnv.RegistryType = gcp.RegistryTypeArtifactRegistry
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(nil)
				icg.EXPECT().GetInstallConfig().Return(&cfg)

				if resolve {
					requestedHash := configuredHash
					if hash != "" {
						requestedHash = hash
					}

					mockPortalClient.EXPECT().GetBuild(portal.CodesphereProduct, "codesphere-v1.111.0", requestedHash).Return(portal.Build{
						Hash: expectedHash, Artifacts: []portal.Artifact{{Filename: "installer-lite.tar.gz"}},
					}, nil)
				}

				Expect(bs.EnsureInstallConfig()).To(Succeed())
				Expect(csEnv.InstallVersion).To(Equal(expectedVersion))
				Expect(csEnv.InstallHash).To(Equal(expectedHash))
				Expect(csEnv.InstallLocal).To(Equal(local))
			},
			Entry("config with hash", "", "", "", "abc123", "1.111.0", "abc123", true),
			Entry("config without hash resolves latest build", "", "", "", "", "1.111.0", "latestBuild", true),
			Entry("explicit hash overrides config hash", "", "override", "", "abc123", "1.111.0", "override", true),
			Entry("explicit version overrides config", "master", "", "", "abc123", "master", "", false),
			Entry("explicit archive overrides config", "", "", "installer.tar.gz", "abc123", "", "", false),
		)

		Describe("Valid EnsureInstallConfig", func() {
			BeforeEach(func() {
			})
			It("uses existing when config file exists", func() {
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(nil)
				icg.EXPECT().GetInstallConfig().Return(&files.RootConfig{})

				err := bs.EnsureInstallConfig()
				Expect(err).NotTo(HaveOccurred())
			})

			It("loads existing vault before existing config for templating", func() {
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(nil)
				icg.EXPECT().GetInstallConfig().Return(&files.RootConfig{})

				err := bs.EnsureInstallConfig()
				Expect(err).NotTo(HaveOccurred())
			})

			It("creates install config when missing", func() {
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(false)
				icg.EXPECT().ApplyProfile("minimal").Return(nil)
				icg.EXPECT().GetInstallConfig().Return(&files.RootConfig{})

				err := bs.EnsureInstallConfig()
				Expect(err).NotTo(HaveOccurred())
				Expect(bs.Env.InstallConfig).NotTo(BeNil())
			})

			Describe("Config Recovery from Jumpbox", func() {
				JustBeforeEach(func() {
					csEnv.RecoverConfig = true
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)

					runningResp := makeRunningInstance("10.0.0.x", "1.2.3.x")
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(runningResp, nil)

					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, mock.Anything).Return(nil)
					nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil)
				})

				It("overwrites an existing config", func() {
					fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
					icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
					icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(nil)
					icg.EXPECT().GetInstallConfig().Return(&files.RootConfig{})

					err := bs.EnsureInstallConfig()
					Expect(err).ToNot(HaveOccurred())
				})
			})
		})

		Describe("Invalid cases", func() {
			It("returns error when config file exists but fails to load", func() {
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(fmt.Errorf("bad format"))

				err := bs.EnsureInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to load config file"))
				Expect(err.Error()).To(ContainSubstring("bad format"))
			})

			It("returns error when config file missing and applying profile fails", func() {
				fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(false)
				icg.EXPECT().ApplyProfile("minimal").Return(fmt.Errorf("profile error"))

				err := bs.EnsureInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to apply profile"))
				Expect(err.Error()).To(ContainSubstring("profile error"))
			})

			Describe("returns an error when config recovery fails", func() {
				JustBeforeEach(func() {
					csEnv.RecoverConfig = true
				})

				It("return an error when project for recovery is not found", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(nil, fmt.Errorf("project not found"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to find gcp project for config recovery"))
					Expect(err.Error()).To(ContainSubstring("project not found"))
				})

				It("return an error when jumpbox for recovery is not found", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(nil, grpcstatus.Errorf(codes.NotFound, "not found"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to find jumpbox node for config recovery"))
					Expect(err.Error()).To(ContainSubstring("not found"))
				})

				It("return an error when config download fails from the jumpbox for recovery", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)

					runningResp := makeRunningInstance("10.0.0.x", "1.2.3.x")
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(runningResp, nil)

					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, csEnv.InstallConfigPath).Return(fmt.Errorf("failed"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to download install config from jumpbox"))
				})

				It("return an error when decrypting the secrets on the jumpbox for recovery", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)

					runningResp := makeRunningInstance("10.0.0.x", "1.2.3.x")
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(runningResp, nil)

					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, csEnv.InstallConfigPath).Return(nil)
					nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(fmt.Errorf("failed"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to create decrypted vault for recovery"))
				})

				It("return an error when secrets download fails from the jumpbox for recovery", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)

					runningResp := makeRunningInstance("10.0.0.x", "1.2.3.x")
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(runningResp, nil)

					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, csEnv.InstallConfigPath).Return(nil)
					nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil)
					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, csEnv.SecretsFilePath).Return(fmt.Errorf("failed"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to download secrets file from jumpbox"))
				})

				It("returns error when recovery is successful, but config file fails to load", func() {
					gc.EXPECT().GetProjectByName(mock.Anything, mock.Anything).Return(&resourcemanagerpb.Project{ProjectId: csEnv.ProjectID, Name: "existing-proj"}, nil)

					runningResp := makeRunningInstance("10.0.0.x", "1.2.3.x")
					gc.EXPECT().GetInstance(csEnv.ProjectID, csEnv.Zone, "jumpbox").Return(runningResp, nil)

					nodeClient.EXPECT().DownloadFile(mock.Anything, mock.Anything, mock.Anything).Return(nil)
					nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil)

					fw.EXPECT().Exists(csEnv.InstallConfigPath).Return(true)
					icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
					icg.EXPECT().LoadInstallConfigFromFile(csEnv.InstallConfigPath).Return(fmt.Errorf("bad format"))

					err := bs.EnsureInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to load config file"))
					Expect(err.Error()).To(ContainSubstring("bad format"))
				})
			})
		})
	})

	Describe("EnsureSecrets", func() {
		Describe("Valid EnsureSecrets", func() {
			It("loads existing secrets file", func() {
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				err := bs.EnsureSecrets()
				Expect(err).NotTo(HaveOccurred())
			})

			It("skips when secrets file missing", func() {
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				err := bs.EnsureSecrets()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Describe("Invalid cases", func() {
			It("returns error when secrets file load fails", func() {
				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(fmt.Errorf("load error"))

				err := bs.EnsureSecrets()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to load vault file"))
				Expect(err.Error()).To(ContainSubstring("load error"))
			})
		})
	})

	Describe("EnsureOpenfgaBackupBucket", func() {
		It("creates the bucket and HMAC key", func() {
			vault := &files.InstallVault{}
			icg.EXPECT().GetVault().Return(vault)

			gc.EXPECT().EnsureStorageBucket("pid", "pid-openfga-backup", "us-central1").Return(nil)
			gc.EXPECT().CreateHMACKey("pid", "openfga-backup@pid.iam.gserviceaccount.com").Return("access-id", "secret-key", nil)

			err := bs.EnsureOpenfgaBackupBucket()
			Expect(err).NotTo(HaveOccurred())
			Expect(bs.Env.OpenfgaBackupBucket).To(Equal("pid-openfga-backup"))
			Expect(bs.Env.OpenfgaBackupAccessKeyID).To(Equal("access-id"))
			Expect(bs.Env.OpenfgaBackupSecret).To(Equal("secret-key"))
		})

		It("does not create a new HMAC key when a real secret already exists", func() {
			vault := &files.InstallVault{
				Secrets: []files.SecretEntry{
					{Name: files.SecretOpenfgaDbBackupSecretAccessKey, Fields: &files.SecretFields{Password: "existing-secret"}},
				},
			}
			icg.EXPECT().GetVault().Return(vault)

			gc.EXPECT().EnsureStorageBucket("pid", "pid-openfga-backup", "us-central1").Return(nil)
			// CreateHMACKey must not be called.

			err := bs.EnsureOpenfgaBackupBucket()
			Expect(err).NotTo(HaveOccurred())
			Expect(bs.Env.OpenfgaBackupBucket).To(Equal("pid-openfga-backup"))
			Expect(bs.Env.OpenfgaBackupAccessKeyID).To(BeEmpty())
		})

		It("returns an error when bucket creation fails", func() {
			gc.EXPECT().EnsureStorageBucket("pid", "pid-openfga-backup", "us-central1").Return(fmt.Errorf("bucket error"))

			err := bs.EnsureOpenfgaBackupBucket()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to ensure openfga backup bucket"))
		})
	})

	Describe("UpdateInstallConfig", func() {
		var vault *files.InstallVault

		BeforeEach(func() {
			vault = &files.InstallVault{}
			icg.EXPECT().GetVault().Return(vault).Maybe()

			csEnv.GitHubAppName = "fake-app-name"
			csEnv.PublicGatewayIP = "2.2.2.2"
		})
		Describe("Valid UpdateInstallConfig", func() {
			It("preserves the configured pod limit when replacing the Kubernetes hosts", func() {
				csEnv.InstallConfig.Kubernetes.MaxPods = new(int32(200))

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())
				Expect(bs.Env.InstallConfig.Kubernetes.MaxPods).To(HaveValue(Equal(int32(200))))
			})

			It("updates config and writes files", func() {
				csEnv.SSHProxyIP = "3.3.3.3"
				csEnv.InstallVersion = "1.111.0"
				csEnv.InstallHash = "abc123"
				csEnv.InstallConfig.Operations = &files.OperationsConfig{Skip: []string{"ceph"}}

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				err := bs.UpdateInstallConfig()
				Expect(err).NotTo(HaveOccurred())

				Expect(bs.Env.InstallConfig.Operations.Codesphere).To(Equal(files.CodespherePackageConfig{Version: "1.111.0", Hash: "abc123"}))
				Expect(bs.Env.InstallConfig.Operations.Skip).To(Equal([]string{"ceph"}))
				// No openfga backup bucket provisioned → config stays unset.
				Expect(bs.Env.InstallConfig.Codesphere.OpenfgaBackups).To(BeNil())

				applications := bs.Env.InstallConfig.PcApps["applications"].(map[string]interface{})
				// The install enables the SSH proxy itself (see pcapps.SSHWorkspaceProxyPcAppsValues).
				Expect(applications).NotTo(HaveKey("ssh-workspace-proxy"))
				Expect(bs.Env.InstallConfig.Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{
					Type:           "LoadBalancer",
					LoadBalancerIP: "3.3.3.3",
					Annotations:    map[string]string{"cloud.google.com/load-balancer-ipv4": "3.3.3.3"},
				}))

				Expect(applications["kubevirt-operator"].(map[string]interface{})["enabled"]).To(Equal(true))
				Expect(applications["kubevirt-cr"].(map[string]interface{})["enabled"]).To(Equal(true))
				Expect(applications["cdi-operator"].(map[string]interface{})["enabled"]).To(Equal(true))
				Expect(applications["cdi-cr"].(map[string]interface{})["enabled"]).To(Equal(true))

				Expect(bs.Env.InstallConfig.Datacenter.ID).To(Equal(1))
				Expect(bs.Env.InstallConfig.Datacenter.Name).To(Equal("dev"))
				// A single data center relies on the installer defaulting the topology to the
				// local data center, so the config stays as it was before multi-DC support.
				Expect(bs.Env.InstallConfig.DataCenters).To(BeEmpty())
				Expect(bs.Env.InstallConfig.DefaultDataCenterID).To(BeZero())
				Expect(bs.Env.InstallConfig.Codesphere.Domain).To(Equal("cs.example.com"))
				// Custom domains' A records point to the public gateway; the k0s nodes have no external IP.
				Expect(bs.Env.InstallConfig.Codesphere.PublicIP).To(Equal("2.2.2.2"))
				Expect(bs.Env.InstallConfig.Codesphere.Features).To(Equal(map[string]bool{}))
				Expect(bs.Env.InstallConfig.Codesphere.Internal).To(Equal(gcp.DefaultInternalFlags))
				Expect(bs.Env.InstallConfig.Codesphere.Preview).To(Equal(util.StringSliceToBoolMap(gcp.DefaultPreviewFlags)))

				expectedInstallURI := "https://github.com/apps/" + bs.Env.GitHubAppName + "/installations/new"
				Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitHub.OAuth.InstallationURI).To(Equal(expectedInstallURI))
				expectedRedirectURI := "https://cs." + bs.Env.BaseDomain + "/ide/auth/github/callback"
				Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitHub.OAuth.RedirectURI).To(Equal(expectedRedirectURI))
				Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitHub.OAuth.ClientAuthMethod).To(Equal("client_secret_post"))

				issuers := bs.Env.InstallConfig.Cluster.Certificates.Override["issuers"].(map[string]interface{})
				httpIssuer := issuers["letsEncryptHttp"].(map[string]interface{})
				Expect(httpIssuer["enabled"]).To(Equal(true))

				acme := issuers["acme"].(map[string]interface{})
				dnsIssuer := acme["dnsSolver"].(map[string]interface{})
				dnsConfig := dnsIssuer["config"].(map[string]interface{})
				cloudDNS := dnsConfig["cloudDNS"].(map[string]interface{})
				Expect(cloudDNS["project"]).To(Equal(bs.Env.DNSProjectID))

				Expect(bs.Env.InstallConfig.Codesphere.OpenBao).To(BeNil())
			})

			Context("with an encrypted local vault", func() {
				BeforeEach(func() {
					localVaults["fake-secret"] = encryptedLocalVault

					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					icg.EXPECT().WriteUnencryptedVault("fake-secret.plain-1234", true).Return(nil)
					fw.EXPECT().CreateTemp(".", "fake-secret.plain*").Return("fake-secret.plain-1234", nil)
				})

				It("transfers a unique plaintext vault copy", func() {
					nodeClient.EXPECT().CopyFile(mock.Anything, "fake-config-file", "/etc/codesphere/config.yaml").Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, "fake-secret.plain-1234", "/etc/codesphere/secrets/prod.vault.yaml").Return(nil)

					Expect(bs.UpdateInstallConfig()).To(Succeed())
				})

				It("reports a plaintext transfer copy that could not be removed, after encrypting the vault", func() {
					fw.EXPECT().Remove("fake-secret.plain-1234").Return(errors.New("permission denied"))

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()
					nodeClient.EXPECT().HasFile(mock.Anything, "/etc/codesphere/secrets/age_key.txt").Return(true)

					var commands []string

					nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).RunAndReturn(
						func(_ *node.Node, _, command string) error {
							commands = append(commands, command)

							return nil
						})

					err := bs.WritePrimaryDataCenterConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to remove unencrypted vault transfer file"))
					Expect(commands).To(ContainElement(ContainSubstring("sops --encrypt")))
				})
			})

			It("uses the configured datacenter name", func() {
				csEnv.DatacenterName = "staging"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				err := bs.UpdateInstallConfig()
				Expect(err).NotTo(HaveOccurred())

				Expect(bs.Env.InstallConfig.Datacenter.Name).To(Equal("staging"))
			})
			It("does not enable ClickHouse for releases before v1.119.0", func() {
				csEnv.InstallVersion = "codesphere-v1.118.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).NotTo(ContainElement(HaveField("Name", "clickhouse")))
				Expect(bs.Env.InstallConfig.PcApps["applications"]).NotTo(HaveKey("ms-backend-clickhouse"))
			})
			It("enables ClickHouse with schema version v1beta1 from v1.119.0", func() {
				csEnv.InstallVersion = "codesphere-v1.119.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).To(ContainElement(files.ManagedServiceConfig{Name: "clickhouse", SchemaVersion: "v1beta1"}))
			})
			It("does not enable DocumentDB for releases before v1.119.0", func() {
				csEnv.InstallVersion = "codesphere-v1.118.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).NotTo(ContainElement(HaveField("Name", "documentdb")))
				Expect(bs.Env.InstallConfig.PcApps["applications"]).NotTo(HaveKeyWithValue("ms-backend-postgres",
					HaveKeyWithValue("valuesObject", HaveKey("documentdb"))))
			})
			It("enables the DocumentDB provider and sidecar from v1.119.0", func() {
				csEnv.InstallVersion = "codesphere-v1.119.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).To(ContainElement(files.ManagedServiceConfig{Name: "documentdb", SchemaVersion: "v1beta1"}))
				Expect(bs.Env.InstallConfig.PcApps["applications"]).To(HaveKeyWithValue("ms-backend-postgres",
					HaveKeyWithValue("valuesObject", HaveKeyWithValue("documentdb", HaveKeyWithValue("enabled", true)))))
			})
			It("does not enable the removed FerretDB provider, also for releases that still ship it", func() {
				csEnv.InstallVersion = "codesphere-v1.118.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).To(ContainElement(HaveField("Name", "postgres")))
				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).NotTo(ContainElement(HaveField("Name", "ferretdb")))
			})
			It("does not enable Flux for releases before v1.118.0", func() {
				csEnv.InstallVersion = "codesphere-v1.117.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.PcApps["applications"]).NotTo(HaveKey("flux2"))
			})
			It("enables Flux from v1.118.0", func() {
				csEnv.InstallVersion = "codesphere-v1.118.0"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.PcApps["applications"]).To(HaveKeyWithValue("flux2", HaveKeyWithValue("enabled", true)))
			})
			It("enables Flux and managed service defaults for the master package", func() {
				csEnv.InstallVersion = "master"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				apps := bs.Env.InstallConfig.PcApps["applications"]
				Expect(apps).To(HaveKeyWithValue("flux2", HaveKeyWithValue("enabled", true)))
				Expect(apps).To(HaveKeyWithValue("ms-backend-clickhouse", HaveKeyWithValue("enabled", true)))
				Expect(apps).To(HaveKeyWithValue("ms-backend-postgres",
					HaveKeyWithValue("valuesObject", HaveKeyWithValue("documentdb", HaveKeyWithValue("enabled", true)))))
				Expect(bs.Env.InstallConfig.Codesphere.ManagedServices).To(ContainElements(
					HaveField("Name", "clickhouse"), HaveField("Name", "documentdb"), HaveField("Name", "url-shortener")))
			})
			It("keeps configured SSH proxy annotations next to the reserved IP", func() {
				csEnv.SSHProxyIP = "3.3.3.3"
				csEnv.InstallConfig.Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
					Service: &files.SSHWorkspaceProxyServiceConfig{Annotations: map[string]string{"team": "platform"}},
				}

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				Expect(bs.UpdateInstallConfig()).To(Succeed())

				Expect(bs.Env.InstallConfig.Codesphere.SSHWorkspaceProxy.ServiceConfig().Annotations).To(Equal(map[string]string{
					"team":                                "platform",
					"cloud.google.com/load-balancer-ipv4": "3.3.3.3",
				}))
			})
			It("sets the codesphere registry independently of the registry server", func() {
				csEnv.ContainerRegistryURL = "ghcr.io"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				err := bs.UpdateInstallConfig()
				Expect(err).NotTo(HaveOccurred())

				Expect(bs.Env.InstallConfig.Registry.Server).To(Equal("ghcr.io"))
				Expect(bs.Env.InstallConfig.AdditionalRegistries).To(Equal([]files.AdditionalRegistryConfig{
					{Name: "codesphere", Registry: "registry.codesphere.com"},
				}))
				Expect(vault.GetSecret("codesphereRegistryUsername").Fields.Password).To(Equal(gcp.CodesphereRegistryUsername))
				Expect(vault.GetSecret("codesphereRegistryPassword").Fields.Password).To(Equal("portal-api-key"))
			})
			It("replaces the codesphere registry kept from an earlier run and keeps other additional registries", func() {
				csEnv.InstallConfig.AdditionalRegistries = []files.AdditionalRegistryConfig{
					{Name: "other", Registry: "other.example.com"},
					{Name: "codesphere", Registry: "registry.dev.codesphere.com"},
				}

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				err := bs.UpdateInstallConfig()
				Expect(err).NotTo(HaveOccurred())

				Expect(bs.Env.InstallConfig.AdditionalRegistries).To(Equal([]files.AdditionalRegistryConfig{
					{Name: "other", Registry: "other.example.com"},
					{Name: "codesphere", Registry: "registry.codesphere.com"},
				}))
			})
			It("wires the openfga backup config and secrets when a bucket was provisioned", func() {
				csEnv.OpenfgaBackupBucket = "pid-openfga-backup"
				csEnv.OpenfgaBackupAccessKeyID = "access-id"
				csEnv.OpenfgaBackupSecret = "secret-key"

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

				err := bs.UpdateInstallConfig()
				Expect(err).NotTo(HaveOccurred())

				ob := bs.Env.InstallConfig.Codesphere.OpenfgaBackups
				Expect(ob).NotTo(BeNil())
				Expect(ob.Enabled).To(BeTrue())
				Expect(ob.DestinationPath).To(Equal("s3://pid-openfga-backup"))
				Expect(ob.EndpointURL).To(Equal("https://storage.googleapis.com"))

				accessKey := vault.GetSecret(files.SecretOpenfgaDbBackupAccessKeyID)
				Expect(accessKey).NotTo(BeNil())
				Expect(accessKey.Fields.Password).To(Equal("access-id"))

				secretKey := vault.GetSecret(files.SecretOpenfgaDbBackupSecretAccessKey)
				Expect(secretKey).NotTo(BeNil())
				Expect(secretKey.Fields.Password).To(Equal("secret-key"))
			})
			Context("When internal flags are set in CodesphereEnvironment", func() {
				BeforeEach(func() {
					csEnv.InternalFlags = []string{"fake-exp1", "fake-exp2"}
				})
				It("uses those internal flags instead of defaults", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.Internal).To(Equal(csEnv.InternalFlags))
				})
			})
			Context("When preview flags are set in CodesphereEnvironment", func() {
				BeforeEach(func() {
					csEnv.PreviewFlags = []string{"fake-preview1", "fake-preview2"}
				})
				It("uses those preview flags instead of defaults", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.Preview).To(Equal(util.StringSliceToBoolMap(csEnv.PreviewFlags)))
				})
			})
			Context("When feature flags are set in CodesphereEnvironment", func() {
				BeforeEach(func() {
					csEnv.FeatureFlags = []string{"fake-flag1", "fake-flag2"}
				})
				It("uses those feature flags", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.Features).To(Equal(util.StringSliceToBoolMap(csEnv.FeatureFlags)))
				})
			})
			Context("When cluster admin email is set", func() {
				BeforeEach(func() {
					csEnv.ClusterAdminEmail = "admin@codesphere.com"
				})
				It("writes the email to the install config", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.ClusterAdminEmail).To(Equal("admin@codesphere.com"))
				})
			})
			Context("When cluster admin email is not set", func() {
				BeforeEach(func() {
					csEnv.InstallConfig.Codesphere.ClusterAdminEmail = "existing@codesphere.com"
				})
				It("keeps the value of an existing config", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.ClusterAdminEmail).To(Equal("existing@codesphere.com"))
				})
			})
			Context("When GitHub App name is not set ", func() {
				BeforeEach(func() {
					csEnv.GitHubAppName = ""
				})
				It("skips setting GitHub OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitHub).To(BeNil())
				})
			})

			Context("When GitLab credentials are set", func() {
				BeforeEach(func() {
					csEnv.GitLabAppClientID = "gitlab-app-client-id"
					csEnv.GitLabAppClientSecret = "gitlab-app-client-secret"
				})
				It("sets GitLab OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.Enabled).To(BeTrue())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.URL).To(Equal("https://gitlab.com"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.API.BaseURL).To(Equal("https://gitlab.com"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.OAuth.Issuer).To(Equal("https://gitlab.com"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.OAuth.AuthorizationEndpoint).To(Equal("https://gitlab.com/oauth/authorize"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.OAuth.TokenEndpoint).To(Equal("https://gitlab.com/oauth/token"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.OAuth.ClientAuthMethod).To(Equal("client_secret_post"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab.OAuth.RedirectURI).To(Equal("https://cs.example.com/ide/auth/gitlab/callback"))
					Expect(vault.GetSecret(files.SecretGitlabAppClientID).Fields.Password).To(Equal("gitlab-app-client-id"))
					Expect(vault.GetSecret(files.SecretGitlabAppClientSecret).Fields.Password).To(Equal("gitlab-app-client-secret"))
				})
			})

			Context("When GitLab credentials are not set", func() {
				It("skips setting GitLab OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.GitLab).To(BeNil())
				})
			})

			Context("When Bitbucket credentials are set", func() {
				BeforeEach(func() {
					csEnv.BitbucketAppClientID = "bitbucket-app-client-id"
					csEnv.BitbucketAppClientSecret = "bitbucket-app-client-secret"
				})
				It("sets Bitbucket OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.Enabled).To(BeTrue())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.URL).To(Equal("https://bitbucket.org"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.API.BaseURL).To(Equal("https://api.bitbucket.org/2.0"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.OAuth.Issuer).To(Equal("https://bitbucket.org"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.OAuth.AuthorizationEndpoint).To(Equal("https://bitbucket.org/site/oauth2/authorize"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.OAuth.TokenEndpoint).To(Equal("https://bitbucket.org/site/oauth2/access_token"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.OAuth.ClientAuthMethod).To(Equal("client_secret_post"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket.OAuth.RedirectURI).To(Equal("https://cs.example.com/ide/auth/bitbucket/callback"))
					Expect(vault.GetSecret(files.SecretBitbucketAppsClientID).Fields.Password).To(Equal("bitbucket-app-client-id"))
					Expect(vault.GetSecret(files.SecretBitbucketAppsClientSecret).Fields.Password).To(Equal("bitbucket-app-client-secret"))
				})
			})

			Context("When Bitbucket credentials are not set", func() {
				It("skips setting Bitbucket OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.Bitbucket).To(BeNil())
				})
			})

			Context("When Azure DevOps credentials are set", func() {
				BeforeEach(func() {
					csEnv.AzureDevOpsAppClientID = "azure-devops-app-client-id"
					csEnv.AzureDevOpsAppClientSecret = "azure-devops-app-client-secret"
				})
				It("sets Azure DevOps OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.Enabled).To(BeTrue())
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.URL).To(Equal("https://dev.azure.com"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.API.BaseURL).To(Equal("https://dev.azure.com"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.Issuer).To(Equal("https://login.microsoftonline.com/common/v2.0"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.AuthorizationEndpoint).To(Equal("https://login.microsoftonline.com/common/oauth2/v2.0/authorize"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.TokenEndpoint).To(Equal("https://login.microsoftonline.com/common/oauth2/v2.0/token"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.ClientAuthMethod).To(Equal("client_secret_post"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.Scope).To(Equal("openid offline_access https://app.vssps.visualstudio.com/vso.code_full"))
					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps.OAuth.RedirectURI).To(Equal("https://cs.example.com/ide/auth/azure-dev-ops/callback"))
					Expect(vault.GetSecret(files.SecretAzureDevOpsAppClientID).Fields.Password).To(Equal("azure-devops-app-client-id"))
					Expect(vault.GetSecret(files.SecretAzureDevOpsAppClientSecret).Fields.Password).To(Equal("azure-devops-app-client-secret"))
				})
			})

			Context("When Azure DevOps credentials are not set", func() {
				It("skips setting Azure DevOps OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.GitProviders.AzureDevOps).To(BeNil())
				})
			})

			Context("When OIDC OAuth provider is fully configured", func() {
				BeforeEach(func() {
					csEnv.OidcIssuerURL = "https://dev-idp.example.com"
					csEnv.OidcClientID = "oidc-client-id"
					csEnv.OidcClientSecret = "oidc-client-secret"
					csEnv.OidcProviderName = "MyIDP"
				})
				It("sets OIDC OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.OAuth).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.Type).To(Equal("oidc"))
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.Enabled).To(BeTrue())
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.Name).To(Equal("MyIDP"))
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.IssuerURL).To(Equal("https://dev-idp.example.com"))
					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.Scopes).To(Equal([]string{"openid", "profile", "email"}))
					Expect(vault.GetSecret(files.SecretOidcClientID).Fields.Password).To(Equal("oidc-client-id"))
					Expect(vault.GetSecret(files.SecretOidcClientSecret).Fields.Password).To(Equal("oidc-client-secret"))
				})
			})

			Context("When OIDC OAuth provider name is not set", func() {
				BeforeEach(func() {
					csEnv.OidcIssuerURL = "https://dev-idp.example.com"
					csEnv.OidcClientID = "oidc-client-id"
					csEnv.OidcClientSecret = "oidc-client-secret"
				})
				It("defaults OIDC provider name to OIDC", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.OAuth.Oidc.Name).To(Equal(files.DefaultOidcProviderName))
				})
			})

			Context("When OIDC OAuth provider is not configured", func() {
				It("skips setting OIDC OAuth configuration", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.OAuth).To(BeNil())
				})
			})

			Context("When CentralOtel credentials are fully set", func() {
				BeforeEach(func() {
					csEnv.CentralOtelUsername = "otel-user"
					csEnv.CentralOtelPassword = "otel-password"
				})
				It("sets CentralOtel credentials in install config with Enabled true", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Cluster.Monitoring).NotTo(BeNil())
					centralOtel := bs.Env.InstallConfig.Cluster.Monitoring.CentralOtelExport
					Expect(centralOtel).NotTo(BeNil())
					Expect(centralOtel.Enabled).To(BeTrue())
					Expect(centralOtel.Username).To(Equal("otel-user"))
					Expect(centralOtel.Password).To(Equal("otel-password"))
				})
				It("stores CentralOtel username and password in the vault", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					secret := vault.GetSecret(files.SecretCentralOtelCreds)
					Expect(secret).NotTo(BeNil())
					Expect(secret.Fields).NotTo(BeNil())
					Expect(secret.Fields.Username).To(Equal("otel-user"))
					Expect(secret.Fields.Password).To(Equal("otel-password"))
				})
			})

			Context("When only CentralOtel username is set", func() {
				BeforeEach(func() {
					csEnv.CentralOtelUsername = "otel-user"
					csEnv.CentralOtelPassword = ""
				})
				It("skips setting CentralOtel credentials", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Cluster.Monitoring).To(BeNil())
				})
			})

			Context("When only CentralOtel password is set", func() {
				BeforeEach(func() {
					csEnv.CentralOtelUsername = ""
					csEnv.CentralOtelPassword = "otel-password"
				})
				It("skips setting CentralOtel credentials", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Cluster.Monitoring).To(BeNil())
				})
			})

			Context("When CentralOtel credentials are not set", func() {
				It("leaves Monitoring.CentralOtel nil", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Cluster.Monitoring).To(BeNil())
				})
			})

			Context("When the installation is airgapped", func() {
				BeforeEach(func() {
					csEnv.Airgapped = true

					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()
				})

				It("uses the self-signed issuer and disables ACME without requesting EAB credentials", func() {
					csEnv.GoogleACMEIssuer = true

					Expect(bs.UpdateInstallConfig()).To(Succeed())

					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Type).To(Equal(files.CertIssuerTypeSelfSigned))
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme).To(BeNil())
					issuers := bs.Env.InstallConfig.Cluster.Certificates.Override["issuers"].(map[string]interface{})
					Expect(issuers["acme"].(map[string]interface{})["enabled"]).To(BeFalse())
					Expect(issuers["letsEncryptHttp"].(map[string]interface{})["enabled"]).To(BeFalse())
				})

				It("replaces recovered ACME settings while preserving the ingress CA and unrelated overrides", func() {
					csEnv.InstallConfig.Codesphere.CertIssuer = &files.CertIssuerConfig{
						Type: files.CertIssuerTypeACME,
						Acme: &files.ACMEConfig{},
					}
					csEnv.InstallConfig.Cluster.Certificates.CA.CertPem = "existing-ca"
					csEnv.InstallConfig.Cluster.Certificates.Override = files.ChartOverride{
						"issuers": files.ChartOverride{
							"acme":            files.ChartOverride{"enabled": true},
							"letsEncryptHttp": files.ChartOverride{"enabled": true},
						},
						"customValue": "preserved",
					}

					Expect(bs.UpdateInstallConfig()).To(Succeed())

					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Type).To(Equal(files.CertIssuerTypeSelfSigned))
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme).To(BeNil())
					Expect(bs.Env.InstallConfig.Cluster.Certificates.CA.CertPem).To(Equal("existing-ca"))
					Expect(bs.Env.InstallConfig.Cluster.Certificates.Override["customValue"]).To(Equal("preserved"))
					issuers := bs.Env.InstallConfig.Cluster.Certificates.Override["issuers"].(map[string]interface{})
					Expect(issuers["acme"].(map[string]interface{})["enabled"]).To(BeFalse())
					Expect(issuers["letsEncryptHttp"].(map[string]interface{})["enabled"]).To(BeFalse())
				})
			})

			Context("When Google ACME issuer is enabled", func() {
				BeforeEach(func() {
					csEnv.GoogleACMEIssuer = true
				})
				It("requests EAB credentials from Public CA and uses them in the ACME config", func() {
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("fake-eab-key-id", "fake-eab-mac-key", nil).Once()
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("fake-cd-eab-key-id", "fake-cd-eab-mac-key", nil).Once()
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme.Server).To(Equal("https://dv.acme-v02.api.pki.goog/directory"))
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme.EABKeyID).To(Equal("fake-eab-key-id"))
					Expect(vault.GetSecret(files.SecretAcmeEabMacKey).Fields.Password).To(Equal("fake-eab-mac-key"))
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme.CustomDomainsEABKeyID).To(Equal("fake-cd-eab-key-id"))
					Expect(vault.GetSecret(files.SecretAcmeCustomDomainsEabMacKey).Fields.Password).To(Equal("fake-cd-eab-mac-key"))

					issuers := bs.Env.InstallConfig.Cluster.Certificates.Override["issuers"].(map[string]interface{})
					httpIssuer := issuers["letsEncryptHttp"].(map[string]interface{})
					Expect(httpIssuer["enabled"]).To(Equal(false))
				})
				It("returns an error when the publicca API call fails", func() {
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("", "", fmt.Errorf("api boom"))

					err := bs.UpdateInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to obtain Google Public CA EAB credentials"))
				})
				It("returns an error when the second public API call for custom domains fails", func() {
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("fake-eab-key-id", "fake-eab-mac-key", nil).Once()
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("", "", fmt.Errorf("api boom")).Once()

					err := bs.UpdateInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to obtain Google Public CA EAB credentials for custom domains"))
				})
				It("returns an error when both EAB key IDs are the same", func() {
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("same-eab-key-id", "fake-eab-mac-key", nil).Once()
					gc.EXPECT().CreatePublicCAExternalAccountKey(mock.Anything).Return("same-eab-key-id", "fake-cd-eab-mac-key", nil).Once()

					err := bs.UpdateInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("google Public CA returned the same EAB key ID for the default and custom-domains ACME accounts"))
				})
			})

			Context("When ACME staging is enabled", func() {
				BeforeEach(func() {
					csEnv.ACMEStaging = true
				})

				It("uses the Let's Encrypt staging directory", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer).NotTo(BeNil())
					Expect(bs.Env.InstallConfig.Codesphere.CertIssuer.Acme.Server).To(Equal("https://acme-staging-v02.api.letsencrypt.org/directory"))
				})
			})

			Context("When OpenBao config is set", func() {
				BeforeEach(func() {
					csEnv.OpenBaoURI = "https://openbao.example.com"
					csEnv.OpenBaoPassword = "fake-password"
					csEnv.OpenBaoUser = "fake-username"
					csEnv.OpenBaoEngine = "fake-engine"
				})
				It("sets OpenBao config in install config", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.OpenBao.URI).To(Equal("https://openbao.example.com"))
					Expect(vault.GetSecret(files.SecretOpenBaoPassword).Fields.Password).To(Equal("fake-password"))
					Expect(bs.Env.InstallConfig.Codesphere.OpenBao.User).To(Equal("fake-username"))
					Expect(bs.Env.InstallConfig.Codesphere.OpenBao.Engine).To(Equal("fake-engine"))
				})
			})
			Context("When external Loki config is set", func() {
				BeforeEach(func() {
					csEnv.ExternalLokiEndpoint = "https://loki.example.com/loki/api/v1/push"
					csEnv.ExternalLokiSecret = "fake-loki-password"
					csEnv.ExternalLokiUser = "fake-loki-user"
				})
				It("sets Grafana Alloy Loki config", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					loki := bs.Env.InstallConfig.Cluster.Monitoring.GrafanaAlloy.Loki
					Expect(bs.Env.InstallConfig.Cluster.Monitoring.GrafanaAlloy.Enabled).To(BeTrue())
					Expect(loki.Endpoint).To(Equal("https://loki.example.com/loki/api/v1/push"))
					Expect(loki.Password).To(Equal("fake-loki-password"))
					Expect(loki.User).To(Equal("fake-loki-user"))
				})
				It("stores External Loki credentials in the vault", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					secret := vault.GetSecret(files.SecretLokiGatewayBasicAuthPassword)
					Expect(secret).NotTo(BeNil())
					Expect(secret.Fields).NotTo(BeNil())
					Expect(secret.Fields.Password).To(Equal("fake-loki-password"))
				})
			})
			Context("When only external Loki endpoint is set", func() {
				BeforeEach(func() {
					csEnv.ExternalLokiEndpoint = "https://loki.example.com/loki/api/v1/push"
				})
				It("sets Grafana Alloy Loki config without a password secret", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					loki := bs.Env.InstallConfig.Cluster.Monitoring.GrafanaAlloy.Loki
					Expect(loki.Endpoint).To(Equal("https://loki.example.com/loki/api/v1/push"))
					Expect(loki.Password).To(BeEmpty())
					Expect(loki.User).To(BeEmpty())
				})
			})

			Context("When Prometheus remote write is fully configured", func() {
				BeforeEach(func() {
					csEnv.PrometheusRemoteWriteURL = "https://prometheus.example.com/api/v1/write"
					csEnv.PrometheusRemoteWriteUser = "prom-user"
					csEnv.PrometheusRemoteWritePassword = "prom-password"
				})
				It("sets Prometheus remote write config", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					rw := bs.Env.InstallConfig.Cluster.Monitoring.Prometheus.RemoteWrite
					Expect(rw).NotTo(BeNil())
					Expect(rw.Enabled).To(BeTrue())
					Expect(rw.URL).To(Equal("https://prometheus.example.com/api/v1/write"))
					Expect(rw.ClusterName).To(Equal(csEnv.DatacenterName))
					Expect(rw.Username).To(Equal("prom-user"))
					Expect(vault.GetSecret("promRemoteWritePassword").Fields.Password).To(Equal("prom-password"))
				})
			})

			Context("When Prometheus remote write URL is not set", func() {
				It("leaves Prometheus remote write nil", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Cluster.Monitoring).To(BeNil())
				})
			})

			Context("When CentralOtelPassword is set", func() {
				BeforeEach(func() {
					csEnv.CentralOtelPassword = "otel-secret"
					csEnv.CentralOtelEndpoint = "https://otel.example.com"
					csEnv.CentralOtelSpanMetrics = true
				})
				It("sets TelemetryExport with RemoteExport true", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					te := bs.Env.InstallConfig.Codesphere.TelemetryExport
					Expect(te).NotTo(BeNil())
					Expect(te.RemoteEndpoint).To(Equal("https://otel.example.com"))
					Expect(te.RemoteExport).To(BeTrue())
					Expect(te.Traces).To(BeFalse())
					Expect(te.SpanMetrics).To(BeTrue())
				})
			})

			Context("When LocalTraceEndpoint is set (no password)", func() {
				BeforeEach(func() {
					csEnv.LocalTraceEndpoint = "http://localhost:4318"
					csEnv.CentralOtelEndpoint = "https://otel.example.com"
				})
				It("sets TelemetryExport with Traces true and RemoteExport false", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					te := bs.Env.InstallConfig.Codesphere.TelemetryExport
					Expect(te).NotTo(BeNil())
					Expect(te.RemoteEndpoint).To(Equal("https://otel.example.com"))
					Expect(te.RemoteExport).To(BeFalse())
					Expect(te.Traces).To(BeTrue())
					Expect(te.TraceEndpoint).To(Equal("http://localhost:4318"))
					Expect(te.SpanMetrics).To(BeFalse())
				})
			})

			Context("When both CentralOtelPassword and CentralOtelEndpoint are set", func() {
				BeforeEach(func() {
					csEnv.CentralOtelPassword = "otel-secret"
					csEnv.CentralOtelEndpoint = "https://otel.example.com"
					csEnv.CentralOtelSpanMetrics = true
				})
				It("sets TelemetryExport with both RemoteExport and Traces true", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					te := bs.Env.InstallConfig.Codesphere.TelemetryExport
					Expect(te).NotTo(BeNil())
					Expect(te.RemoteEndpoint).To(Equal("https://otel.example.com"))
					Expect(te.RemoteExport).To(BeTrue())
					Expect(te.Traces).To(BeFalse())
					Expect(te.SpanMetrics).To(BeTrue())
				})
			})

			Context("When neither CentralOtelPassword nor LocalTraceEndpoint are set", func() {
				It("leaves TelemetryExport nil", func() {
					icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(bs.Env.InstallConfig.Codesphere.TelemetryExport).To(BeNil())
				})
			})
		})

		Describe("Invalid cases", func() {
			It("fails when no codesphere registry is given", func() {
				csEnv.CodesphereRegistry = ""

				err := bs.UpdateInstallConfig()
				Expect(err).To(MatchError(ContainSubstring("codesphere registry is not set")))
			})

			It("fails when no codesphere registry password is given", func() {
				csEnv.CodesphereRegistryPassword = ""

				err := bs.UpdateInstallConfig()
				Expect(err).To(MatchError(ContainSubstring("codesphere registry password is not set")))
			})

			// A resumed bootstrap restores the gateway IP from its infra file, which may predate it.
			It("fails when the data center has no public gateway IP", func() {
				csEnv.PublicGatewayIP = ""

				err := bs.UpdateInstallConfig()
				Expect(err).To(MatchError(ContainSubstring("data center 1 has no public gateway IP")))
			})

			It("fails when GenerateSecrets fails", func() {
				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(fmt.Errorf("generate error"))

				err := bs.UpdateInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to generate secrets"))
			})

			It("fails when WriteInstallConfig fails", func() {
				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(fmt.Errorf("write error"))

				err := bs.UpdateInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to write config file"))
			})

			It("fails when WriteVault fails", func() {
				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(fmt.Errorf("vault write error"))

				err := bs.UpdateInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to write vault file"))
			})

			It("fails when CopyFile config fails", func() {
				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(fmt.Errorf("copy error")).Once()

				err := bs.UpdateInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy install config to jumpbox"))
			})

			It("fails when CopyFile secrets fails", func() {
				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
				icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
				icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

				nodeClient.EXPECT().CopyFile(mock.Anything, "fake-config-file", mock.Anything).Return(nil).Once()
				nodeClient.EXPECT().CopyFile(mock.Anything, "fake-secret", mock.Anything).Return(fmt.Errorf("copy error")).Once()

				err := bs.UpdateInstallConfig()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy secrets file to jumpbox"))
			})
		})

		Describe("ExistingConfigUsed", func() {
			BeforeEach(func() {
				csEnv.ExistingConfigUsed = true

				icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
			})

			Context("with unchanged IP and existing key", func() {
				BeforeEach(func() {
					caKey, caCert, err := secrets.GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
					Expect(err).NotTo(HaveOccurred())

					key, cert, err := secrets.GenerateServerCertificate(caKey, caCert, "postgres", []string{"10.0.0.1"})
					Expect(err).NotTo(HaveOccurred())

					vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresCaKeyPem, File: &files.SecretFile{Name: "ca.key", Content: caKey}})
					vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresPrimaryServerKeyPem, File: &files.SecretFile{Name: "primary.key", Content: key}})

					csEnv.InstallConfig.Postgres.CACertPem = caCert
					csEnv.InstallConfig.Postgres.Primary.IP = "10.0.0.1"
					csEnv.InstallConfig.Postgres.Primary.Hostname = "postgres"
					csEnv.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem = cert
				})

				It("preserves existing cert/key without regeneration", func() {
					origKey := vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem).File.Content
					origCert := csEnv.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem

					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					Expect(vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem).File.Content).To(Equal(origKey))
					Expect(bs.Env.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem).To(Equal(origCert))
				})
			})

			Context("with changed IP", func() {
				BeforeEach(func() {
					caKey, caCert, err := secrets.GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
					Expect(err).NotTo(HaveOccurred())

					key, cert, err := secrets.GenerateServerCertificate(caKey, caCert, "postgres", []string{"10.0.0.99"})
					Expect(err).NotTo(HaveOccurred())

					vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresCaKeyPem, File: &files.SecretFile{Name: "ca.key", Content: caKey}})
					vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresPrimaryServerKeyPem, File: &files.SecretFile{Name: "primary.key", Content: key}})

					csEnv.InstallConfig.Postgres.CACertPem = caCert
					csEnv.InstallConfig.Postgres.Primary.IP = "10.0.0.99"
					csEnv.InstallConfig.Postgres.Primary.Hostname = "postgres"
					csEnv.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem = cert
				})

				It("regenerates cert/key for the new IP", func() {
					origKey := vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem).File.Content

					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					// IP should be updated to the PostgreSQLNode's InternalIP ("10.0.0.1" from fakeNode)
					Expect(bs.Env.InstallConfig.Postgres.Primary.IP).To(Equal("10.0.0.1"))
					// Key should be regenerated in vault
					newKey := vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem).File.Content
					Expect(newKey).NotTo(Equal(origKey))
					Expect(newKey).NotTo(BeEmpty())
					// New cert/key should match
					err = secrets.ValidateCertKeyPair(
						bs.Env.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem,
						newKey,
					)
					Expect(err).NotTo(HaveOccurred())
				})
			})

			Context("with empty PrivateKey (not loaded from vault)", func() {
				BeforeEach(func() {
					caKey, caCert, err := secrets.GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
					Expect(err).NotTo(HaveOccurred())

					vault.SetSecret(files.SecretEntry{Name: files.SecretPostgresCaKeyPem, File: &files.SecretFile{Name: "ca.key", Content: caKey}})

					csEnv.InstallConfig.Postgres.CACertPem = caCert
					csEnv.InstallConfig.Postgres.Primary.IP = "10.0.0.1"
					csEnv.InstallConfig.Postgres.Primary.Hostname = "postgres"
				})

				It("generates new cert/key pair", func() {
					icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
					icg.EXPECT().WriteVault("fake-secret", true).Return(nil)
					nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()

					err := bs.UpdateInstallConfig()
					Expect(err).NotTo(HaveOccurred())

					newKey := vault.GetSecret(files.SecretPostgresPrimaryServerKeyPem)
					Expect(newKey).NotTo(BeNil())
					Expect(newKey.File.Content).NotTo(BeEmpty())
					Expect(bs.Env.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem).NotTo(BeEmpty())
					err = secrets.ValidateCertKeyPair(
						bs.Env.InstallConfig.Postgres.Primary.SSLConfig.ServerCertPem,
						newKey.File.Content,
					)
					Expect(err).NotTo(HaveOccurred())
				})
			})

			Context("with missing CA cert (cert generation fails)", func() {
				BeforeEach(func() {
					csEnv.InstallConfig.Postgres.CACertPem = ""
					csEnv.InstallConfig.Postgres.Primary.IP = "10.0.0.1"
					csEnv.InstallConfig.Postgres.Primary.Hostname = "postgres"
				})

				It("returns an error", func() {
					err := bs.UpdateInstallConfig()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("postgres CA key not found in vault"))
				})
			})
		})
	})

	Describe("EnsureAgeKey", func() {
		Describe("Valid EnsureAgeKey", func() {
			It("generates key if missing", func() {
				nodeClient.EXPECT().HasFile(mock.MatchedBy(jumpboxMatcher), "/etc/codesphere/secrets/age_key.txt").Return(false)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p /etc/codesphere/secrets; age-keygen -o /etc/codesphere/secrets/age_key.txt").Return(nil)

				err := bs.EnsureAgeKey()
				Expect(err).NotTo(HaveOccurred())
			})

			It("skips if key exists", func() {
				nodeClient.EXPECT().HasFile(mock.MatchedBy(jumpboxMatcher), "/etc/codesphere/secrets/age_key.txt").Return(true)

				err := bs.EnsureAgeKey()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Describe("Invalid cases", func() {
			It("fails when age-keygen command fails", func() {
				nodeClient.EXPECT().HasFile(mock.MatchedBy(jumpboxMatcher), "/etc/codesphere/secrets/age_key.txt").Return(false)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p /etc/codesphere/secrets; age-keygen -o /etc/codesphere/secrets/age_key.txt").Return(fmt.Errorf("ouch"))

				err := bs.EnsureAgeKey()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to generate age key on jumpbox"))
			})
		})
	})

	Describe("EncryptVault", func() {
		const (
			encryptCommand         = "sops --encrypt --age $(age-keygen -y /etc/codesphere/secrets/age_key.txt) --output /etc/codesphere/secrets/prod.vault.yaml.enc /etc/codesphere/secrets/prod.vault.yaml && mv /etc/codesphere/secrets/prod.vault.yaml.enc /etc/codesphere/secrets/prod.vault.yaml"
			removeBackupCommand    = "rm -f /etc/codesphere/secrets/prod.vault.yaml.bak"
			removePlaintextCommand = "rm -f /etc/codesphere/secrets/prod.vault.yaml /etc/codesphere/secrets/prod.vault.yaml.enc"
		)

		Describe("Valid EncryptVault", func() {
			It("encrypts the vault without keeping a plaintext backup", func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", encryptCommand).Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", removeBackupCommand).Return(nil)

				err := bs.EncryptVault()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Describe("Invalid cases", func() {
			It("removes the plaintext vault when sops encrypt fails", func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", encryptCommand).Return(fmt.Errorf("encrypt error"))
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", removePlaintextCommand).Return(nil)

				err := bs.EncryptVault()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to encrypt vault on jumpbox"))
			})

			It("reports a plaintext vault that could not be removed after a failed encryption", func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", encryptCommand).Return(fmt.Errorf("encrypt error"))
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", removePlaintextCommand).Return(fmt.Errorf("rm error"))

				err := bs.EncryptVault()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to encrypt vault on jumpbox"))
				Expect(err.Error()).To(ContainSubstring("failed to remove plaintext vault from jumpbox"))
			})

			It("keeps the encrypted vault when the old backup cannot be removed", func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", encryptCommand).Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", removeBackupCommand).Return(fmt.Errorf("rm error"))

				err := bs.EncryptVault()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to remove plaintext vault backup from jumpbox"))
			})
		})
	})
})
