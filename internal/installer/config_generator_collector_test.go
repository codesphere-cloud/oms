// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
)

var _ = Describe("ConfigGeneratorCollector", func() {
	var (
		manager installer.InstallConfigManager
	)

	BeforeEach(func() {
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "")

		manager = newPlainInstallConfigManager()
		manager.GetInstallConfig().Registry.Server = installer.CodesphereRegistryURL
		manager.GetVault().SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "existing-portal-key"}})
	})

	Describe("CollectInteractively", func() {
		DescribeTable("asks for the Codesphere version and optional hash", func(initial files.CodespherePackageConfig, input string, expected files.CodespherePackageConfig) {
			Expect(manager.ApplyProfile("dev")).To(Succeed())
			cfg := manager.GetInstallConfig()
			cfg.Operations = &files.OperationsConfig{Codesphere: initial, Skip: []string{"ceph"}}
			inputPath := filepath.Join(GinkgoT().TempDir(), "stdin")
			Expect(os.WriteFile(inputPath, []byte(input), 0600)).To(Succeed())
			stdin, err := os.Open(inputPath)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })
			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(cfg.Operations.Codesphere).To(Equal(expected))
			Expect(cfg.Operations.Skip).To(Equal([]string{"ceph"}))
		},
			Entry("version with no hash", files.CodespherePackageConfig{}, "1.111.0\n\n", files.CodespherePackageConfig{Version: "1.111.0"}),
			Entry("branch with hash", files.CodespherePackageConfig{}, "master\nabc123\n", files.CodespherePackageConfig{Version: "master", Hash: "abc123"}),
			Entry("accept supplied defaults", files.CodespherePackageConfig{Version: "1.111.0", Hash: "abc123"}, "\n\n", files.CodespherePackageConfig{Version: "1.111.0", Hash: "abc123"}),
			Entry("new version clears previous hash default", files.CodespherePackageConfig{Version: "1.111.0", Hash: "abc123"}, "1.112.0\n\n", files.CodespherePackageConfig{Version: "1.112.0"}),
			Entry("leave optional selection empty", files.CodespherePackageConfig{}, "\n", files.CodespherePackageConfig{}),
		)
		It("asks for Rook storage without collecting classic database and Ceph host settings", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())
			config := manager.GetInstallConfig()
			config.Postgres = files.PostgresConfig{}
			config.Ceph = files.CephConfig{}
			input := "\nin-cluster\nrook-ceph\n^/dev/sdb$\n/var/lib/k0s/kubelet\nworkspace-rwx\nshared-rwo\ndb-rwo\nmetrics-rwo\n" +
				strings.Repeat("\n", 8) + "10.244.0.0/16\n10.96.0.0/12\n"
			inputPath := filepath.Join(GinkgoT().TempDir(), "stdin")
			Expect(os.WriteFile(inputPath, []byte(input), 0600)).To(Succeed())
			stdin, err := os.Open(inputPath)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(config.Deployment).To(Equal(&files.DeploymentConfig{
				Mode: files.DeploymentInCluster, Storage: files.DeploymentStorageConfig{
					Engine: files.StorageRookCeph, RookDevicePathFilter: "^/dev/sdb$", KubeletDir: "/var/lib/k0s/kubelet",
					WorkspaceStorageClass: "workspace-rwx", RWOStorageClass: "shared-rwo",
					PostgresStorageClass: "db-rwo", PrometheusStorageClass: "metrics-rwo",
				},
			}))
			Expect(config.Postgres.Mode).To(Equal(files.PostgresModeInCluster))
			Expect(config.Postgres.Primary).To(BeNil())
			Expect(config.Ceph.Hosts).To(BeEmpty())
			Expect(config.Kubernetes.ManagedByCodesphere).To(BeFalse())
			Expect(config.Kubernetes.PodCIDR).To(Equal("10.244.0.0/16"))
			Expect(config.Kubernetes.ServiceCIDR).To(Equal("10.96.0.0/12"))
			Expect(config.Kubernetes.NeedsKubeConfig).To(BeTrue())
		})
		It("offers external PostgreSQL for in-cluster deployments", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())
			manager.GetInstallConfig().Secrets.BaseDir = "/existing/secrets"

			input := "\nin-cluster\nexisting-csi\n" + strings.Repeat("\n", 11) + "external\npostgres.example.net\n"
			inputPath := filepath.Join(GinkgoT().TempDir(), "stdin")
			Expect(os.WriteFile(inputPath, []byte(input), 0600)).To(Succeed())
			stdin, err := os.Open(inputPath)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())

			Expect(manager.GetInstallConfig().Postgres.Mode).To(Equal("external"))
			Expect(manager.GetInstallConfig().Postgres.ServerAddress).To(Equal("postgres.example.net"))
			Expect(manager.GetInstallConfig().Secrets.BaseDir).To(Equal("/existing/secrets"))
		})
		It("uses the Portal API key for the default registry and separate credentials for an additional registry", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())

			input := "\nin-cluster\nexisting-csi\n" + strings.Repeat("\n", 9) +
				"portal-key\nyes\nbackup.example.net\nbackup\nbackup-user\nbackup-token\nno\n"
			inputPath := filepath.Join(GinkgoT().TempDir(), "stdin")
			Expect(os.WriteFile(inputPath, []byte(input), 0600)).To(Succeed())
			stdin, err := os.Open(inputPath)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			config := manager.GetInstallConfig()
			vault := manager.GetVault()

			Expect(config.Registry.Server).To(Equal(installer.CodesphereRegistryURL))
			Expect(config.Registry.ReplaceImagesInBom).To(BeTrue())
			Expect(vault.Password(files.SecretRegistryUsername)).To(Equal(installer.CodesphereRegistryUsername))
			Expect(vault.Password(files.SecretRegistryPassword)).To(Equal("portal-key"))
			Expect(config.AdditionalRegistries).To(Equal([]files.AdditionalRegistryConfig{
				{Name: "backup", Registry: "backup.example.net"},
			}))
			Expect(vault.Password(files.AdditionalRegistryUsernameSecret("backup"))).To(Equal("backup-user"))
			Expect(vault.Password(files.AdditionalRegistryPasswordSecret("backup"))).To(Equal("backup-token"))
		})

		It("rejects a missing primary registry credential", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())
			manager.SetVault(&files.InstallVault{})

			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(MatchError(ContainSubstring("a credential is required for the primary registry")))
		})

		It("asks for a registry username and password when using another main registry", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())

			input := "\nin-cluster\nexisting-csi\n" + strings.Repeat("\n", 8) +
				"mirror.example.net\nyes\nmirror-user\nmirror-token\nno\n"
			inputPath := filepath.Join(GinkgoT().TempDir(), "stdin")
			Expect(os.WriteFile(inputPath, []byte(input), 0600)).To(Succeed())
			stdin, err := os.Open(inputPath)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(manager.GetInstallConfig().Registry.Server).To(Equal("mirror.example.net"))
			Expect(manager.GetVault().Password(files.SecretRegistryUsername)).To(Equal("mirror-user"))
			Expect(manager.GetVault().Password(files.SecretRegistryPassword)).To(Equal("mirror-token"))
		})

		It("defaults the workspace base domain to a subdomain of the main domain", func() {
			Expect(manager.ApplyProfile("dev")).To(Succeed())
			config := manager.GetInstallConfig()
			config.Codesphere.Domain = "platform.example.net"

			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(config.Codesphere.WorkspaceHostingBaseDomain).To(Equal("ws.platform.example.net"))
		})

		It("should preserve existing MetalLB pools as prompt defaults", func() {
			err := manager.ApplyProfile(installer.ProfileDev)
			Expect(err).ToNot(HaveOccurred())

			config := manager.GetInstallConfig()
			config.Cluster.MetalLB = &files.MetalLBConfig{
				Enabled: true,
				Pools: []files.MetalLBPoolDef{
					{Name: "existing-pool", IPAddresses: []string{"10.0.0.1-10.0.0.5"}},
				},
			}

			// CollectInteractively uses an interactive prompter; point stdin at an
			// empty file so every prompt resolves to its default value.
			stdin, err := os.CreateTemp("", "stdin-*")
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; _ = os.Remove(stdin.Name()) })

			err = manager.CollectInteractively(context.Background())
			Expect(err).ToNot(HaveOccurred())

			config = manager.GetInstallConfig()
			Expect(config.Cluster.MetalLB).ToNot(BeNil())
			Expect(config.Cluster.MetalLB.Enabled).To(BeTrue())
			Expect(config.Cluster.MetalLB.Pools).To(HaveLen(1))
			Expect(config.Cluster.MetalLB.Pools[0].Name).To(Equal("existing-pool"))
			Expect(config.Cluster.MetalLB.Pools[0].IPAddresses).To(Equal([]string{"10.0.0.1-10.0.0.5"}))
		})

		It("should default the SSH workspace proxy service to a LoadBalancer", func() {
			Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())

			// An empty stdin resolves every prompt to its default value.
			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(manager.GetInstallConfig().Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{Type: "LoadBalancer"}))
		})

		It("should preserve an existing SSH workspace proxy load balancer IP as prompt default", func() {
			Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())
			// The node port only applies to NodePort services and is dropped for a LoadBalancer.
			manager.GetInstallConfig().Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
				Service: &files.SSHWorkspaceProxyServiceConfig{Type: "LoadBalancer", NodePort: 31022, LoadBalancerIP: "203.0.113.22"},
			}

			// An empty stdin resolves every prompt to its default value.
			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(manager.GetInstallConfig().Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{Type: "LoadBalancer", LoadBalancerIP: "203.0.113.22"}))
		})

		It("should preserve an existing SSH workspace proxy node port as prompt default", func() {
			Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())
			manager.GetInstallConfig().Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
				Service: &files.SSHWorkspaceProxyServiceConfig{Type: "NodePort", NodePort: 31022},
			}

			// An empty stdin resolves every prompt to its default value.
			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(manager.GetInstallConfig().Codesphere.SSHWorkspaceProxy.ServiceConfig()).To(Equal(&files.SSHWorkspaceProxyServiceConfig{Type: "NodePort", NodePort: 31022}))
		})

		It("should preserve the existing Codesphere public IP as prompt default", func() {
			Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())
			manager.GetInstallConfig().Codesphere.PublicIP = "203.0.113.10"

			// An empty stdin resolves every prompt to its default value.
			stdin, err := os.Open(os.DevNull)
			Expect(err).NotTo(HaveOccurred())

			oldStdin := os.Stdin
			os.Stdin = stdin

			DeferCleanup(func() { os.Stdin = oldStdin; Expect(stdin.Close()).To(Succeed()) })

			Expect(manager.CollectInteractively(context.Background())).To(Succeed())
			Expect(manager.GetInstallConfig().Codesphere.PublicIP).To(Equal("203.0.113.10"))
		})
	})

	Describe("Prompter", func() {
		var prompter prompt.Prompter

		Context("Non-interactive mode", func() {
			BeforeEach(func() {
				prompter = prompt.NewPrompter(context.Background(), false)
			})

			It("should return default string value", func() {
				result := prompter.String("Test", "default")
				Expect(result).To(Equal("default"))
			})

			It("should return default int value", func() {
				result := prompter.Int("Test", 42)
				Expect(result).To(Equal(42))
			})

			It("should return default bool value", func() {
				result := prompter.Bool("Test", true)
				Expect(result).To(BeTrue())

				result = prompter.Bool("Test", false)
				Expect(result).To(BeFalse())
			})

			It("should return default string slice value", func() {
				defaultVal := []string{"a", "b", "c"}
				result := prompter.StringSlice("Test", defaultVal)
				Expect(result).To(Equal(defaultVal))
			})

			It("should return default choice value", func() {
				result := prompter.Choice("Test", []string{"opt1", "opt2", "opt3"}, "opt2")
				Expect(result).To(Equal("opt2"))
			})

			It("should handle empty default values", func() {
				result := prompter.String("Test", "")
				Expect(result).To(Equal(""))
			})

			It("should handle zero default values", func() {
				result := prompter.Int("Test", 0)
				Expect(result).To(Equal(0))
			})

			It("should handle empty slice defaults", func() {
				result := prompter.StringSlice("Test", []string{})
				Expect(result).To(Equal([]string{}))
			})
		})
	})

	Describe("Configuration Fields After Collection", func() {
		It("should have common configuration properties", func() {
			err := manager.ApplyProfile("prod")
			Expect(err).ToNot(HaveOccurred())
			err = manager.CollectInteractively(context.Background())
			Expect(err).ToNot(HaveOccurred())

			config := manager.GetInstallConfig()

			// Datacenter
			Expect(config.Datacenter.ID).To(Equal(1))
			Expect(config.Datacenter.City).To(Equal("Karlsruhe"))
			Expect(config.Datacenter.CountryCode).To(Equal("DE"))

			// PostgreSQL
			Expect(config.Postgres.Mode).To(Equal("install"))
			Expect(config.Postgres.Primary).ToNot(BeNil())

			// Kubernetes
			Expect(config.Kubernetes.ManagedByCodesphere).To(BeTrue())
			Expect(config.Kubernetes.NeedsKubeConfig).To(BeFalse())

			// Ceph
			Expect(config.Ceph.Hosts[0].IsMaster).To(BeTrue())

			// Codesphere
			Expect(config.Codesphere.Plans.HostingPlans).To(HaveLen(3))
			Expect(config.Codesphere.Plans.WorkspacePlans).To(HaveLen(3))
		})
	})
})
