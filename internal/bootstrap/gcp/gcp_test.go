// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"cloud.google.com/go/artifactregistry/apiv1/artifactregistrypb"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/bootstrap/datacenter"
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
	"golang.org/x/crypto/ssh"
	"google.golang.org/api/cloudbilling/v1"
	"google.golang.org/api/dns/v1"
)

func jumpboxMatcher(node *node.Node) bool {
	return node.GetName() == "jumpbox"
}

var _ = Describe("GCP Bootstrapper", func() {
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
		localVaults = map[string][]byte{"": nil, "fake-secret": nil, "fake-secret-dc2": nil}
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
			ProjectName:                "test-project",
			ProjectTTL:                 "1h",
			SecretsDir:                 "/etc/codesphere/secrets",
			BillingAccount:             "test-billing-account",
			Region:                     "us-central1",
			Zone:                       "us-central1-a",
			DatacenterID:               1,
			BaseDomain:                 "example.com",
			DNSProjectID:               "dns-project",
			DNSZoneName:                "test-zone",
			SSHPublicKeyPath:           "key.pub",
			ProjectID:                  "pid",
			CodesphereRegistry:         installer.CodesphereRegistryURL,
			CodesphereRegistryPassword: "portal-api-key",
			InternalFlags:              gcp.DefaultInternalFlags,
			PreviewFlags:               gcp.DefaultPreviewFlags,
			FeatureFlags:               gcp.DefaultFeatureFlags,
			RootDiskSize:               50,
			RegistryType:               gcp.RegistryTypeLocalContainer,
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
	Describe("NewBootstrapper", func() {
		It("creates a valid Bootstrapper", func() {
			csEnv = &gcp.CodesphereEnvironment{}

			Expect(bs).NotTo(BeNil())
		})
	})

	Describe("ValidateInput ACME issuer", func() {
		It("rejects selecting Let's Encrypt staging and Google Public CA together", func() {
			csEnv.ACMEStaging = true
			csEnv.GoogleACMEIssuer = true

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("acme-staging cannot be combined with google-acme-issuer")))
		})
	})

	Describe("ValidateInput Codesphere-only install", func() {
		BeforeEach(func() {
			csEnv.InstallCodesphereOnly = true
			csEnv.RegistryType = gcp.RegistryTypeArtifactRegistry
		})

		It("rejects a Codesphere-only install without a version or local package", func() {
			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("install-codesphere-only requires install-version or install-local")))
		})

		Context("when the config is recovered from the jumpbox", func() {
			BeforeEach(func() {
				csEnv.RecoverConfig = true
			})

			It("accepts a Codesphere-only install of a local package", func() {
				csEnv.InstallLocal = "installer-lite.tar.gz"

				fw.EXPECT().Exists("installer-lite.tar.gz").Return(true)

				Expect(bs.ValidateInput()).To(Succeed())
			})

			It("accepts a Codesphere-only install of a released version", func() {
				csEnv.InstallVersion = "v1.2.3"

				mockPortalClient.EXPECT().GetBuild(portal.CodesphereProduct, "codesphere-v1.2.3", "").Return(portal.Build{
					Hash:      "abc1234567890",
					Artifacts: []portal.Artifact{{Filename: "installer-lite.tar.gz"}},
				}, nil)

				Expect(bs.ValidateInput()).To(Succeed())
			})
		})

		// A vault kept locally from the first bootstrap lacks the kubeconfig that "oms install k0s"
		// added to the jumpbox's copy, so uploading it would break the install.
		It("rejects a Codesphere-only install without recover-config, even when local config files exist", func() {
			csEnv.InstallLocal = "installer-lite.tar.gz"

			fw.EXPECT().Exists(mock.Anything).Return(true).Maybe()

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("install-codesphere-only requires recover-config")))
		})
	})

	Describe("ValidateInput remote OMS binary", func() {
		BeforeEach(func() {
			csEnv.RemoteOmsBinaryPath = "./bin/oms-linux-amd64"
		})

		It("accepts an existing local binary", func() {
			fw.EXPECT().Exists(csEnv.RemoteOmsBinaryPath).Return(true)

			Expect(bs.ValidateInput()).To(Succeed())
		})

		It("rejects a missing local binary", func() {
			fw.EXPECT().Exists(csEnv.RemoteOmsBinaryPath).Return(false)

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("remote OMS binary not found")))
		})
	})

	Describe("ValidateInput pc-apps values", func() {
		It("rejects a missing values file", func() {
			csEnv.PCAppsValues = []string{"base.yaml"}

			fw.EXPECT().Exists("base.yaml").Return(false)

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("pc-apps values file not found at path: base.yaml")))
		})
	})

	Describe("ValidateInput registry params", func() {
		It("rejects an unknown registry type", func() {
			csEnv.RegistryType = "guthub"

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring(`unsupported registry type "guthub"`)))
		})

		It("rejects an empty registry type", func() {
			csEnv.RegistryType = ""

			Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("unsupported registry type")))
		})

		It("accepts the local container registry without GitHub credentials", func() {
			Expect(bs.ValidateInput()).To(Succeed())
		})

		Context("when the installation is airgapped", func() {
			BeforeEach(func() {
				csEnv.Airgapped = true
			})

			It("accepts the local container registry", func() {
				Expect(bs.ValidateInput()).To(Succeed())
			})

			It("rejects the GitHub registry", func() {
				csEnv.RegistryType = gcp.RegistryTypeGitHub
				csEnv.GitHubPAT = "fake-pat"
				csEnv.RegistryUser = "fake-registry-user"

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring(`airgapped installations require the local-container registry type, got "github"`)))
			})

			It("rejects the Artifact Registry", func() {
				csEnv.RegistryType = gcp.RegistryTypeArtifactRegistry

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring(`airgapped installations require the local-container registry type, got "artifact-registry"`)))
			})
		})

		// The PAT also grants GitHub team access, which needs no registry user.
		It("accepts a PAT alone for a local container registry it does not install into", func() {
			csEnv.GitHubPAT = "fake-pat"

			Expect(bs.ValidateInput()).To(Succeed())
		})

		// The installation mirrors the package images from ghcr.io into the local registry.
		Context("when the local container registry is installed into", func() {
			BeforeEach(func() {
				csEnv.InstallVersion = "v1.2.3"
				csEnv.GitHubPAT = "fake-pat"
				csEnv.RegistryUser = "fake-registry-user"

				mockPortalClient.EXPECT().GetBuild(portal.CodesphereProduct, "codesphere-v1.2.3", mock.Anything).Return(portal.Build{
					Artifacts: []portal.Artifact{{Filename: "installer-lite.tar.gz"}},
				}, nil).Maybe()
			})

			It("accepts full GitHub credentials", func() {
				Expect(bs.ValidateInput()).To(Succeed())
			})

			It("rejects a missing PAT", func() {
				csEnv.GitHubPAT = ""

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("github-pat must be set to mirror")))
			})

			It("rejects a missing registry user", func() {
				csEnv.RegistryUser = ""

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("registry-user must be set to mirror")))
			})

			It("requires the credentials for a local package too", func() {
				csEnv.InstallVersion = ""
				csEnv.InstallLocal = "installer-lite.tar.gz"
				csEnv.GitHubPAT = ""
				csEnv.RegistryUser = ""

				fw.EXPECT().Exists(mock.Anything).Return(true).Maybe()

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("github-pat must be set to mirror")))
			})
		})

		Context("when the GitHub registry is selected", func() {
			BeforeEach(func() {
				csEnv.RegistryType = gcp.RegistryTypeGitHub
				csEnv.GitHubPAT = "fake-pat"
				csEnv.RegistryUser = "fake-registry-user"
			})

			It("accepts full GitHub credentials", func() {
				Expect(bs.ValidateInput()).To(Succeed())
			})

			It("rejects a missing PAT", func() {
				csEnv.GitHubPAT = ""

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("github-pat must be set")))
			})

			It("rejects a missing registry user", func() {
				csEnv.RegistryUser = ""

				Expect(bs.ValidateInput()).To(MatchError(ContainSubstring("registry-user must be set")))
			})
		})
	})

	Describe("Bootstrap", func() {
		BeforeEach(func() {
			csEnv.InstallConfig = &files.RootConfig{Registry: &files.RegistryConfig{}}
			csEnv.ControlPlaneNodes = []*node.Node{}
			csEnv.CephNodes = []*node.Node{}
			csEnv.PostgreSQLNode = nil
			csEnv.Jumpbox = nil
			csEnv.ProjectID = ""
		})

		It("runs bootstrap successfully", func() {
			bs.Env.RegistryType = gcp.RegistryTypeArtifactRegistry
			bs.Env.WriteConfig = true

			// EnsureInstallConfig
			fw.EXPECT().Exists("fake-config-file").Return(false)
			icg.EXPECT().ApplyProfile("minimal").Return(nil)
			// Returning a real install config to avoid nil pointer dereferences later
			icg.EXPECT().GetInstallConfig().RunAndReturn(func() *files.RootConfig {
				realIcm := newPlainInstallConfigManager()
				_ = realIcm.ApplyProfile("minimal")

				return realIcm.GetInstallConfig()
			})

			projectID := "test-project-12345"

			// EnsureSecrets
			icg.EXPECT().LoadVaultFromFileOrCreate("fake-secret").Return(nil)
			icg.EXPECT().GetVault().Return(&files.InstallVault{})

			// EnsureProject
			gc.EXPECT().GetProjectByName(mock.Anything, "test-project").Return(nil, fmt.Errorf("project not found: test-project"))
			gc.EXPECT().CreateProjectID("test-project").Return(projectID)
			gc.EXPECT().CreateProject(mock.Anything, mock.Anything, "test-project", mock.Anything).Return(mock.Anything, nil)

			// WriteInfraFile
			fw.EXPECT().MkdirAll(mock.Anything, os.FileMode(0755)).Return(nil)
			fw.EXPECT().WriteFile(mock.Anything, mock.Anything, os.FileMode(0644)).Return(nil)

			// EnsureBilling
			gc.EXPECT().GetBillingInfo(projectID).Return(&cloudbilling.ProjectBillingInfo{BillingEnabled: false}, nil)
			gc.EXPECT().EnableBilling(projectID, "test-billing-account").Return(nil)

			// EnsureAPIsEnabled
			gc.EXPECT().EnableAPIs(projectID, mock.Anything).Return(nil)

			// EnsureArtifactRegistry
			gc.EXPECT().GetArtifactRegistry(projectID, "us-central1", "codesphere-registry").Return(nil, fmt.Errorf("not found"))
			gc.EXPECT().CreateArtifactRegistry(projectID, "us-central1", "codesphere-registry").Return(&artifactregistrypb.Repository{Name: "codesphere-registry"}, nil)

			// EnsureServiceAccounts
			gc.EXPECT().CreateServiceAccount(projectID, "cloud-controller", "cloud-controller").Return("cloud-controller@p.iam.gserviceaccount.com", false, nil)
			gc.EXPECT().CreateServiceAccount(projectID, "openfga-backup", "openfga-backup").Return("openfga-backup@"+projectID+".iam.gserviceaccount.com", true, nil)
			gc.EXPECT().CreateServiceAccount(projectID, "artifact-registry-writer", "artifact-registry-writer").Return("writer@p.iam.gserviceaccount.com", true, nil)
			gc.EXPECT().CreateServiceAccountKey(projectID, "writer@p.iam.gserviceaccount.com").Return("fake-key", nil)

			// EnsureIAMRoles
			gc.EXPECT().AssignIAMRole(projectID, "artifact-registry-writer", projectID, []string{"roles/artifactregistry.writer"}).Return(nil)
			gc.EXPECT().AssignIAMRole(projectID, "cloud-controller", projectID, []string{"roles/compute.admin"}).Return(nil)
			gc.EXPECT().AssignIAMRole(csEnv.DNSProjectID, "cloud-controller", projectID, []string{"roles/dns.admin"}).Return(nil)
			gc.EXPECT().AssignIAMRole(projectID, "openfga-backup", projectID, []string{"roles/storage.objectAdmin"}).Return(nil)

			// EnsureOpenfgaBackupBucket
			gc.EXPECT().EnsureStorageBucket(projectID, projectID+"-openfga-backup", "us-central1").Return(nil)
			gc.EXPECT().CreateHMACKey(projectID, "openfga-backup@"+projectID+".iam.gserviceaccount.com").Return("fake-access-id", "fake-secret", nil)

			// EnsureVPC
			gc.EXPECT().CreateVPC(projectID, "us-central1", projectID+"-vpc", projectID+"-us-central1-subnet", projectID+"-router", projectID+"-nat-gateway").Return(nil)

			// EnsureFirewallRules: the artifact registry keeps internet egress, so the airgapped
			// egress rules are removed instead of created.
			gc.EXPECT().CreateFirewallRule(projectID, mock.Anything).Return(nil).Times(5)
			gc.EXPECT().DeleteFirewallRule(projectID, "deny-external-egress").Return(nil)
			gc.EXPECT().DeleteFirewallRule(projectID, "allow-internal-egress").Return(nil)
			gc.EXPECT().DeleteFirewallRule(projectID, "allow-jumpbox-egress").Return(nil)

			// EnsureComputeInstances
			ipResp := makeRunningInstance("10.0.0.1", "1.2.3.4")
			mockGetInstanceNotFoundThenRunning(gc, projectID, "us-central1-a", ipResp, 8)
			fw.EXPECT().ReadFile(mock.Anything).Return([]byte("fake-key"), nil).Times(1)
			gc.EXPECT().CreateInstance(projectID, "us-central1-a", mock.Anything).Return(nil).Times(8)

			// EnsureGatewayIPAddresses
			gc.EXPECT().GetAddress(projectID, "us-central1", "gateway").Return(nil, fmt.Errorf("not found"))
			gc.EXPECT().CreateAddress(projectID, "us-central1", mock.MatchedBy(func(addr *computepb.Address) bool { return *addr.Name == "gateway" })).Return("1.1.1.1", nil)
			gc.EXPECT().GetAddress(projectID, "us-central1", "gateway").Return(nil, fmt.Errorf("not found"))
			gc.EXPECT().GetAddress(projectID, "us-central1", "public-gateway").Return(nil, fmt.Errorf("not found"))
			gc.EXPECT().CreateAddress(projectID, "us-central1", mock.MatchedBy(func(addr *computepb.Address) bool { return *addr.Name == "public-gateway" })).Return("2.2.2.2", nil)
			gc.EXPECT().GetAddress(projectID, "us-central1", "public-gateway").Return(&computepb.Address{Address: protoString("2.2.2.2")}, nil)
			gc.EXPECT().GetAddress(projectID, "us-central1", "ssh-proxy").Return(nil, fmt.Errorf("not found"))
			gc.EXPECT().CreateAddress(projectID, "us-central1", mock.MatchedBy(func(addr *computepb.Address) bool { return *addr.Name == "ssh-proxy" })).Return("3.3.3.3", nil)
			gc.EXPECT().GetAddress(projectID, "us-central1", "ssh-proxy").Return(&computepb.Address{Address: protoString("3.3.3.3")}, nil)

			// UpdateInstallConfig
			icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
			icg.EXPECT().WriteInstallConfig("fake-config-file", true).Return(nil)
			nodeClient.EXPECT().CopyFile(mock.Anything, "fake-config-file", "/etc/codesphere/config.yaml").Return(nil)
			nodeClient.EXPECT().CopyFile(mock.Anything, "fake-secret", "/etc/codesphere/secrets/prod.vault.yaml").Return(nil)
			icg.EXPECT().WriteVault("fake-secret", true).Return(nil)

			// Enable Root Login
			nodeClient.EXPECT().WaitReady(mock.Anything, mock.Anything).Return(nil).Return(nil)
			nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil)

			// EnsureAgeKey
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p /etc/codesphere/secrets; age-keygen -o /etc/codesphere/secrets/age_key.txt").Return(nil)
			nodeClient.EXPECT().HasFile(mock.MatchedBy(jumpboxMatcher), "/etc/codesphere/secrets/age_key.txt").Return(false)

			// EncryptVault
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(func(cmd string) bool {
				return strings.Contains(cmd, "sops --encrypt")
			})).Return(nil)
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "rm -f /etc/codesphere/secrets/prod.vault.yaml.bak").Return(nil)

			// EnsureDNSRecords
			gc.EXPECT().EnsureDNSManagedZone(csEnv.DNSProjectID, "test-zone", "example.com.", mock.Anything).Return(nil)
			gc.EXPECT().EnsureDNSRecordSets(csEnv.DNSProjectID, "test-zone", mock.MatchedBy(func(records []*dns.ResourceRecordSet) bool {
				return len(records) == 5
			})).Return(nil)

			err := bs.Bootstrap()
			Expect(err).NotTo(HaveOccurred())
			Expect(bs.Env).NotTo(BeNil())
			Expect(bs.Env.ProjectID).To(HavePrefix("test-project-"))

			// Verify nodes are properly set in the environment
			Expect(bs.Env.Jumpbox).NotTo(BeNil())
			Expect(bs.Env.PostgreSQLNode).NotTo(BeNil())
			primary := bs.Env.DataCenters[0]
			Expect(primary.CephNodes).To(HaveLen(3))
			Expect(primary.ControlPlaneNodes).To(HaveLen(3))

			// Verify mock returns expected values
			Expect(bs.Env.Jumpbox.GetName()).To(Equal("jumpbox"))
			Expect(bs.Env.Jumpbox.GetExternalIP()).To(Equal("1.2.3.4"))
			Expect(bs.Env.Jumpbox.GetInternalIP()).To(Equal("10.0.0.1"))

			Expect(bs.Env.PostgreSQLNode.GetName()).To(Equal("postgres"))
			Expect(bs.Env.PostgreSQLNode.GetExternalIP()).To(Equal("1.2.3.4"))
			Expect(bs.Env.PostgreSQLNode.GetInternalIP()).To(Equal("10.0.0.1"))

			for _, cephNode := range primary.CephNodes {
				Expect(cephNode.GetName()).To(MatchRegexp("ceph-\\d+"))
				Expect(cephNode.GetExternalIP()).To(Equal("1.2.3.4"))
				Expect(cephNode.GetInternalIP()).To(Equal("10.0.0.1"))
			}

			for _, cpNode := range primary.ControlPlaneNodes {
				Expect(cpNode.GetName()).To(MatchRegexp("k0s-\\d+"))
				Expect(cpNode.GetExternalIP()).To(Equal("1.2.3.4"))
				Expect(cpNode.GetInternalIP()).To(Equal("10.0.0.1"))
			}
		})
	})

	Describe("ValidateInput", func() {
		var artifacts []portal.Artifact

		Context("When GitHub team and org is set", func() {
			BeforeEach(func() {
				csEnv.GitHubTeamOrg = "codesphere-cloud"
				csEnv.GitHubTeamSlug = "dev"
			})
			Context("when GitHub PAT is set", func() {
				BeforeEach(func() {
					csEnv.GitHubPAT = "pat"
				})
				It("passes validation", func() {
					err := bs.ValidateInput()
					Expect(err).NotTo(HaveOccurred())
				})

				Context("when GitHub arguments are partially set", func() {
					BeforeEach(func() {
						csEnv.GitHubTeamOrg = ""
					})
					It("fails", func() {
						err := bs.ValidateInput()
						Expect(err).To(MatchError(MatchRegexp("GitHub team parameters are not fully specified")))
					})
				})
			})

			Context("when GitHub PAT is not set", func() {
				BeforeEach(func() {
					csEnv.GitHubPAT = ""
				})
				It("fails", func() {
					err := bs.ValidateInput()
					Expect(err).To(MatchError(MatchRegexp("GitHub PAT is required to extract public keys of GitHub team members")))
				})
			})
		})
		Context("When a cluster admin email is set", func() {
			BeforeEach(func() {
				csEnv.ClusterAdminEmail = "Admin@Codesphere.com"
				csEnv.WriteConfig = true
			})
			It("passes validation and normalizes the email", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
				Expect(bs.Env.ClusterAdminEmail).To(Equal("admin@codesphere.com"))
			})

			Context("when the email is invalid", func() {
				BeforeEach(func() {
					csEnv.ClusterAdminEmail = "not-an-email"
				})
				It("fails", func() {
					err := bs.ValidateInput()
					Expect(err).To(MatchError(MatchRegexp("invalid cluster admin email")))
				})
			})

			Context("when write-config is disabled", func() {
				BeforeEach(func() {
					csEnv.WriteConfig = false
				})
				It("fails", func() {
					err := bs.ValidateInput()
					Expect(err).To(MatchError(MatchRegexp("cluster admin email requires write-config")))
				})
			})
		})
		Context("When a version and hash are specified", func() {
			BeforeEach(func() {
				mockPortalClient = portal.NewMockPortal(GinkgoT())
				csEnv.InstallVersion = "v1.2.3"
				csEnv.InstallHash = "abc123"
				artifacts = []portal.Artifact{
					{Filename: "installer-lite.tar.gz"},
				}
			})
			JustBeforeEach(func() {
				mockPortalClient.EXPECT().GetBuild(portal.CodesphereProduct, (files.CodespherePackageConfig{Version: bs.Env.InstallVersion}).FormatVersionForPortal(), bs.Env.InstallHash).Return(portal.Build{
					Artifacts: artifacts,
					Hash:      csEnv.InstallHash,
					Version:   csEnv.InstallVersion,
				}, nil)
			})

			Context("when GHCR registry is used", func() {
				BeforeEach(func() {
					csEnv.RegistryType = gcp.RegistryTypeGitHub
					csEnv.GitHubPAT = "fake-pat"
					csEnv.RegistryUser = "fake-registry-user"
				})

				Context("when GitHub arguments are partially set", func() {
					BeforeEach(func() {
						csEnv.GitHubAppName = ""
					})
					It("fails", func() {
						err := bs.ValidateInput()
						Expect(err).To(MatchError(MatchRegexp("GitHub app credentials are not fully specified")))
					})
				})

				It("preserves the specified build hash", func() {
					err := bs.ValidateInput()
					Expect(err).NotTo(HaveOccurred())
					Expect(csEnv.InstallHash).To(Equal("abc123"))
				})

				Context("when package exists but does not have the lite package", func() {
					BeforeEach(func() {
						artifacts[0].Filename = "installer.tar.gz"
					})
					It("fails", func() {
						err := bs.ValidateInput()
						Expect(err).To(MatchError(MatchRegexp("artifact installer-lite\\.tar\\.gz")))
					})
				})
			})

			Context("when non-GHCR registry is used", func() {
				BeforeEach(func() {
					csEnv.RegistryType = gcp.RegistryTypeArtifactRegistry
				})

				Context("when build exists and has the lite package", func() {
					BeforeEach(func() {
						artifacts[0].Filename = "installer-lite.tar.gz"
					})
					It("succeeds", func() {
						err := bs.ValidateInput()
						Expect(err).NotTo(HaveOccurred())
					})
				})

				Context("when package exists but does not have the lite package", func() {
					BeforeEach(func() {
						artifacts[0].Filename = "installer.tar.gz"
					})
					It("fails", func() {
						err := bs.ValidateInput()
						Expect(err).To(MatchError(MatchRegexp("artifact installer-lite\\.tar\\.gz")))
					})
				})
			})
		})

		Context("When a local package is specified", func() {
			BeforeEach(func() {
				csEnv.InstallLocal = "fake-installer-lite.tar.gz"
			})

			Context("when a version is also specified", func() {
				BeforeEach(func() {
					csEnv.InstallVersion = "v1.2.3"
				})
				It("fails", func() {
					err := bs.ValidateInput()
					Expect(err).To(MatchError(MatchRegexp("cannot specify both install-local and install-version/install-hash")))
				})
			})
			Context("when a hash is also specified", func() {
				BeforeEach(func() {
					csEnv.InstallHash = "abc123"
				})
				It("fails", func() {
					err := bs.ValidateInput()
					Expect(err).To(MatchError(MatchRegexp("cannot specify both install-local and install-version/install-hash")))
				})
			})
			Context("when no version or hash is specified", func() {
				Context("when the local file does not exist", func() {
					BeforeEach(func() {
						fw.EXPECT().Exists(csEnv.InstallLocal).Return(false)
					})
					It("fails", func() {
						err := bs.ValidateInput()
						Expect(err).To(MatchError(MatchRegexp("local installer package not found at path: " + csEnv.InstallLocal)))
					})
				})
				Context("when the local file exists", func() {
					BeforeEach(func() {
						fw.EXPECT().Exists(csEnv.InstallLocal).Return(true)
						// Installing into the local container registry mirrors the images from ghcr.io.
						csEnv.GitHubPAT = "fake-pat"
						csEnv.RegistryUser = "fake-registry-user"
					})
					It("succeeds", func() {
						err := bs.ValidateInput()
						Expect(err).NotTo(HaveOccurred())
					})
				})
			})
		})
	})

	Describe("ValidateGitProviderParams", func() {
		Context("When GitLab client ID is set but secret is missing", func() {
			BeforeEach(func() {
				csEnv.GitLabAppClientID = "some-id"
				csEnv.GitLabAppClientSecret = ""
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("GitLab client ID is set but client secret is missing")))
			})
		})
		Context("When GitLab client secret is set but ID is missing", func() {
			BeforeEach(func() {
				csEnv.GitLabAppClientID = ""
				csEnv.GitLabAppClientSecret = "some-secret"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("GitLab client secret is set but client ID is missing")))
			})
		})
		Context("When Bitbucket client ID is set but secret is missing", func() {
			BeforeEach(func() {
				csEnv.BitbucketAppClientID = "some-id"
				csEnv.BitbucketAppClientSecret = ""
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("Bitbucket client ID is set but client secret is missing")))
			})
		})
		Context("When Bitbucket client secret is set but ID is missing", func() {
			BeforeEach(func() {
				csEnv.BitbucketAppClientID = ""
				csEnv.BitbucketAppClientSecret = "some-secret"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("Bitbucket client secret is set but client ID is missing")))
			})
		})
		Context("When Azure DevOps client ID is set but secret is missing", func() {
			BeforeEach(func() {
				csEnv.AzureDevOpsAppClientID = "some-id"
				csEnv.AzureDevOpsAppClientSecret = ""
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("Azure DevOps client ID is set but client secret is missing")))
			})
		})
		Context("When Azure DevOps client secret is set but ID is missing", func() {
			BeforeEach(func() {
				csEnv.AzureDevOpsAppClientID = ""
				csEnv.AzureDevOpsAppClientSecret = "some-secret"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("Azure DevOps client secret is set but client ID is missing")))
			})
		})
		Context("When all providers have both ID and secret set", func() {
			BeforeEach(func() {
				csEnv.GitLabAppClientID = "gl-id"
				csEnv.GitLabAppClientSecret = "gl-secret"
				csEnv.BitbucketAppClientID = "bb-id"
				csEnv.BitbucketAppClientSecret = "bb-secret"
				csEnv.AzureDevOpsAppClientID = "az-id"
				csEnv.AzureDevOpsAppClientSecret = "az-secret"
			})
			It("succeeds", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("When no provider credentials are set", func() {
			It("succeeds", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("When OIDC issuer URL is set but client ID and secret are missing", func() {
			BeforeEach(func() {
				csEnv.OidcIssuerURL = "https://idp.example.com"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("OIDC OAuth provider credentials are not fully specified")))
			})
		})
		Context("When OIDC client ID and secret are set but issuer URL is missing", func() {
			BeforeEach(func() {
				csEnv.OidcClientID = "oidc-id"
				csEnv.OidcClientSecret = "oidc-secret"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("OIDC OAuth provider credentials are not fully specified")))
			})
		})
		Context("When only OIDC client ID is set", func() {
			BeforeEach(func() {
				csEnv.OidcClientID = "oidc-id"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("OIDC OAuth provider credentials are not fully specified")))
			})
		})
		Context("When all OIDC params are set", func() {
			BeforeEach(func() {
				csEnv.OidcIssuerURL = "https://idp.example.com"
				csEnv.OidcClientID = "oidc-id"
				csEnv.OidcClientSecret = "oidc-secret"
			})
			It("succeeds", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("When external Loki endpoint is set", func() {
			BeforeEach(func() {
				csEnv.ExternalLokiEndpoint = "https://loki.example.com/loki/api/v1/push"
				csEnv.ExternalLokiSecret = "loki-password"
				csEnv.ExternalLokiUser = "loki-user"
			})
			It("succeeds", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("When external Loki secret is set without endpoint", func() {
			BeforeEach(func() {
				csEnv.ExternalLokiSecret = "loki-password"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("external Loki endpoint is required")))
			})
		})
		Context("When external Loki user is set without endpoint", func() {
			BeforeEach(func() {
				csEnv.ExternalLokiUser = "loki-user"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("external Loki endpoint is required")))
			})
		})

		Context("When Prometheus remote write is fully configured", func() {
			BeforeEach(func() {
				csEnv.PrometheusRemoteWriteURL = "https://prometheus.example.com/api/v1/write"
				csEnv.PrometheusRemoteWriteUser = "prom-user"
				csEnv.PrometheusRemoteWritePassword = "prom-password"
			})
			It("succeeds", func() {
				err := bs.ValidateInput()
				Expect(err).NotTo(HaveOccurred())
			})
		})
		Context("When Prometheus remote write URL is set but credentials are missing", func() {
			BeforeEach(func() {
				csEnv.PrometheusRemoteWriteURL = "https://prometheus.example.com/api/v1/write"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("prometheus remote write username and password must both be set when remote write URL is specified")))
			})
		})
		Context("When Prometheus remote write URL is set but only username is missing", func() {
			BeforeEach(func() {
				csEnv.PrometheusRemoteWriteURL = "https://prometheus.example.com/api/v1/write"
				csEnv.PrometheusRemoteWritePassword = "prom-password"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("prometheus remote write username and password must both be set when remote write URL is specified")))
			})
		})
		Context("When Prometheus remote write URL is set but only password is missing", func() {
			BeforeEach(func() {
				csEnv.PrometheusRemoteWriteURL = "https://prometheus.example.com/api/v1/write"
				csEnv.PrometheusRemoteWriteUser = "prom-user"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("prometheus remote write username and password must both be set when remote write URL is specified")))
			})
		})
		Context("When Prometheus remote write credentials are set but URL is missing", func() {
			BeforeEach(func() {
				csEnv.PrometheusRemoteWriteUser = "prom-user"
				csEnv.PrometheusRemoteWritePassword = "prom-password"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("prometheus remote write URL is required when remote write username or password is set")))
			})
		})

		Context("When central OTel endpoint is set but password is missing", func() {
			BeforeEach(func() {
				csEnv.CentralOtelEndpoint = "https://otel.example.com"
				csEnv.CentralOtelUsername = "otel-user"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("central OTel password is required when central OTel endpoint is set")))
			})
		})

		Context("When central OTel username is set but password is missing", func() {
			BeforeEach(func() {
				csEnv.CentralOtelUsername = "otel-user"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("central OTel username is set but password is missing")))
			})
		})

		Context("When central OTel password is set but username is missing", func() {
			BeforeEach(func() {
				csEnv.CentralOtelPassword = "otel-secret"
				csEnv.CentralOtelEndpoint = "https://otel.example.com"
			})
			It("returns an error", func() {
				err := bs.ValidateInput()
				Expect(err).To(MatchError(ContainSubstring("central OTel password is set but username is missing")))
			})
		})
	})

	Describe("EnsureInstallConfig", func() {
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

		Describe("with multiple data centers", func() {
			BeforeEach(func() {
				csEnv.MultiDC = true
				// Keep the developer's own age keys out of the lookup.
				GinkgoT().Setenv("XDG_CONFIG_HOME", GinkgoT().TempDir())
				GinkgoT().Setenv("SOPS_AGE_KEY", "")
				GinkgoT().Setenv("SOPS_AGE_KEY_FILE", "")
			})

			It("resolves the age key of an encrypted secondary vault on its own", func() {
				localVaults["fake-secret-dc2"] = encryptedLocalVault

				err := bs.EnsureSecrets()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to resolve age key for data center 2"))
			})

			It("does not inspect the secondary vault when recovering it from the jumpbox", func() {
				csEnv.RecoverConfig = true
				localVaults["fake-secret-dc2"] = encryptedLocalVault

				icg.EXPECT().LoadVaultFromFileOrCreate(csEnv.SecretsFilePath).Return(nil)
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				Expect(bs.EnsureSecrets()).To(Succeed())
				Expect(fw.Calls).NotTo(ContainElement(HaveField("Arguments", ContainElement("fake-secret-dc2"))))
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

	Describe("EnsureArtifactRegistry", func() {
		Describe("Valid EnsureArtifactRegistry", func() {
			It("uses existing registry if present", func() {
				repo := &artifactregistrypb.Repository{Name: "projects/" + csEnv.ProjectID + "/locations/" + csEnv.Region + "/repositories/codesphere-registry"}
				gc.EXPECT().GetArtifactRegistry(csEnv.ProjectID, csEnv.Region, "codesphere-registry").Return(repo, nil)

				err := bs.EnsureArtifactRegistry()
				Expect(err).NotTo(HaveOccurred())
			})

			It("creates registry if missing", func() {
				gc.EXPECT().GetArtifactRegistry(csEnv.ProjectID, csEnv.Region, "codesphere-registry").Return(nil, fmt.Errorf("not found"))

				createdRepo := &artifactregistrypb.Repository{Name: "projects/" + csEnv.ProjectID + "/locations/" + csEnv.Region + "/repositories/codesphere-registry"}
				gc.EXPECT().CreateArtifactRegistry(csEnv.ProjectID, csEnv.Region, "codesphere-registry").Return(createdRepo, nil)

				err := bs.EnsureArtifactRegistry()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Describe("Invalid cases", func() {
			It("fails when CreateArtifactRegistry fails", func() {
				gc.EXPECT().GetArtifactRegistry(csEnv.ProjectID, csEnv.Region, "codesphere-registry").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateArtifactRegistry(csEnv.ProjectID, csEnv.Region, "codesphere-registry").Return(nil, fmt.Errorf("create error"))

				err := bs.EnsureArtifactRegistry()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to create artifact registry"))
				Expect(err.Error()).To(ContainSubstring("create error"))
			})
		})
	})

	Describe("EnsureLocalContainerRegistry", func() {
		Describe("Missing jumpbox", func() {
			It("fails when the jumpbox is not set", func() {
				csEnv.Jumpbox = nil

				Expect(bs.EnsureLocalContainerRegistry()).To(MatchError(ContainSubstring("jumpbox not found")))
			})

			It("fails when the jumpbox has no internal IP", func() {
				csEnv.Jumpbox = &node.Node{Name: "jumpbox", NodeClient: nodeClient}

				Expect(bs.EnsureLocalContainerRegistry()).To(MatchError(ContainSubstring("jumpbox has no internal IP")))
			})
		})

		Describe("Valid EnsureLocalContainerRegistry", func() {
			It("installs local registry", func() {
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				// Setup mocked node
				// Check if running - return error to simulate not running
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				// Install commands (8) + jumpbox registry access (6)
				// + scp/update-ca/docker restart (3) for 4 cluster nodes and Postgres.
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil).Times(8 + 6 + 3*5)

				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient), fakeNode("k0s-2", nodeClient)}
				bs.Env.CephNodes = []*node.Node{fakeNode("ceph-1", nodeClient), fakeNode("ceph-2", nodeClient)}

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).NotTo(HaveOccurred())
				Expect(bs.Env.RegistryUsername).To(Equal("custom-registry"))
				Expect(bs.Env.RegistryPassword).NotTo(BeEmpty())
				Expect(bs.Env.ContainerRegistryURL).To(Equal(bs.Env.Jumpbox.GetInternalIP()))
			})

			// A re-run that adds a data center finds the registry already up. Its nodes still
			// need the registry's self-signed certificate, or every image pull fails.
			It("distributes the registry certificate to nodes that lack it when the registry is already running", func() {
				vault := &files.InstallVault{}
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "custom-registry"}})
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "existing-password"}})
				icg.EXPECT().GetVault().Return(vault)

				bs.Env.MultiDC = true
				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{fakeNode("ceph-1", nodeClient)}
				secondary := &datacenter.DataCenter{ID: 2, Suffix: "-dc2"}
				secondary.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1-dc2", nodeClient)}
				secondary.CephNodes = []*node.Node{fakeNode("ceph-1-dc2", nodeClient)}

				// Registry is already running with credentials in the vault.
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(nil)
				// Jumpbox registry access is ensured on every run (6 commands).
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return !strings.HasPrefix(cmd, "scp ") && !strings.Contains(cmd, "podman ps")
				})).Return(nil).Times(6)

				scpTargets := []string{}

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasPrefix(cmd, "scp ")
				})).RunAndReturn(func(_ *node.Node, _ string, cmd string) error {
					scpTargets = append(scpTargets, cmd)
					return nil
				}).Times(5)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "update-ca-certificates").Return(nil).Times(5)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "systemctl restart docker.service || true").Return(nil).Times(5)
				nodeClient.EXPECT().HasFile(mock.Anything, "/usr/local/share/ca-certificates/registry.crt").Return(false)

				// Register the second data center only after ensureDataCenters would have run,
				// mirroring what EnsureComputeInstances produces for a --multi-dc bootstrap.
				bs.Env.DataCenters = []*datacenter.DataCenter{
					{
						ID:                1,
						ControlPlaneNodes: bs.Env.ControlPlaneNodes,
						CephNodes:         bs.Env.CephNodes,
						InstallConfig: &files.RootConfig{
							Registry: &files.RegistryConfig{Server: bs.Env.Jumpbox.GetInternalIP()},
						},
					},
					secondary,
				}
				bs.Env.DataCenters[0].ConfigManager = icg

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				// Both data centers' cluster nodes and the shared Postgres node.
				Expect(scpTargets).To(HaveLen(5))
				Expect(scpTargets).To(ContainElement(ContainSubstring("root@" + bs.Env.PostgreSQLNode.GetInternalIP() + ":")))
				Expect(bs.Env.RegistryPassword).To(Equal("existing-password"))
			})

			// Distributing restarts Docker on the node, which would bounce Postgres and the Ceph
			// daemons on every bootstrap re-run.
			It("leaves nodes that already trust a running registry alone", func() {
				vault := &files.InstallVault{}
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "custom-registry"}})
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "existing-password"}})
				icg.EXPECT().GetVault().Return(vault)

				trusted := fakeNode("k0s-1", nodeClient)
				added := fakeNode("k0s-1-dc2", nodeClient)
				bs.Env.DataCenters = []*datacenter.DataCenter{
					{
						ID:                1,
						ControlPlaneNodes: []*node.Node{trusted},
						CephNodes:         []*node.Node{},
						InstallConfig: &files.RootConfig{
							Registry: &files.RegistryConfig{Server: bs.Env.Jumpbox.GetInternalIP()},
						},
					},
					{ID: 2, Suffix: "-dc2", ControlPlaneNodes: []*node.Node{added}, CephNodes: []*node.Node{}},
				}
				bs.Env.DataCenters[0].ConfigManager = icg

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(nil)
				// Jumpbox registry access is ensured on every run (6 commands).
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return !strings.HasPrefix(cmd, "scp ") && !strings.Contains(cmd, "podman ps")
				})).Return(nil).Times(6)
				nodeClient.EXPECT().HasFile(trusted, "/usr/local/share/ca-certificates/registry.crt").Return(true)
				nodeClient.EXPECT().HasFile(bs.Env.PostgreSQLNode, "/usr/local/share/ca-certificates/registry.crt").Return(true)
				nodeClient.EXPECT().HasFile(added, "/usr/local/share/ca-certificates/registry.crt").Return(false)

				// Only the added data center's node gets the certificate and a Docker restart.
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasPrefix(cmd, "scp ") && strings.Contains(cmd, "root@"+added.GetInternalIP()+":")
				})).Return(nil).Once()
				nodeClient.EXPECT().RunCommand(added, "root", "update-ca-certificates").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(added, "root", "systemctl restart docker.service || true").Return(nil).Once()

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
			})

			// The vault then holds the previous registry's credentials, which the running local
			// registry would reject.
			It("generates new credentials when the config points at another registry", func() {
				vault := &files.InstallVault{}
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "github-user"}})
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "github-pat"}})
				icg.EXPECT().GetVault().Return(vault)

				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{}
				bs.Env.DataCenters = []*datacenter.DataCenter{{
					ID:                1,
					ControlPlaneNodes: bs.Env.ControlPlaneNodes,
					CephNodes:         bs.Env.CephNodes,
					InstallConfig:     &files.RootConfig{Registry: &files.RegistryConfig{Server: "ghcr.io"}},
				}}
				bs.Env.DataCenters[0].ConfigManager = icg

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(nil)
				// Install commands (8) + jumpbox registry access (6, including the Codesphere registry
				// login) + scp/update-ca/docker restart (3) for the node and Postgres.
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil).Times(8 + 6 + 3*2)

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				Expect(bs.Env.RegistryUsername).To(Equal("custom-registry"))
				Expect(bs.Env.RegistryPassword).NotTo(Equal("github-pat"))
				Expect(bs.Env.RegistryPassword).NotTo(BeEmpty())
			})

			// The login commands carry the registry passwords, so a failure is reported by what
			// failed rather than by the command.
			It("names the failed jumpbox step without exposing the credentials", func() {
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				bs.Env.RegistryUser = "codesphere"
				bs.Env.GitHubPAT = "secret-pat"
				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{}

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasSuffix(cmd, "ghcr.io")
				})).Return(fmt.Errorf("unauthorized")).Once()
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.Anything).Return(nil)

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).To(MatchError(ContainSubstring("while logging in to ghcr.io as codesphere: unauthorized")))
				Expect(err.Error()).NotTo(ContainSubstring("secret-pat"))
			})

			It("trusts the registry CA and logs in to all registries on the jumpbox", func() {
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				bs.Env.RegistryUser = "codesphere"
				bs.Env.GitHubPAT = "fake-pat"
				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{}

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", "update-ca-certificates").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman login --authfile /root/.docker/config.json") &&
						strings.HasSuffix(cmd, bs.Env.Jumpbox.GetInternalIP())
				})).Return(nil).Once()
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman login --authfile /root/.docker/config.json") &&
						strings.HasSuffix(cmd, "ghcr.io")
				})).Return(nil).Once()
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman login --authfile /root/.docker/config.json") &&
						strings.Contains(cmd, "--username 'oms-gcp-bootstrap@codesphere.com'") &&
						strings.HasSuffix(cmd, "registry.codesphere.com")
				})).Return(nil).Once()

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
			})

			It("installs the registry with apt-get and trusts its certificate the Ubuntu way", func() {
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				commands := []string{}

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.Anything).RunAndReturn(func(_ *node.Node, _ string, cmd string) error {
					commands = append(commands, cmd)
					return nil
				})
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				Expect(commands).To(ContainElements("apt-get update", "apt-get install -y podman apache2-utils"))
				Expect(commands).To(ContainElement("cp /root/registry.crt /usr/local/share/ca-certificates/registry.crt"))
				Expect(commands).To(ContainElement("update-ca-certificates"))
			})

			It("runs the registry with SELinux relabeled mounts and a fully qualified image", func() {
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				commands := []string{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).RunAndReturn(func(_ *node.Node, _ string, cmd string) error {
					commands = append(commands, cmd)
					return nil
				})

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				Expect(commands).To(ContainElement(SatisfyAll(
					ContainSubstring("-v /root/registry.password:/auth/registry.password:Z"),
					ContainSubstring("-v /root/registry.crt:/certs/registry.crt:Z"),
					ContainSubstring("-v /root/registry.key:/certs/registry.key:Z"),
					HaveSuffix("docker.io/library/registry:3"),
				)))
			})

			It("installs the registry and trusts its certificate the RHEL way on RHEL hosts", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				jumpboxCommands := []string{}
				nodeCommands := map[string][]string{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).RunAndReturn(func(n *node.Node, _ string, cmd string) error {
					if n == bs.Env.Jumpbox {
						jumpboxCommands = append(jumpboxCommands, cmd)
					} else {
						nodeCommands[n.GetName()] = append(nodeCommands[n.GetName()], cmd)
					}

					return nil
				})

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				Expect(jumpboxCommands).To(ContainElement("dnf install -y podman httpd-tools"))
				Expect(jumpboxCommands).NotTo(ContainElement(ContainSubstring("apt-get")))
				Expect(jumpboxCommands).To(ContainElement("cp /root/registry.crt /etc/pki/ca-trust/source/anchors/registry.crt"))
				Expect(jumpboxCommands).To(ContainElement("update-ca-trust"))
				Expect(jumpboxCommands).To(ContainElement(HaveSuffix(":/etc/pki/ca-trust/source/anchors/registry.crt")))
				Expect(jumpboxCommands).NotTo(ContainElement(ContainSubstring("/usr/local/share/ca-certificates")))
				Expect(nodeCommands).NotTo(BeEmpty())
				Expect(nodeCommands).To(HaveEach(ContainElement("update-ca-trust")))
			})

			It("trusts the certificate in the trust store of each node's host OS", func() {
				bs.Env.CephHostOS = gcp.HostOSRHEL9

				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				jumpboxCommands := []string{}
				nodeCommands := map[string][]string{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).RunAndReturn(func(n *node.Node, _ string, cmd string) error {
					if n == bs.Env.Jumpbox {
						jumpboxCommands = append(jumpboxCommands, cmd)
					} else {
						nodeCommands[n.GetName()] = append(nodeCommands[n.GetName()], cmd)
					}

					return nil
				})

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
				Expect(jumpboxCommands).To(ContainElement("apt-get install -y podman apache2-utils"))
				Expect(jumpboxCommands).To(ContainElement(MatchRegexp(`^scp .* root@[0-9.]+:/etc/pki/ca-trust/source/anchors/registry\.crt$`)))
				Expect(jumpboxCommands).To(ContainElement(MatchRegexp(`^scp .* root@[0-9.]+:/usr/local/share/ca-certificates/registry\.crt$`)))
				Expect(nodeCommands).To(HaveKeyWithValue("ceph-1", ContainElement("update-ca-trust")))
				Expect(nodeCommands).To(HaveKeyWithValue("k0s-1", ContainElement("update-ca-certificates")))
				Expect(nodeCommands).To(HaveKeyWithValue("postgres", ContainElement("update-ca-certificates")))
			})

			It("only distributes the certificate to RHEL nodes that lack it in the RHEL trust store", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				vault := &files.InstallVault{}
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "custom-registry"}})
				vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "existing-password"}})
				icg.EXPECT().GetVault().Return(vault)

				bs.Env.DataCenters = []*datacenter.DataCenter{{
					ID:                1,
					ControlPlaneNodes: []*node.Node{fakeNode("k0s-1", nodeClient)},
					CephNodes:         []*node.Node{},
					InstallConfig:     &files.RootConfig{Registry: &files.RegistryConfig{Server: bs.Env.Jumpbox.GetInternalIP()}},
				}}
				bs.Env.DataCenters[0].ConfigManager = icg

				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.Anything).Return(nil).Times(6)
				nodeClient.EXPECT().HasFile(mock.Anything, "/etc/pki/ca-trust/source/anchors/registry.crt").Return(true)

				Expect(bs.EnsureLocalContainerRegistry()).To(Succeed())
			})
		})

		Describe("Invalid cases", func() {
			BeforeEach(func() {
				ctx = context.Background()
				csEnv = &gcp.CodesphereEnvironment{
					ProjectID: "pid",
					InstallConfig: &files.RootConfig{
						Registry: &files.RegistryConfig{},
					},
					Jumpbox:           fakeNode("jumpbox", nodeClient),
					PostgreSQLNode:    fakeNode("postgres", nodeClient),
					ControlPlaneNodes: []*node.Node{fakeNode("k0s-1", nodeClient), fakeNode("k0s-2", nodeClient)},
					CephNodes:         []*node.Node{fakeNode("ceph-1", nodeClient), fakeNode("ceph-2", nodeClient)},
				}

				icg = installer.NewMockInstallConfigManager(GinkgoT())
				icg.EXPECT().GetVault().Return(&files.InstallVault{})

				gc = gcp.NewMockClientManager(GinkgoT())
				fw = util.NewMockFileIO(GinkgoT())
			})

			It("fails when the 8th install command fails", func() {
				// First check - registry not running
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				// First 7 install commands succeed
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.Anything).Return(nil).Times(7)

				// 8th install command fails
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.Anything).Return(fmt.Errorf("ssh error")).Once()

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("ssh error"))
			})

			It("fails when the first scp command fails", func() {
				// First check - registry not running
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				// All 8 install commands and the 5 jumpbox registry access commands succeed; this
				// environment sets no Codesphere registry password, so that login is skipped.
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.Anything).Return(nil).Times(8 + 5)

				// First scp command fails
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasPrefix(cmd, "scp ")
				})).Return(fmt.Errorf("scp error")).Once()

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy registry certificate"))
			})

			It("fails when update-ca-certificates fails", func() {
				// Override node setup for this test
				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{}

				// First check - registry not running
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				// All 8 install commands and the 5 jumpbox registry access commands succeed; this
				// environment sets no Codesphere registry password, so that login is skipped.
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.Anything).Return(nil).Times(8 + 5)
				// scp succeeds
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasPrefix(cmd, "scp ")
				})).Return(nil).Once()

				// update-ca-certificates fails
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "update-ca-certificates").Return(fmt.Errorf("ca update error")).Once()

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to update CA certificates"))
			})

			It("fails when docker restart fails", func() {
				// Override node setup for this test
				bs.Env.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1", nodeClient)}
				bs.Env.CephNodes = []*node.Node{}

				// First check - registry not running
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "podman ps")
				})).Return(fmt.Errorf("not running"))

				// All 8 install commands and the 5 jumpbox registry access commands succeed; this
				// environment sets no Codesphere registry password, so that login is skipped.
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.Anything).Return(nil).Times(8 + 5)

				// scp succeeds
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(cmd string) bool {
					return strings.HasPrefix(cmd, "scp ")
				})).Return(nil).Once()

				// update-ca-certificates succeeds
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "update-ca-certificates").Return(nil).Once()

				// docker restart fails
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "systemctl restart docker.service || true").Return(fmt.Errorf("docker restart error")).Once()

				err := bs.EnsureLocalContainerRegistry()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to restart docker service"))
			})
		})
	})

	Describe("EnsureGitHubAccessConfigured", func() {
		BeforeEach(func() {
			csEnv.GitHubPAT = "fake-pat"
			csEnv.RegistryUser = "custom-registry"
		})
		// The resolved registry and its credentials live on the environment; every data center's
		// config picks them up in updateInstallConfig.
		It("resolves ghcr.io as the registry for all data centers", func() {
			err := bs.EnsureGitHubAccessConfigured()
			Expect(err).NotTo(HaveOccurred())
			Expect(bs.Env.ContainerRegistryURL).To(Equal("ghcr.io"))
			Expect(bs.Env.RegistryUsername).To(Equal(csEnv.RegistryUser))
			Expect(bs.Env.RegistryPassword).To(Equal(csEnv.GitHubPAT))
		})

		Context("When GitHub PAT is missing", func() {
			BeforeEach(func() {
				csEnv.GitHubPAT = ""
			})
			It("returns an error", func() {
				err := bs.EnsureGitHubAccessConfigured()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("GitHub PAT is not set"))
			})
		})
	})

	Describe("EnsureVPC", func() {
		Describe("Valid EnsureVPC", func() {
			It("creates VPC, subnet, router, and nat", func() {
				gc.EXPECT().CreateVPC(csEnv.ProjectID, csEnv.Region, "pid-vpc", "pid-us-central1-subnet", "pid-router", "pid-nat-gateway").Return(nil)

				err := bs.EnsureVPC()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Describe("Invalid cases", func() {
			It("fails when CreateVPC fails", func() {
				gc.EXPECT().CreateVPC(csEnv.ProjectID, csEnv.Region, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(fmt.Errorf("vpc error"))

				err := bs.EnsureVPC()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to ensure VPC"))
				Expect(err.Error()).To(ContainSubstring("vpc error"))
			})
		})
	})

	Describe("EnsureFirewallRules", func() {
		expectRules := func(names ...string) {
			network := fmt.Sprintf("projects/%s/global/networks/%s-vpc", csEnv.ProjectID, csEnv.ProjectID)
			for _, name := range names {
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == name && r.GetNetwork() == network
				})).Return(nil).Once()
			}
		}
		expectBaseRules := func() {
			expectRules("allow-ssh-ext", "allow-internal", "allow-all-egress", "allow-ingress-web", "allow-ingress-postgres")
		}

		Describe("Valid EnsureFirewallRules", func() {
			It("creates the base rules and blocks internet egress of all VMs but the jumpbox when airgapped", func() {
				csEnv.Airgapped = true
				gc.EXPECT().EnsurePrivateGoogleAccess(csEnv.ProjectID, csEnv.Region, csEnv.ProjectID+"-vpc", csEnv.ProjectID+"-"+csEnv.Region+"-subnet").Return(nil)
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "allow-google-apis-egress" && r.GetPriority() == 800 && slices.Equal(r.GetTargetTags(), []string{"k0s"}) && slices.Equal(r.GetDestinationRanges(), []string{"199.36.153.8/30"}) && slices.Equal(r.GetAllowed()[0].Ports, []string{"443"})
				})).Return(nil)
				expectBaseRules()
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "allow-jumpbox-egress" &&
						r.GetDirection() == "EGRESS" &&
						r.GetPriority() == 800 &&
						len(r.GetAllowed()) == 1 && r.GetAllowed()[0].GetIPProtocol() == "all" &&
						slices.Equal(r.GetDestinationRanges(), []string{"0.0.0.0/0"}) &&
						slices.Equal(r.GetTargetTags(), []string{"jumpbox"})
				})).Return(nil).Once()
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "allow-internal-egress" &&
						r.GetDirection() == "EGRESS" &&
						r.GetPriority() == 800 &&
						len(r.GetAllowed()) == 1 && r.GetAllowed()[0].GetIPProtocol() == "all" &&
						slices.Equal(r.GetDestinationRanges(), []string{"10.10.0.0/20"}) &&
						len(r.GetTargetTags()) == 0
				})).Return(nil).Once()
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "deny-external-egress" &&
						r.GetDirection() == "EGRESS" &&
						r.GetPriority() == 900 &&
						len(r.GetDenied()) == 1 && r.GetDenied()[0].GetIPProtocol() == "all" &&
						len(r.GetAllowed()) == 0 &&
						slices.Equal(r.GetDestinationRanges(), []string{"0.0.0.0/0"}) &&
						len(r.GetTargetTags()) == 0
				})).Return(nil).Once()

				err := bs.EnsureFirewallRules()
				Expect(err).NotTo(HaveOccurred())
			})

			DescribeTable("removes the airgapped egress rules when not airgapped",
				func(registryType gcp.RegistryType) {
					csEnv.RegistryType = registryType

					expectBaseRules()

					deny := gc.EXPECT().DeleteFirewallRule(csEnv.ProjectID, "deny-external-egress").Return(nil).Once()
					gc.EXPECT().DeleteFirewallRule(csEnv.ProjectID, "allow-internal-egress").Return(nil).Once().NotBefore(deny)
					gc.EXPECT().DeleteFirewallRule(csEnv.ProjectID, "allow-jumpbox-egress").Return(nil).Once().NotBefore(deny)

					err := bs.EnsureFirewallRules()
					Expect(err).NotTo(HaveOccurred())
				},
				Entry("GitHub", gcp.RegistryTypeGitHub),
				Entry("artifact registry", gcp.RegistryTypeArtifactRegistry),
				// Only airgapped installations stage the k0s airgap bundle, so a local container
				// registry alone must keep internet egress.
				Entry("local container registry", gcp.RegistryTypeLocalContainer),
			)
		})

		Describe("Invalid cases", func() {
			It("fails when first firewall rule creation fails", func() {
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.Anything).Return(fmt.Errorf("firewall error")).Once()

				err := bs.EnsureFirewallRules()
				Expect(err).To(MatchError(And(
					ContainSubstring("failed to create allow-ssh-ext firewall rule"),
					ContainSubstring("firewall error"),
				)))
			})

			It("fails when the egress deny rule creation fails", func() {
				csEnv.Airgapped = true
				gc.EXPECT().EnsurePrivateGoogleAccess(csEnv.ProjectID, csEnv.Region, csEnv.ProjectID+"-vpc", csEnv.ProjectID+"-"+csEnv.Region+"-subnet").Return(nil)
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "allow-google-apis-egress" && r.GetPriority() == 800 && slices.Equal(r.GetTargetTags(), []string{"k0s"}) && slices.Equal(r.GetDestinationRanges(), []string{"199.36.153.8/30"}) && slices.Equal(r.GetAllowed()[0].Ports, []string{"443"})
				})).Return(nil)
				expectBaseRules()
				expectRules("allow-jumpbox-egress", "allow-internal-egress")
				gc.EXPECT().CreateFirewallRule(csEnv.ProjectID, mock.MatchedBy(func(r *computepb.Firewall) bool {
					return r.GetName() == "deny-external-egress"
				})).Return(fmt.Errorf("firewall error")).Once()

				err := bs.EnsureFirewallRules()
				Expect(err).To(MatchError(And(
					ContainSubstring("failed to create deny-external-egress firewall rule"),
					ContainSubstring("firewall error"),
				)))
			})

			It("fails when removing the egress deny rule fails", func() {
				expectBaseRules()
				gc.EXPECT().DeleteFirewallRule(csEnv.ProjectID, "deny-external-egress").Return(fmt.Errorf("delete error")).Once()

				err := bs.EnsureFirewallRules()
				Expect(err).To(MatchError(And(
					ContainSubstring("failed to delete deny-external-egress firewall rule"),
					ContainSubstring("delete error"),
				)))
			})
		})
	})

	Describe("EnsureGatewayIPAddresses", func() {
		Describe("Valid EnsureGatewayIPAddresses", func() {
			It("creates three addresses", func() {
				// Gateway
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "gateway").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.MatchedBy(func(a *computepb.Address) bool {
					return *a.Name == "gateway"
				})).Return("1.1.1.1", nil)

				// Public Gateway
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "public-gateway").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.MatchedBy(func(a *computepb.Address) bool {
					return *a.Name == "public-gateway"
				})).Return("2.2.2.2", nil)

				// SSH workspace proxy
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "ssh-proxy").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.MatchedBy(func(a *computepb.Address) bool {
					return *a.Name == "ssh-proxy"
				})).Return("3.3.3.3", nil)

				err := bs.EnsureGatewayIPAddresses()
				Expect(err).NotTo(HaveOccurred())

				primary := bs.Env.DataCenters[0]
				Expect(primary.GatewayIP).To(Equal("1.1.1.1"))
				Expect(primary.PublicGatewayIP).To(Equal("2.2.2.2"))
				Expect(primary.SSHProxyIP).To(Equal("3.3.3.3"))
			})
		})

		Describe("Invalid cases", func() {
			It("fails when gateway IP creation fails", func() {
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "gateway").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.Anything).Return("", fmt.Errorf("create error"))

				err := bs.EnsureGatewayIPAddresses()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to ensure gateway IP"))
			})

			It("fails when public gateway IP creation fails", func() {
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "gateway").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.MatchedBy(func(a *computepb.Address) bool {
					return *a.Name == "gateway"
				})).Return("1.1.1.1", nil)
				gc.EXPECT().GetAddress(csEnv.ProjectID, csEnv.Region, "public-gateway").Return(nil, fmt.Errorf("not found"))
				gc.EXPECT().CreateAddress(csEnv.ProjectID, csEnv.Region, mock.MatchedBy(func(a *computepb.Address) bool {
					return *a.Name == "public-gateway"
				})).Return("", fmt.Errorf("create error"))

				err := bs.EnsureGatewayIPAddresses()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to ensure public gateway IP"))
			})
		})
	})

	Describe("EnsureRootLoginEnabled", func() {
		Context("When WaitReady times out", func() {
			It("fails", func() {
				nodeClient.EXPECT().WaitReady(mock.Anything, mock.Anything).Return(fmt.Errorf("timeout"))

				err := bs.EnsureRootLoginEnabled()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("timed out waiting for SSH service"))
			})
		})
		Context("When WaitReady succeeds", func() {
			BeforeEach(func() {
				nodeClient.EXPECT().WaitReady(mock.Anything, mock.Anything).Return(nil)
			})
			Describe("Valid EnsureRootLoginEnabled", func() {
				It("enables root login on all nodes", func() {
					nodeClient.EXPECT().RunCommand(mock.Anything, "ubuntu", mock.Anything).Return(nil)

					// Setup nodes

					err := bs.EnsureRootLoginEnabled()
					Expect(err).NotTo(HaveOccurred())
				})
			})

			It("fails when EnableRootLogin fails", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "ubuntu", mock.Anything).Return(fmt.Errorf("ouch"))

				err := bs.EnsureRootLoginEnabled()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to enable root login"))
			})
		})
	})

	Describe("EnsureJumpboxConfigured", func() {
		Describe("Valid EnsureJumpboxConfigured", func() {
			It("configures jumpbox", func() {
				// Setup jumpbox node requires some commands to run
				nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil)

				err := bs.EnsureJumpboxConfigured()
				Expect(err).NotTo(HaveOccurred())
			})

			It("copies and uses a requested local OMS binary even when OMS is already installed", func() {
				csEnv.RemoteOmsBinaryPath = "./bin/oms-linux-amd64"
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "ubuntu", mock.Anything).Return(nil)
				nodeClient.EXPECT().CopyFile(csEnv.Jumpbox, csEnv.RemoteOmsBinaryPath, "/usr/local/bin/oms").Return(nil)
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", "chmod 0755 /usr/local/bin/oms").Return(nil)
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(command string) bool {
					return strings.HasPrefix(command, "command -v ")
				})).Return(nil).Twice()

				Expect(bs.EnsureJumpboxConfigured()).To(Succeed())
			})
		})

		Describe("Invalid cases", func() {
			It("fails when ConfigureAcceptEnv fails", func() {
				// Setup jumpbox node requires some commands to run
				nodeClient.EXPECT().RunCommand(mock.Anything, "ubuntu", mock.Anything).Return(fmt.Errorf("ouch")).Twice()

				err := bs.EnsureJumpboxConfigured()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to configure AcceptEnv"))
			})

			It("fails when InstallOms fails", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "ubuntu", mock.Anything).Return(nil)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(fmt.Errorf("outch"))

				err := bs.EnsureJumpboxConfigured()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to install OMS"))
			})

			It("fails when the local OMS binary cannot be copied", func() {
				csEnv.RemoteOmsBinaryPath = "./bin/oms-linux-amd64"
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "ubuntu", mock.Anything).Return(nil)
				nodeClient.EXPECT().CopyFile(csEnv.Jumpbox, csEnv.RemoteOmsBinaryPath, "/usr/local/bin/oms").Return(fmt.Errorf("copy error"))

				Expect(bs.EnsureJumpboxConfigured()).To(MatchError(ContainSubstring("failed to copy local OMS binary")))
			})

			It("fails when an OMS dependency cannot be installed", func() {
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "ubuntu", mock.Anything).Return(nil)
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", "command -v oms >/dev/null 2>&1").Return(nil)
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", "command -v sops >/dev/null 2>&1").Return(nil)
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", "command -v age-keygen >/dev/null 2>&1").Return(fmt.Errorf("missing"))
				nodeClient.EXPECT().RunCommand(csEnv.Jumpbox, "root", mock.MatchedBy(func(command string) bool {
					return strings.Contains(command, "dl.filippo.io/age")
				})).Return(fmt.Errorf("download error"))

				Expect(bs.EnsureJumpboxConfigured()).To(MatchError(ContainSubstring("failed to ensure OMS dependencies")))
			})
		})
	})

	Describe("EnsurePackageProxy", func() {
		It("starts no proxy for an installation that is not air-gapped", func() {
			bs.Env.HostOS = gcp.HostOSRHEL9

			Expect(bs.EnsurePackageProxy()).To(Succeed())
			nodeClient.AssertNotCalled(GinkgoT(), "RunCommand", mock.Anything, mock.Anything, mock.Anything)
		})

		Context("for air-gapped Ubuntu hosts", func() {
			var commands []string

			BeforeEach(func() {
				csEnv.Airgapped = true
				commands = nil
			})

			JustBeforeEach(func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						commands = append(commands, command)
						return nil
					})
			})

			It("installs podman with apt to run the same proxy container", func() {
				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(len(commands)).To(BeNumerically(">=", 2), "recorded commands: %v", commands)
				Expect(commands[:2]).To(Equal([]string{"apt-get update", "apt-get install -y podman"}))
				Expect(commands).To(ContainElement(HavePrefix("podman run -d --restart=always --name package-proxy")))
			})

			It("allows the hosts of the apt sources the image ships, in both the one-line and the deb822 format", func() {
				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(commands).To(ContainElement(
					"{ grep -hv '^[[:space:]]*#' /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources 2>/dev/null" +
						" | grep -oE 'https?://[^/:[:space:]]+' | sed -E 's#^https?://##'; } | sort -u > /etc/oms/package-proxy/allowed-domains",
				))
			})
		})

		Context("for air-gapped RHEL hosts", func() {
			var commands []string

			BeforeEach(func() {
				csEnv.HostOS = gcp.HostOSRHEL9
				csEnv.Airgapped = true
				commands = nil
			})

			recordJumpboxCommands := func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						commands = append(commands, command)
						return nil
					})
			}

			It("runs the proxy on the jumpbox with podman", func() {
				recordJumpboxCommands()

				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(commands).NotTo(BeEmpty())
				Expect(commands[0]).To(Equal("dnf install -y podman"))
				Expect(commands).To(ContainElement(
					"podman run -d --restart=always --name package-proxy --net=host" +
						" -v /etc/oms/package-proxy/squid.conf:/etc/squid/squid.conf:Z" +
						" -v /etc/oms/package-proxy/allowed-domains:/etc/squid/allowed-domains:Z" +
						" docker.io/ubuntu/squid:6.6-24.04_beta",
				))
			})

			It("only passes HTTPS and plain HTTP from the VPC to the allowed hosts", func() {
				recordJumpboxCommands()

				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(commands).To(ContainElement(
					"printf '%s\\n' 'http_port 3128' 'acl vpc src 10.10.0.0/20' " +
						"'acl package_repos dstdomain -n \"/etc/squid/allowed-domains\"' 'acl https_port port 443' 'acl http_port port 80' " +
						"'acl CONNECT method CONNECT' 'http_access allow vpc CONNECT https_port package_repos' " +
						"'http_access allow vpc !CONNECT http_port package_repos' " +
						"'http_access deny all' > /etc/oms/package-proxy/squid.conf",
				))
			})

			It("allows Docker's repository and the repositories the image ships, which the nodes share with the jumpbox", func() {
				recordJumpboxCommands()

				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(commands).To(ContainElement(
					"{ printf '%s\\n' 'download.docker.com'; " +
						"grep -hv '^[[:space:]]*#' /etc/yum.repos.d/*.repo 2>/dev/null" +
						" | grep -oE 'https?://[^/:[:space:]]+' | sed -E 's#^https?://##'; } " +
						"| sort -u > /etc/oms/package-proxy/allowed-domains",
				))
			})

			It("replaces a running proxy, so a re-run picks up changed repositories", func() {
				recordJumpboxCommands()

				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(slices.Index(commands, "podman rm -f package-proxy || true")).To(BeNumerically("<",
					slices.IndexFunc(commands, func(command string) bool { return strings.HasPrefix(command, "podman run") })))
			})

			It("waits for the proxy to answer before the nodes use it", func() {
				recordJumpboxCommands()

				Expect(bs.EnsurePackageProxy()).To(Succeed())
				Expect(commands).NotTo(BeEmpty())
				Expect(commands[len(commands)-1]).To(Equal("timeout 60 sh -c 'until curl -s -o /dev/null http://127.0.0.1:3128; do sleep 2; done'"))
			})

			It("names the failed step", func() {
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", "dnf install -y podman").Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.Jumpbox, "root", "mkdir -p /etc/oms/package-proxy").Return(fmt.Errorf("permission denied"))

				err := bs.EnsurePackageProxy()
				Expect(err).To(MatchError(ContainSubstring("failed to set up the package proxy on the jumpbox while creating the configuration directory: permission denied")))
			})

			It("fails without a jumpbox to run on", func() {
				bs.Env.Jumpbox = nil

				Expect(bs.EnsurePackageProxy()).To(MatchError(ContainSubstring("jumpbox not found")))
			})
		})
	})

	Describe("EnsureHostsConfigured", func() {
		const dockerRunningCheck = "rpm -q docker-ce >/dev/null 2>&1 && systemctl is-active --quiet docker.service"

		Describe("Valid EnsureHostsConfigured", func() {
			It("configures hosts", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				err := bs.EnsureHostsConfigured()
				Expect(err).NotTo(HaveOccurred())
			})

			It("installs no packages on Ubuntu hosts", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						Expect(command).NotTo(ContainSubstring("install -y"))
						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
			})

			It("installs the LVM tools and the container SELinux policy on every RHEL host", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				installs := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if command == "dnf install -y lvm2 container-selinux" {
							installs[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(installs).To(Equal(map[string]int{
					"postgres": 1,
					"k0s-1":    1, "k0s-2": 1, "k0s-3": 1,
					"ceph-1": 1, "ceph-2": 1, "ceph-3": 1,
				}))
			})

			It("installs the RHEL host packages only on the Ceph hosts when only they boot RHEL", func() {
				bs.Env.CephHostOS = gcp.HostOSRHEL9
				installs := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if strings.Contains(command, "install -y") {
							installs[n.GetName()+" "+command]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(installs).To(Equal(map[string]int{
					"ceph-1 dnf install -y lvm2 container-selinux": 1,
					"ceph-2 dnf install -y lvm2 container-selinux": 1,
					"ceph-3 dnf install -y lvm2 container-selinux": 1,
				}))
			})

			It("installs and starts Docker from Docker's repository on every RHEL host", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				installs := map[string]int{}
				starts := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						switch command {
						case dockerRunningCheck:
							return fmt.Errorf("docker is not installed")
						case "dnf install -y docker-ce docker-ce-cli containerd.io":
							installs[n.GetName()]++
						case "systemctl enable --now docker.service":
							starts[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())

				hosts := map[string]int{
					"postgres": 1,
					"k0s-1":    1, "k0s-2": 1, "k0s-3": 1,
					"ceph-1": 1, "ceph-2": 1, "ceph-3": 1,
				}
				Expect(installs).To(Equal(hosts))
				Expect(starts).To(Equal(hosts))
			})

			It("retries Docker installation after an RPM lock conflict", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				lockErr := fmt.Errorf("command failed: %w\nerror: can't create transaction lock on /var/lib/rpm/.rpm.lock (Resource temporarily unavailable)", &ssh.ExitError{})
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", dockerRunningCheck).Return(fmt.Errorf("not installed"))
				failed := nodeClient.EXPECT().RunCommand(bs.Env.PostgreSQLNode, "root", "dnf install -y docker-ce docker-ce-cli containerd.io").Return(lockErr).Once()
				nodeClient.EXPECT().RunCommand(bs.Env.PostgreSQLNode, "root", "dnf install -y docker-ce docker-ce-cli containerd.io").Return(nil).Once().NotBefore(failed)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				started := bs.Time.Now()
				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(bs.Time.Now().Sub(started)).To(Equal(10 * time.Second))
			})

			It("stops retrying a busy RPM lock after five minutes", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				lockErr := fmt.Errorf("command failed: %w\nerror: can't create transaction lock on /var/lib/rpm/.rpm.lock (Resource temporarily unavailable)", &ssh.ExitError{})
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", dockerRunningCheck).Return(fmt.Errorf("not installed"))
				nodeClient.EXPECT().RunCommand(bs.Env.PostgreSQLNode, "root", "dnf install -y docker-ce docker-ce-cli containerd.io").Return(lockErr).Times(31)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				started := bs.Time.Now()
				Expect(bs.EnsureHostsConfigured()).To(MatchError(ContainSubstring("RPM transaction lock remained busy for 5m")))
				Expect(bs.Time.Now().Sub(started)).To(Equal(5 * time.Minute))
			})

			It("does not retry a genuine package signature failure", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				signatureErr := fmt.Errorf("command failed: %w\nError: GPG check FAILED", &ssh.ExitError{})
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", dockerRunningCheck).Return(fmt.Errorf("not installed"))
				nodeClient.EXPECT().RunCommand(bs.Env.PostgreSQLNode, "root", "dnf install -y docker-ce docker-ce-cli containerd.io").Return(signatureErr).Once()
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				started := bs.Time.Now()
				Expect(bs.EnsureHostsConfigured()).To(MatchError(ContainSubstring("failed to install Docker on postgres")))
				Expect(bs.Time.Now()).To(Equal(started))
			})

			It("leaves hosts alone that already run Docker, so a re-run does not need the Docker repository", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						Expect(command).NotTo(ContainSubstring("docker.com"))
						Expect(command).NotTo(ContainSubstring("docker-ce docker-ce-cli"))
						Expect(command).NotTo(ContainSubstring("systemctl enable --now docker"))

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
			})

			It("installs Docker only after the container SELinux policy it requires", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				var commands []string

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if n.GetName() == "postgres" {
							commands = append(commands, command)
						}

						if command == dockerRunningCheck {
							return fmt.Errorf("docker is not installed")
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(slices.Index(commands, "dnf install -y lvm2 container-selinux")).To(BeNumerically(">=", 0))
				Expect(slices.Index(commands, "dnf install -y docker-ce docker-ce-cli containerd.io")).To(BeNumerically(">", slices.Index(commands, "dnf install -y lvm2 container-selinux")))
			})

			It("points the Docker repository at the RHEL 9 packages and removes the podman-docker shim", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				var commands []string

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if n.GetName() == "postgres" {
							commands = append(commands, command)
						}

						if command == dockerRunningCheck {
							return fmt.Errorf("docker is not installed")
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(commands).To(ContainElements(
					"printf '%s\\n' '[docker-ce-stable]' 'name=Docker CE Stable - $basearch' "+
						"'baseurl=https://download.docker.com/linux/rhel/9/$basearch/stable' 'enabled=1' 'gpgcheck=1' "+
						"'gpgkey=https://download.docker.com/linux/rhel/gpg' > /etc/yum.repos.d/docker-ce.repo",
					"if rpm -q podman-docker >/dev/null 2>&1; then dnf remove -y podman-docker; fi",
				))
			})

			It("installs Docker through dnf only, so air-gapped hosts fetch it through the package proxy", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						Expect(command).NotTo(HavePrefix("curl"))

						if command == dockerRunningCheck {
							return fmt.Errorf("docker is not installed")
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
			})

			It("points dnf at the package proxy on the jumpbox on every air-gapped RHEL host before installing packages", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				bs.Env.Airgapped = true

				const proxyCommand = "sed -i '/^[[:space:]]*proxy[[:space:]]*=/d' /etc/dnf/dnf.conf" +
					` && sed -i '/^\[main\]/a proxy=http://10.0.0.1:3128' /etc/dnf/dnf.conf` +
					" && grep -qx 'proxy=http://10.0.0.1:3128' /etc/dnf/dnf.conf"

				// Whether each node's dnf was pointed at the proxy by the time it installed packages.
				proxied := map[string]bool{}
				proxiedAtInstall := map[string]bool{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						switch command {
						case proxyCommand:
							proxied[n.GetName()] = true
						case "dnf install -y lvm2 container-selinux":
							proxiedAtInstall[n.GetName()] = proxied[n.GetName()]
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(proxiedAtInstall).To(HaveLen(7))
				Expect(proxiedAtInstall).To(HaveEach(BeTrue()))
			})

			It("removes the package proxy from RHEL hosts that are not air-gapped, so a re-run without air-gapping installs directly", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				removals := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						Expect(command).NotTo(ContainSubstring("proxy=http"))

						if command == "sed -i '/^[[:space:]]*proxy[[:space:]]*=/d' /etc/dnf/dnf.conf" {
							removals[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(removals).To(HaveLen(7))
			})

			It("points apt at the package proxy on the jumpbox on every air-gapped Ubuntu host", func() {
				bs.Env.Airgapped = true

				const proxyCommand = `printf '%s\n' 'Acquire::http::Proxy "http://10.0.0.1:3128";' 'Acquire::https::Proxy "http://10.0.0.1:3128";'` +
					" > /etc/apt/apt.conf.d/99oms-package-proxy"

				configured := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if command == proxyCommand {
							configured[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(configured).To(Equal(map[string]int{
					"postgres": 1,
					"k0s-1":    1, "k0s-2": 1, "k0s-3": 1,
					"ceph-1": 1, "ceph-2": 1, "ceph-3": 1,
				}))
			})

			It("removes the apt proxy drop-in from Ubuntu hosts that are not air-gapped", func() {
				removals := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						Expect(command).NotTo(ContainSubstring("Acquire::"))

						if command == "rm -f /etc/apt/apt.conf.d/99oms-package-proxy" {
							removals[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				Expect(removals).To(HaveLen(7))
			})

			It("creates the directory the installer uploads the age key to on every node", func() {
				mkdirs := map[string]int{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if command == "mkdir -p /etc/codesphere/secrets" {
							mkdirs[n.GetName()]++
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				// The postgres node plus every cluster node of every data center.
				Expect(mkdirs).To(Equal(map[string]int{
					"postgres": 1,
					"k0s-1":    1, "k0s-2": 1, "k0s-3": 1,
					"ceph-1": 1, "ceph-2": 1, "ceph-3": 1,
				}))
			})

			It("creates a secondary data center's own secrets directory on its nodes only", func() {
				secondary := &datacenter.DataCenter{ID: 2, Suffix: "-dc2", SecretsDir: "/etc/codesphere/secrets-dc2"}
				secondary.ControlPlaneNodes = []*node.Node{fakeNode("k0s-1-dc2", nodeClient)}
				secondary.CephNodes = []*node.Node{fakeNode("ceph-1-dc2", nodeClient)}

				bs.Env.DataCenters = []*datacenter.DataCenter{
					{
						ID:                1,
						SecretsDir:        "/etc/codesphere/secrets",
						ControlPlaneNodes: bs.Env.ControlPlaneNodes,
						CephNodes:         bs.Env.CephNodes,
					},
					secondary,
				}

				mkdirs := map[string][]string{}

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(n *node.Node, _ string, command string) error {
						if dir, found := strings.CutPrefix(command, "mkdir -p "); found {
							mkdirs[n.GetName()] = append(mkdirs[n.GetName()], dir)
						}

						return nil
					})

				Expect(bs.EnsureHostsConfigured()).To(Succeed())
				// Both paths on the secondary's nodes, because the installer's fixed path is
				// created everywhere; the secondary's path on nobody else's.
				Expect(mkdirs["k0s-1-dc2"]).To(ConsistOf("/etc/codesphere/secrets", "/etc/codesphere/secrets-dc2"))
				Expect(mkdirs["ceph-1-dc2"]).To(ConsistOf("/etc/codesphere/secrets", "/etc/codesphere/secrets-dc2"))
				Expect(mkdirs["k0s-1"]).To(ConsistOf("/etc/codesphere/secrets"))
				Expect(mkdirs["postgres"]).To(ConsistOf("/etc/codesphere/secrets"))
			})
		})

		Describe("Invalid cases", func() {
			It("names the packages and the node when the RHEL package install fails", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sed -i '/^[[:space:]]*proxy[[:space:]]*=/d' /etc/dnf/dnf.conf").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "dnf install -y lvm2 container-selinux").Return(fmt.Errorf("no repos")).Once()

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to ensure host packages: failed to install lvm2, container-selinux on postgres: no repos")))
			})

			It("fails without a jumpbox to point air-gapped hosts at, before touching any node", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				bs.Env.Airgapped = true
				bs.Env.Jumpbox = nil

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to find the package proxy for postgres: jumpbox not found")))
				nodeClient.AssertNotCalled(GinkgoT(), "RunCommand", mock.Anything, mock.Anything, mock.Anything)
			})

			It("fails when the jumpbox has no internal IP, rather than pointing hosts at a proxy without an address", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				bs.Env.Airgapped = true
				bs.Env.Jumpbox.InternalIP = ""

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to find the package proxy for postgres: jumpbox has no internal IP")))
				nodeClient.AssertNotCalled(GinkgoT(), "RunCommand", mock.Anything, mock.Anything, mock.Anything)
			})

			It("names the node when dnf cannot be pointed at the package proxy", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9
				bs.Env.Airgapped = true

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(fmt.Errorf("read-only file system")).Once()

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to ensure package proxy: failed to configure the package proxy on postgres: read-only file system")))
			})

			It("fails for an unsupported host OS, as an edited infra file can set one", func() {
				bs.Env.HostOS = "debian-12"

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring(`failed to get the host OS settings of the k0s VMs: unsupported host OS "debian-12"`)))
			})

			It("names Docker and the node when the Docker installation fails on RHEL", func() {
				bs.Env.HostOS = gcp.HostOSRHEL9

				nodeClient.EXPECT().RunCommand(mock.Anything, "root", dockerRunningCheck).Return(fmt.Errorf("docker is not installed"))
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "dnf install -y docker-ce docker-ce-cli containerd.io").Return(fmt.Errorf("repo unreachable")).Once()
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(nil)

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to ensure Docker: failed to install Docker on postgres: docker installation command failed: repo unreachable")))
			})

			It("fails when the secrets directory cannot be created", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						if command == "mkdir -p /etc/codesphere/secrets" {
							return fmt.Errorf("ouch")
						}

						return nil
					})

				err := bs.EnsureHostsConfigured()
				Expect(err).To(MatchError(ContainSubstring("failed to create secrets directory on postgres")))
			})

			It("fails when ConfigureInotifyWatches fails", func() {
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", "rm -f /etc/apt/apt.conf.d/99oms-package-proxy").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.Anything, "root", mock.Anything).Return(fmt.Errorf("ouch"))

				err := bs.EnsureHostsConfigured()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to configure inotify watches"))
			})

			It("fails when ConfigureMemoryMap fails", func() {
				mock.InOrder(
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "rm -f /etc/apt/apt.conf.d/99oms-package-proxy").Return(nil).Once(),

					// HasInotifyWatchesConfigured: all 4 checks pass → skip ConfigureInotifyWatches
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo grep -E '^fs.inotify.max_user_watches=1048576' /etc/sysctl.conf >/dev/null 2>&1").Return(nil).Once(),
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo sysctl -n fs.inotify.max_user_watches | grep -q '^1048576$'").Return(nil).Once(),
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo grep -E '^fs.inotify.max_user_instances=8192' /etc/sysctl.conf >/dev/null 2>&1").Return(nil).Once(),
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo sysctl -n fs.inotify.max_user_instances | grep -q '^8192$'").Return(nil).Once(),

					// HasMemoryMapConfigured: line not found → returns false → call ConfigureMemoryMap
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo grep -E '^vm.max_map_count=262144' /etc/sysctl.conf >/dev/null 2>&1").Return(fmt.Errorf("not found")).Once(),

					// ConfigureMemoryMap → configureSysctlLine: line not found → tee fails
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "sudo grep -E '^vm.max_map_count=262144' /etc/sysctl.conf >/dev/null 2>&1").Return(fmt.Errorf("not found")).Once(),
					nodeClient.EXPECT().RunCommand(mock.Anything, "root", "echo 'vm.max_map_count=262144' | sudo tee -a /etc/sysctl.conf").Return(fmt.Errorf("ouch")).Once(),
				)

				err := bs.EnsureHostsConfigured()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to configure memory map"))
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

	Describe("EnsureDNSRecords", func() {
		Describe("Valid EnsureDNSRecords", func() {
			It("ensures DNS records", func() {
				gc.EXPECT().EnsureDNSManagedZone(csEnv.DNSProjectID, csEnv.DNSZoneName, csEnv.BaseDomain+".", mock.Anything).Return(nil)
				gc.EXPECT().EnsureDNSRecordSets(csEnv.DNSProjectID, csEnv.DNSZoneName, mock.MatchedBy(func(records []*dns.ResourceRecordSet) bool {
					// Expect 5 records: cs, *.cs, ws, *.ws, *.ssh.cs
					return len(records) == 5
				})).Return(nil)

				err := bs.EnsureDNSRecords()
				Expect(err).NotTo(HaveOccurred())
			})

			It("points each data center's platform host at its own gateway", func() {
				bs.Env.DataCenters = []*datacenter.DataCenter{
					{
						ID: 1, GatewayIP: "1.1.1.1", PublicGatewayIP: "1.1.1.2", SSHProxyIP: "1.1.1.3",
						WorkspaceHostingBaseDomain: "1.ws.example.com", SSHBaseDomain: "1.ssh.cs.example.com",
					},
					{
						ID: 2, Suffix: "-dc2", GatewayIP: "2.2.2.1", PublicGatewayIP: "2.2.2.2", SSHProxyIP: "2.2.2.3",
						WorkspaceHostingBaseDomain: "2.ws.example.com", SSHBaseDomain: "2.ssh.cs.example.com",
					},
				}

				gc.EXPECT().EnsureDNSManagedZone(csEnv.DNSProjectID, csEnv.DNSZoneName, csEnv.BaseDomain+".", mock.Anything).Return(nil)

				targets := map[string]string{}

				gc.EXPECT().EnsureDNSRecordSets(csEnv.DNSProjectID, csEnv.DNSZoneName, mock.Anything).
					RunAndReturn(func(_ string, _ string, records []*dns.ResourceRecordSet) error {
						for _, r := range records {
							targets[r.Name] = r.Rrdatas[0]
						}

						return nil
					})

				Expect(bs.EnsureDNSRecords()).To(Succeed())
				// The shared platform name stays on the primary data center's gateway, but the
				// per-data-center platform host the frontend calls resolves to its own gateway.
				Expect(targets["cs.example.com."]).To(Equal("1.1.1.1"))
				Expect(targets["*.cs.example.com."]).To(Equal("1.1.1.1"))
				Expect(targets["1.cs.example.com."]).To(Equal("1.1.1.1"))
				Expect(targets["2.cs.example.com."]).To(Equal("2.2.2.1"))
				Expect(targets["*.2.cs.example.com."]).To(Equal("2.2.2.1"))
				// Workspaces and SSH keep pointing at the public gateway and SSH proxy.
				Expect(targets["2.ws.example.com."]).To(Equal("2.2.2.2"))
				Expect(targets["*.2.ssh.cs.example.com."]).To(Equal("2.2.2.3"))
			})
		})

		Describe("Invalid cases", func() {
			It("fails when EnsureDNSManagedZone fails", func() {
				gc.EXPECT().EnsureDNSManagedZone(csEnv.DNSProjectID, csEnv.DNSZoneName, csEnv.BaseDomain+".", mock.Anything).Return(fmt.Errorf("zone error"))

				err := bs.EnsureDNSRecords()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to ensure DNS managed zone"))
			})

			It("fails when EnsureDNSRecordSets fails", func() {
				gc.EXPECT().EnsureDNSManagedZone(csEnv.DNSProjectID, csEnv.DNSZoneName, csEnv.BaseDomain+".", mock.Anything).Return(nil)
				gc.EXPECT().EnsureDNSRecordSets(csEnv.DNSProjectID, csEnv.DNSZoneName, mock.Anything).Return(fmt.Errorf("record error"))

				err := bs.EnsureDNSRecords()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to ensure DNS record sets"))
			})
		})
	})

	Describe("UpdateInstallConfig", func() {
		BeforeEach(func() {
			csEnv.PublicGatewayIP = "1.1.1.2"

			icg.EXPECT().GetVault().Return(&files.InstallVault{}).Maybe()
			icg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil).Maybe()
			icg.EXPECT().WriteInstallConfig(mock.Anything, mock.Anything).Return(nil).Maybe()
			icg.EXPECT().WriteVault(mock.Anything, mock.Anything).Return(nil).Maybe()
			nodeClient.EXPECT().CopyFile(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			nodeClient.EXPECT().RunCommand(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		})

		It("assigns reserved gateway IPs at service creation in both gateway modes", func() {
			Expect(bs.UpdateInstallConfig()).To(Succeed())
			gateway := bs.Env.InstallConfig.Cluster.Gateway.Override
			publicGateway := bs.Env.InstallConfig.Cluster.PublicGateway.Override

			Expect(gateway["gateway"]).To(Equal(map[string]any{"proxy": map[string]any{"service": map[string]any{"loadBalancerIP": csEnv.GatewayIP}}}))
			Expect(publicGateway["gateway"]).To(Equal(map[string]any{"proxy": map[string]any{"service": map[string]any{"loadBalancerIP": csEnv.PublicGatewayIP}}}))
			Expect(gateway["ingress-nginx"]).To(Equal(map[string]any{"controller": map[string]any{"service": map[string]any{"loadBalancerIP": csEnv.GatewayIP}}}))
		})
		It("serves the applications' charts from a mirrored registry", func() {
			bs.Env.RegistryType = gcp.RegistryTypeLocalContainer
			bs.Env.InstallConfig.Registry.Server = "10.0.0.1"

			Expect(bs.UpdateInstallConfig()).To(Succeed())
			Expect(bs.Env.InstallConfig.PcApps).To(HaveKeyWithValue("chartsRegistry", "10.0.0.1/codesphere-cloud/charts"))
		})

		// A re-run reads the config the previous run wrote, whose jumpbox may have had another IP.
		It("replaces a charts registry left from a previous registry address", func() {
			bs.Env.RegistryType = gcp.RegistryTypeLocalContainer
			bs.Env.InstallConfig.Registry.Server = "10.0.0.8"
			bs.Env.InstallConfig.PcApps = files.ChartValues{"chartsRegistry": "10.0.0.7/codesphere-cloud/charts"}

			Expect(bs.UpdateInstallConfig()).To(Succeed())
			Expect(bs.Env.InstallConfig.PcApps).To(HaveKeyWithValue("chartsRegistry", "10.0.0.8/codesphere-cloud/charts"))
		})

		DescribeTable("leaves the applications' charts on GHCR without a mirror",
			func(registryType gcp.RegistryType, server string) {
				bs.Env.RegistryType = registryType
				bs.Env.InstallConfig.Registry.Server = server

				Expect(bs.UpdateInstallConfig()).To(Succeed())
				Expect(bs.Env.InstallConfig.PcApps).NotTo(HaveKey("chartsRegistry"))
			},
			Entry("GitHub", gcp.RegistryTypeGitHub, "ghcr.io"),
			// An artifact registry holds no charts, the package is only mirrored into a local one.
			Entry("artifact registry", gcp.RegistryTypeArtifactRegistry, "europe-docker.pkg.dev/pid/repo"),
		)
	})

	DescribeTable("uses a package override only for manual or local installs", func(version, local string, wantsPackage bool) {
		csEnv.InstallVersion = version
		csEnv.InstallLocal = local
		dc := gcp.BuildDataCenters(csEnv)[0]

		command := bs.InstallCommand(dc, "example-installer.tar.gz")
		if wantsPackage {
			Expect(command).To(ContainSubstring(" -p example-installer.tar.gz"))
		} else {
			Expect(command).NotTo(ContainSubstring(" -p "))
		}
	},
		Entry("manual command without a version", "", "", true),
		Entry("local archive", "", "local.tar.gz", true),
		Entry("config-selected version", "master", "", false),
	)

	It("codesphere-via-argocd set -> install command passes it on", func() {
		csEnv.CodesphereViaArgoCD = true
		dc := gcp.BuildDataCenters(csEnv)[0]

		Expect(bs.InstallCommand(dc, "example-installer.tar.gz")).To(HaveSuffix(" --codesphere-via-argocd"))
	})

	It("codesphere-via-argocd not set -> install command leaves it out", func() {
		dc := gcp.BuildDataCenters(csEnv)[0]

		Expect(bs.InstallCommand(dc, "example-installer.tar.gz")).NotTo(ContainSubstring("--codesphere-via-argocd"))
	})

	Describe("InstallCodesphere", func() {
		BeforeEach(func() {
			csEnv.InstallVersion = "v1.2.3"
			csEnv.InstallHash = "abc1234567890"
			csEnv.ContainerRegistryURL = "10.10.0.2"

			icg.EXPECT().GetSecretFilePath().Return("/etc/codesphere/secrets/prod.vault.yaml").Maybe()
		})

		Describe("Valid InstallCodesphere", func() {
			Context("Direct GitHub access", func() {
				BeforeEach(func() {
					csEnv.GitHubPAT = "fake-pat"
					csEnv.RegistryUser = "fake-user"
					csEnv.RegistryType = "github"
				})
				It("downloads and installs lite package", func() {
					// Expect download package

					// Expect install codesphere
					nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
						"oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml -s kubernetes,load-container-images").Return(nil)

					err := bs.InstallCodesphere()
					Expect(err).NotTo(HaveOccurred())
				})

				Context("after the command was interrupted", func() {
					BeforeEach(func() {
						cancelled, cancel := context.WithCancel(context.Background())
						cancel()

						ctx = cancelled
					})

					It("does not start installing in a data center", func() {
						err := bs.InstallCodesphere()
						Expect(err).To(MatchError(context.Canceled))
						Expect(err).To(MatchError(ContainSubstring("stopped before installing Codesphere in data center")))
					})
				})
			})

			Context("without explicit hash", func() {
				BeforeEach(func() {
					// Simulate that ValidateInput has populated the hash
					csEnv.InstallHash = "def9876543210"
				})
				It("downloads and installs codesphere", func() {
					// Expect download package
					nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H def9876543210 codesphere-v1.2.3").Return(nil)

					// Expect mirroring the package artifacts into the local registry
					nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-def9876543210-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil)

					// Expect install codesphere
					nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml --argo-registry-ca /root/registry.crt -s kubernetes,load-container-images").Return(nil)

					err := bs.InstallCodesphere()
					Expect(err).NotTo(HaveOccurred())
				})
			})

			It("downloads and installs codesphere with hash", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-abc1234567890-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml --argo-registry-ca /root/registry.crt -s kubernetes,load-container-images").Return(nil)

				err := bs.InstallCodesphere()
				Expect(err).NotTo(HaveOccurred())
			})

			It("copies the pc-apps values files to the jumpbox and passes them in order", func() {
				csEnv.PCAppsValues = []string{"values/base.yaml", "overlay/base.yaml"}

				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil)
				nodeClient.EXPECT().CopyFile(mock.Anything, "values/base.yaml", "/root/pc-apps-values/0-base.yaml").Return(nil)
				nodeClient.EXPECT().CopyFile(mock.Anything, "overlay/base.yaml", "/root/pc-apps-values/1-base.yaml").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-abc1234567890-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml --argo-registry-ca /root/registry.crt --pc-apps-values /root/pc-apps-values/0-base.yaml --pc-apps-values /root/pc-apps-values/1-base.yaml -s kubernetes,load-container-images").Return(nil)

				err := bs.InstallCodesphere()
				Expect(err).NotTo(HaveOccurred())
			})

			It("fails when a pc-apps values file cannot be copied", func() {
				csEnv.PCAppsValues = []string{"base.yaml"}

				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil)
				nodeClient.EXPECT().CopyFile(mock.Anything, "base.yaml", "/root/pc-apps-values/0-base.yaml").Return(fmt.Errorf("copy error"))

				err := bs.InstallCodesphere()
				Expect(err).To(MatchError(ContainSubstring("failed to copy pc-apps values file base.yaml to jumpbox")))
			})

			It("preserves requested skip steps without duplicating kubernetes", func() {
				csEnv.InstallSkipSteps = []string{"postgres", "kubernetes"}

				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-abc1234567890-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml --argo-registry-ca /root/registry.crt -s kubernetes,postgres,load-container-images").Return(nil)

				err := bs.InstallCodesphere()
				Expect(err).NotTo(HaveOccurred())
			})

			Context("with local package", func() {
				BeforeEach(func() {
					csEnv.InstallLocal = "fake-installer-lite.tar.gz"
					csEnv.InstallVersion = ""
					csEnv.InstallHash = ""
				})
				Context("using the github registry", func() {
					BeforeEach(func() {
						csEnv.RegistryType = gcp.RegistryTypeGitHub
					})
					It("installs codesphere from local package", func() {
						nodeClient.EXPECT().CopyFile(mock.Anything, csEnv.InstallLocal, "/root/local-installer-lite.tar.gz").Return(nil)
						nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
							"oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml -p local-installer-lite.tar.gz -s kubernetes,load-container-images").Return(nil)

						err := bs.InstallCodesphere()
						Expect(err).NotTo(HaveOccurred())
					})
				})
				Context("using the local registry", func() {
					BeforeEach(func() {
						csEnv.RegistryType = gcp.RegistryTypeLocalContainer
						csEnv.InstallLocal = "fake-installer-lite.tar.gz"
					})
					It("installs codesphere from local package", func() {
						nodeClient.EXPECT().CopyFile(mock.Anything, csEnv.InstallLocal, "/root/local-installer-lite.tar.gz").Return(nil)
						nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
							"oms copy package -p local-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil)
						nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
							"oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml -p local-installer-lite.tar.gz --argo-registry-ca /root/registry.crt -s kubernetes,load-container-images").Return(nil)

						err := bs.InstallCodesphere()
						Expect(err).NotTo(HaveOccurred())
					})
				})
			})
		})

		Describe("Invalid cases", func() {
			Context("without explicit hash", func() {
				BeforeEach(func() {
					// Simulate that ValidateInput has not populated the hash
					csEnv.InstallHash = ""
				})
				It("fails", func() {
					err := bs.InstallCodesphere()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("install hash must be set when install version is set"))
				})
			})

			Context("neither local nor install version specified", func() {
				BeforeEach(func() {
					csEnv.InstallVersion = ""
					csEnv.InstallHash = ""
				})
				It("fails", func() {
					err := bs.InstallCodesphere()
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("either install version or a local package must be specified"))
				})
			})

			It("fails when download package fails", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(fmt.Errorf("download error"))

				err := bs.InstallCodesphere()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to download Codesphere package from jumpbox"))
			})

			It("fails when mirroring package artifacts fails", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-abc1234567890-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(fmt.Errorf("copy error")).Once()

				err := bs.InstallCodesphere()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to mirror package artifacts into the local registry"))
			})

			It("fails when install codesphere fails", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "mkdir -p oms-workdir && cd oms-workdir && oms download package -f installer-lite.tar.gz -H abc1234567890 codesphere-v1.2.3").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms copy package -p oms-workdir/codesphere-v1.2.3-abc1234567890-installer-lite.tar.gz --dest 10.10.0.2 --yes").Return(nil).Once()
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml --argo-registry-ca /root/registry.crt -s kubernetes,load-container-images").Return(fmt.Errorf("install error")).Once()

				err := bs.InstallCodesphere()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to install Codesphere from jumpbox"))
			})
		})
	})

	Describe("InstallK0sAndCodesphere", func() {
		BeforeEach(func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(func(c string) bool { return strings.Contains(c, "# Fetch on the connected jumpbox") })).Return(nil).Maybe()
		})

		var vault *files.InstallVault

		const installCommand = "oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml -s kubernetes,load-container-images"

		BeforeEach(func() {
			csEnv.InstallVersion = "v1.2.3"
			csEnv.InstallHash = "abc1234567890"
			csEnv.K0sVersion = "v1.31.14+k0s.0"
			csEnv.RegistryType = gcp.RegistryTypeGitHub

			icg.EXPECT().GetSecretFilePath().Return("/etc/codesphere/secrets/prod.vault.yaml").Maybe()

			vault = &files.InstallVault{}
			addKubeconfig(vault)
			icg.EXPECT().GetVault().Return(vault).Maybe()
		})

		expectConfigScriptUploaded := func() {
			fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
			nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)
		}

		// expectK0sChecks answers the k0s check of the i-th control plane node with results[i].
		expectK0sChecks := func(results ...error) {
			services := []string{"k0scontroller", "k0sworker", "k0sworker"}
			for i, result := range results {
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[i], "root", k0sCheckCommand(services[i], "v1.31.14+k0s.0")).Return(result)
			}
		}

		isK0sInstall := func(command string) bool {
			return strings.HasPrefix(command, "oms install k0s ")
		}

		expectK0sDownloaded := func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", "oms download k0s --version v1.31.14+k0s.0").Return(nil)
		}

		It("given a controller without configured k0s, when Codesphere is installed, then k0s is installed and configured before Codesphere", func() {
			expectConfigScriptUploaded()
			expectK0sChecks(errK0sNotConfigured)
			expectK0sDownloaded()
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(isK0sInstall)).Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sNodeWaitCommand).Return(nil)
			configured := nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "/root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", installCommand).Return(nil).NotBefore(configured.Call)

			Expect(bs.InstallK0sAndCodesphere()).To(Succeed())
		})

		It("given k0s configured in the requested version on every node, when Codesphere is installed, then k0s is not reinstalled but waited for and configured", func() {
			expectConfigScriptUploaded()
			expectK0sChecks(nil, nil, nil)

			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			wait := nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sNodeWaitCommand).Return(nil)
			install := nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", installCommand).Return(nil)
			install.NotBefore(wait.Call)

			configured := nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "/root/configure-k0s.sh").Return(nil)
			wait.NotBefore(configured.Call)

			Expect(bs.InstallK0sAndCodesphere()).To(Succeed())
		})

		It("given a vault without the kubeconfig, when Codesphere is installed, then k0s is installed again without checking the nodes", func() {
			vault.Secrets = nil

			expectConfigScriptUploaded()
			expectK0sDownloaded()
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(isK0sInstall)).Return(fmt.Errorf("stop after the decision"))

			Expect(bs.InstallK0sAndCodesphere()).To(MatchError(ContainSubstring("failed to install k0s from jumpbox")))
		})

		It("given a worker VM recreated without k0s, when Codesphere is installed, then k0s is installed again", func() {
			expectConfigScriptUploaded()
			expectK0sChecks(nil, nil, errK0sNotConfigured)
			expectK0sDownloaded()
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(isK0sInstall)).Return(fmt.Errorf("stop after the decision"))

			Expect(bs.InstallK0sAndCodesphere()).To(MatchError(ContainSubstring("failed to install k0s from jumpbox")))
		})

		It("given a node the check cannot reach, when Codesphere is installed, then the bootstrap fails without reinstalling k0s", func() {
			expectConfigScriptUploaded()
			expectK0sChecks(nil, fmt.Errorf("failed to get client: i/o timeout"))

			err := bs.InstallK0sAndCodesphere()
			Expect(err).To(MatchError(ContainSubstring("failed to check the running k0s (data center 1)")))
			Expect(err).To(MatchError(ContainSubstring("failed to check k0s on k0s-2: failed to get client: i/o timeout")))
		})

		Context("when only Codesphere is installed", func() {
			BeforeEach(func() {
				csEnv.InstallCodesphereOnly = true
			})

			It("given a running cluster, when Codesphere is installed, then only the Codesphere-only install runs and k0s is left untouched", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", installCommand+" --codesphere-only").Return(nil)

				Expect(bs.InstallK0sAndCodesphere()).To(Succeed())
			})

			It("given skip steps, when Codesphere is installed, then they are passed on together with --codesphere-only", func() {
				csEnv.InstallSkipSteps = []string{"set-up-cluster"}

				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
					"oms install codesphere --direct-connection=true -c /etc/codesphere/config.yaml -k /etc/codesphere/secrets/age_key.txt --vault /etc/codesphere/secrets/prod.vault.yaml -s kubernetes,set-up-cluster,load-container-images --codesphere-only").Return(nil)

				Expect(bs.InstallK0sAndCodesphere()).To(Succeed())
			})

			It("given a failing install, when Codesphere is installed, then the install error is returned", func() {
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", installCommand+" --codesphere-only").Return(fmt.Errorf("install error"))

				Expect(bs.InstallK0sAndCodesphere()).To(MatchError(ContainSubstring("failed to install Codesphere")))
			})
		})
	})

	Describe("InstallK0s", func() {
		BeforeEach(func() {
			csEnv.InstallVersion = "v1.2.3"
			csEnv.InstallHash = "abc1234567890"
			csEnv.K0sVersion = "v1.31.14+k0s.0"
		})

		It("downloads k0s and lets k0sctl distribute it independently of the Codesphere package", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms install k0s --version v1.31.14+k0s.0 --install-config /etc/codesphere/config.yaml --yes --vault /etc/codesphere/secrets/prod.vault.yaml --vault-priv-key /etc/codesphere/secrets/age_key.txt").Return(nil)

			err := bs.InstallK0s(gcp.BuildDataCenters(bs.Env))
			Expect(err).NotTo(HaveOccurred())
		})

		It("reports a native k0s installation failure", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(func(command string) bool {
				return strings.HasPrefix(command, "oms install k0s ")
			})).Return(fmt.Errorf("k0s error"))

			err := bs.InstallK0s(gcp.BuildDataCenters(bs.Env))
			Expect(err).To(MatchError(ContainSubstring("failed to install k0s from jumpbox")))
		})

		It("applies the generated airgap k0sctl config when airgapped", func() {
			csEnv.Airgapped = true

			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms install k0s --config /etc/codesphere/k0sctl-config.yaml --vault /etc/codesphere/secrets/prod.vault.yaml --vault-priv-key /etc/codesphere/secrets/age_key.txt").Return(nil)

			Expect(bs.InstallK0s(gcp.BuildDataCenters(bs.Env))).To(Succeed())
		})
	})

	Describe("DownloadK0s", func() {
		BeforeEach(func() {
			csEnv.K0sVersion = "v1.31.14+k0s.0"
		})

		It("caches the k0s binary on the jumpbox", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms download k0s --version v1.31.14+k0s.0").Return(nil)

			Expect(bs.DownloadK0s()).To(Succeed())
		})

		It("caches the k0s binary and airgap bundle on the jumpbox for airgapped bootstraps", func() {
			csEnv.Airgapped = true

			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms download k0s --version v1.31.14+k0s.0 --airgapped").Return(nil)

			Expect(bs.DownloadK0s()).To(Succeed())
		})

		It("reports a failing download on the jumpbox", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms download k0s --version v1.31.14+k0s.0").Return(fmt.Errorf("network error"))

			err := bs.DownloadK0s()
			Expect(err).To(MatchError(ContainSubstring("failed to download k0s on jumpbox")))
			Expect(err).To(MatchError(ContainSubstring("network error")))
		})
	})

	Describe("GenerateK0sAirgapConfig", func() {
		BeforeEach(func() {
			csEnv.K0sVersion = "v1.31.14+k0s.0"
		})

		It("generates the airgap k0sctl config on the jumpbox without installing it", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root",
				"oms init k0s-config --version v1.31.14+k0s.0 --install-config /etc/codesphere/config.yaml --airgapped --output /etc/codesphere/k0sctl-config.yaml --yes").Return(nil)

			Expect(bs.GenerateK0sAirgapConfig(gcp.BuildDataCenters(bs.Env))).To(Succeed())
		})

		It("reports a failing config generation on the jumpbox", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(func(command string) bool {
				return strings.HasPrefix(command, "oms init k0s-config ")
			})).Return(fmt.Errorf("airgap bundle not found"))

			err := bs.GenerateK0sAirgapConfig(gcp.BuildDataCenters(bs.Env))
			Expect(err).To(MatchError(ContainSubstring("failed to generate k0s airgap config (data center 1)")))
			Expect(err).To(MatchError(ContainSubstring("airgap bundle not found")))
		})

		It("generates a separate airgap k0sctl config for every data center", func() {
			bs.Env.DataCenters = []*datacenter.DataCenter{
				{ID: 1, RemoteConfigPath: "/etc/codesphere/config.yaml", ControlPlaneNodes: bs.Env.ControlPlaneNodes},
				{ID: 2, Suffix: "-dc2", RemoteConfigPath: "/etc/codesphere/config-dc2.yaml", ControlPlaneNodes: []*node.Node{fakeNode("k0s-1-dc2", nodeClient)}},
			}

			var jumpboxCommands []string

			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).
				Run(func(_ *node.Node, _ string, command string) { jumpboxCommands = append(jumpboxCommands, command) }).
				Return(nil)

			Expect(bs.GenerateK0sAirgapConfig(bs.Env.DataCenters)).To(Succeed())
			Expect(jumpboxCommands).To(Equal([]string{
				"oms init k0s-config --version v1.31.14+k0s.0 --install-config /etc/codesphere/config.yaml --airgapped --output /etc/codesphere/k0sctl-config.yaml --yes",
				"oms init k0s-config --version v1.31.14+k0s.0 --install-config /etc/codesphere/config-dc2.yaml --airgapped --output /etc/codesphere/k0sctl-config-dc2.yaml --yes",
			}))
		})
	})

	Describe("EnsureK0s", func() {
		BeforeEach(func() {
			nodeClient.EXPECT().RunCommand(mock.Anything, "root", "/root/configure-k0s.sh").Return(nil).Maybe()

			csEnv.K0sVersion = "v1.31.14+k0s.0"
			csEnv.Airgapped = true

			vault := &files.InstallVault{}
			addKubeconfig(vault)
			icg.EXPECT().GetVault().Return(vault).Maybe()
			nodeClient.EXPECT().RunCommand(csEnv.ControlPlaneNodes[0], "root", k0sCheckCommand("k0scontroller", "v1.31.14+k0s.0")).Return(errK0sNotConfigured)
		})

		It("installs an airgapped cluster from the airgap config it generates", func() {
			var jumpboxCommands []string

			fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
			nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).
				Run(func(_ *node.Node, _ string, command string) {
					if strings.HasPrefix(command, "oms ") {
						jumpboxCommands = append(jumpboxCommands, command)
					}
				}).
				Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sNodeWaitCommand).Return(nil)

			Expect(bs.EnsureK0s()).To(Succeed())
			Expect(jumpboxCommands).To(Equal([]string{
				"oms download k0s --version v1.31.14+k0s.0 --airgapped",
				"oms init k0s-config --version v1.31.14+k0s.0 --install-config /etc/codesphere/config.yaml --airgapped --output /etc/codesphere/k0sctl-config.yaml --yes",
				"oms install k0s --config /etc/codesphere/k0sctl-config.yaml --vault /etc/codesphere/secrets/prod.vault.yaml --vault-priv-key /etc/codesphere/secrets/age_key.txt",
			}))
		})

		Context("when a step fails", func() {
			var jumpboxCommands []string

			// failJumpboxCommand records the jumpbox commands and fails the one starting with prefix.
			failJumpboxCommand := func(prefix string) {
				jumpboxCommands = nil

				fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
				nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)
				nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).
					RunAndReturn(func(_ *node.Node, _ string, command string) error {
						if strings.HasPrefix(command, "oms ") {
							jumpboxCommands = append(jumpboxCommands, command)
						}

						if strings.HasPrefix(command, prefix) {
							return fmt.Errorf("step error")
						}

						return nil
					})
			}

			It("does not generate a config or install k0s when the bundle download fails", func() {
				failJumpboxCommand("oms download k0s ")

				Expect(bs.EnsureK0s()).To(MatchError(ContainSubstring("failed to download k0s")))
				Expect(jumpboxCommands).To(Equal([]string{"oms download k0s --version v1.31.14+k0s.0 --airgapped"}))
			})

			It("does not install k0s when the airgap config generation fails", func() {
				failJumpboxCommand("oms init k0s-config ")

				Expect(bs.EnsureK0s()).To(MatchError(ContainSubstring("failed to generate k0s airgap config")))
				Expect(jumpboxCommands).To(HaveLen(2))
				Expect(jumpboxCommands).NotTo(ContainElement(HavePrefix("oms install k0s ")))
			})
		})

		It("downloads k0s and installs a non-airgapped cluster from the install-config without the airgap steps", func() {
			csEnv.Airgapped = false

			var jumpboxCommands []string

			fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
			nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).
				Run(func(_ *node.Node, _ string, command string) {
					if strings.HasPrefix(command, "oms ") {
						jumpboxCommands = append(jumpboxCommands, command)
					}
				}).
				Return(nil)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sNodeWaitCommand).Return(nil)

			Expect(bs.EnsureK0s()).To(Succeed())
			Expect(jumpboxCommands).To(Equal([]string{
				"oms download k0s --version v1.31.14+k0s.0",
				"oms install k0s --version v1.31.14+k0s.0 --install-config /etc/codesphere/config.yaml --yes --vault /etc/codesphere/secrets/prod.vault.yaml --vault-priv-key /etc/codesphere/secrets/age_key.txt",
			}))
		})
	})

	Describe("WaitForK0sNodes", func() {
		const command = k0sNodeWaitCommand

		It("waits for every node before installing cluster components", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", command).Return(nil)

			Expect(bs.WaitForK0sNodes()).To(Succeed())
		})

		It("reports nodes that fail to become ready", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", command).Return(fmt.Errorf("timeout"))

			Expect(bs.WaitForK0sNodes()).To(MatchError(ContainSubstring("k0s nodes did not become ready")))
		})
		It("retries the controller API after restart before checking node readiness", func() {
			refused := nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(errK0sNotConfigured).Once()
			ready := nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(nil).Once().NotBefore(refused)
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", command).Return(nil).Once().NotBefore(ready)
			started := bs.Time.Now()
			Expect(bs.WaitForK0sNodes()).To(Succeed())
			Expect(bs.Time.Now().Sub(started)).To(Equal(5 * time.Second))
		})
		It("bounds API startup retries and keeps the last failure in the error", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(fmt.Errorf("connection refused: %w", errK0sNotConfigured))
			started := bs.Time.Now()
			err := bs.WaitForK0sNodes()
			Expect(err).To(MatchError(ContainSubstring("k0s API did not become ready within 5m0s")))
			Expect(err).To(MatchError(ContainSubstring("connection refused")))
			Expect(bs.Time.Now().Sub(started)).To(Equal(5 * time.Minute))
		})
		It("reports SSH failures without retrying or attempting a node wait", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", k0sAPIReadyCommand).Return(fmt.Errorf("failed to get client: SSH authentication failed")).Once()
			started := bs.Time.Now()
			Expect(bs.WaitForK0sNodes()).To(MatchError(ContainSubstring("SSH authentication failed")))
			Expect(bs.Time.Now()).To(Equal(started))
		})
	})

	Describe("RunK0sConfigScript", func() {
		BeforeEach(func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.MatchedBy(func(c string) bool { return strings.Contains(c, "# Fetch on the connected jumpbox") })).Return(nil).Maybe()
		})
		It("runs the script on the first control plane node", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "/root/configure-k0s.sh").Return(nil)

			Expect(bs.RunK0sConfigScript()).To(Succeed())
		})

		It("fails when the script exits with an error", func() {
			nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "/root/configure-k0s.sh").Return(fmt.Errorf("command failed: exit status 1"))

			err := bs.RunK0sConfigScript()
			Expect(err).To(MatchError(ContainSubstring("failed to run k0s config script")))
			Expect(err).To(MatchError(ContainSubstring("exit status 1")))
		})
	})

	Describe("cloud controller staging", func() {
		It("stages airgap dependencies from the jumpbox before enabling the node cloud provider", func() {
			csEnv.Airgapped = true

			var cloudCommand string

			staged := nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).Run(func(_ *node.Node, _ string, c string) { cloudCommand = c }).Return(nil).Once()
			nodeClient.EXPECT().RunCommand(mock.Anything, "root", "/root/configure-k0s.sh").Return(nil).NotBefore(staged).Once()
			Expect(bs.RunK0sConfigScript()).To(Succeed())
			Expect(cloudCommand).To(ContainSubstring("curl --fail --location --retry 3 https://raw.githubusercontent.com/"))
			Expect(cloudCommand).To(ContainSubstring("podman save --format docker-archive"))
			Expect(cloudCommand).To(ContainSubstring("k0s ctr -n k8s.io images import -"))
			Expect(cloudCommand).To(ContainSubstring("imagePullPolicy: IfNotPresent"))
			Expect(cloudCommand).To(ContainSubstring("hostNetwork: true"))
			Expect(cloudCommand).To(ContainSubstring("dnsPolicy: Default"))
			Expect(cloudCommand).To(ContainSubstring("create configmap cloud-config --from-file=cloud.conf -n kube-system --dry-run=client -o yaml"))
			Expect(cloudCommand).NotTo(ContainSubstring("patch svc"))
		})
		It("stops before changing node services when jumpbox staging fails", func() {
			nodeClient.EXPECT().RunCommand(mock.MatchedBy(jumpboxMatcher), "root", mock.Anything).Return(fmt.Errorf("image download failed")).Once()
			Expect(bs.RunK0sConfigScript()).To(MatchError(ContainSubstring("failed to configure cloud controller from jumpbox")))
		})
	})

	Describe("GenerateK0sConfigScript", func() {
		Describe("Valid GenerateK0sConfigScript", func() {
			It("generates script", func() {
				fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
				nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)

				err := bs.GenerateK0sConfigScript()
				Expect(err).NotTo(HaveOccurred())
			})

			Describe("script content", func() {
				var script string

				JustBeforeEach(func() {
					fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).
						Run(func(_ string, content []byte, _ os.FileMode) { script = string(content) }).
						Return(nil)
					nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
					nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(nil)

					Expect(bs.GenerateK0sConfigScript()).To(Succeed())
				})

				It("given a natively installed k0s, when the script is generated, then it calls the k0s binary on the PATH", func() {
					Expect(script).To(ContainSubstring(`alias kubectl="k0s kubectl"`))
					Expect(script).NotTo(ContainSubstring("/etc/codesphere/deps/kubernetes"))
				})

				It("given any failing command, when the script runs, then it exits with an error", func() {
					Expect(script).To(HavePrefix("#!/bin/bash\nset -eo pipefail\n"))
					Expect(script).NotTo(ContainSubstring("set +e"))
				})

				It("given a rerun on a configured cluster, when the script runs, then k0s is restarted only where it does not run with the cloud provider flag", func() {
					Expect(script).To(ContainSubstring("tr '\\0' ' ' < /proc/$(systemctl show --property MainPID --value k0scontroller)/cmdline | grep -q -- ' --enable-cloud-provider' || { sed -i "))
					Expect(script).To(ContainSubstring("systemctl restart k0scontroller; }"))
				})

				It("keeps cluster resources and internet downloads out of the node script", func() {
					Expect(script).NotTo(ContainSubstring("https://"))
					Expect(script).NotTo(ContainSubstring("patch svc"))
					Expect(script).NotTo(ContainSubstring("cloud-config"))
				})
			})
		})

		Describe("Invalid cases", func() {
			It("fails when WriteFile fails", func() {
				fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(fmt.Errorf("write error"))

				err := bs.GenerateK0sConfigScript()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to write configure-k0s.sh"))
			})

			It("fails when CopyFile fails", func() {
				fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)
				nodeClient.EXPECT().CopyFile(mock.Anything, "configure-k0s.sh", "/root/configure-k0s.sh").Return(fmt.Errorf("copy error"))

				err := bs.GenerateK0sConfigScript()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy configure-k0s.sh to control plane node"))
			})

			It("fails when RunSSHCommand chmod fails", func() {
				fw.EXPECT().WriteFile("configure-k0s.sh", mock.Anything, os.FileMode(0755)).Return(nil)

				nodeClient.EXPECT().CopyFile(bs.Env.ControlPlaneNodes[0], "configure-k0s.sh", "/root/configure-k0s.sh").Return(nil)
				nodeClient.EXPECT().RunCommand(bs.Env.ControlPlaneNodes[0], "root", "chmod +x /root/configure-k0s.sh").Return(fmt.Errorf("chmod error"))

				err := bs.GenerateK0sConfigScript()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to make configure-k0s.sh executable"))
			})
		})
	})
})

func fakeNode(name string, commandRunner node.Client) *node.Node {
	return &node.Node{
		Name:       name,
		ExternalIP: "1.2.3.4",
		InternalIP: "10.0.0.1",

		NodeClient: commandRunner,
	}
}
