// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/testutil"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/prompt"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	inttesting "github.com/codesphere-cloud/oms/internal/util/testing"
)

var _ = Describe("Interactive profile usage", func() {
	Context("when using profile with interactive mode", func() {
		It("should use profile values as defaults", func() {
			icg := newPlainInstallConfigManager()

			// Apply dev profile first (like the command does)
			err := icg.ApplyProfile("dev")
			Expect(err).NotTo(HaveOccurred())

			config := icg.GetInstallConfig()

			// Verify that profile values are set correctly
			Expect(config.Datacenter.ID).To(Equal(1))
			Expect(config.Datacenter.Name).To(Equal("dev"))
			Expect(config.Datacenter.City).To(Equal("Karlsruhe"))
			Expect(config.Datacenter.CountryCode).To(Equal("DE"))

			// Postgres should be set to install mode with localhost
			Expect(config.Postgres.Mode).To(Equal("install"))
			Expect(config.Postgres.Primary).NotTo(BeNil())
			Expect(config.Postgres.Primary.IP).To(Equal("127.0.0.1"))
			Expect(config.Postgres.Primary.Hostname).To(Equal("localhost"))

			// Ceph should be configured for localhost
			Expect(config.Ceph.NodesSubnet).To(Equal("127.0.0.1/32"))
			Expect(config.Ceph.Hosts).To(HaveLen(1))
			Expect(config.Ceph.Hosts[0].Hostname).To(Equal("localhost"))
			Expect(config.Ceph.Hosts[0].IPAddress).To(Equal("127.0.0.1"))
			Expect(config.Ceph.Hosts[0].IsMaster).To(BeTrue())

			// Kubernetes should be managed and use localhost
			Expect(config.Kubernetes.ManagedByCodesphere).To(BeTrue())
			Expect(config.Kubernetes.APIServerHost).To(Equal("127.0.0.1"))
			Expect(config.Kubernetes.ControlPlanes).To(HaveLen(1))
			Expect(config.Kubernetes.ControlPlanes[0].IPAddress).To(Equal("127.0.0.1"))
			Expect(config.Kubernetes.Workers).To(HaveLen(1))
			Expect(config.Kubernetes.Workers[0].IPAddress).To(Equal("127.0.0.1"))

			// Codesphere domain should be set
			Expect(config.Codesphere.Domain).To(Equal("codesphere.local"))
			Expect(config.Codesphere.WorkspaceHostingBaseDomain).To(BeEmpty())
			Expect(config.Codesphere.CustomDomains.CNameBaseDomain).To(Equal("custom.local"))

			// Apply resource profile
			authService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["auth_service"])
			Expect(authService["requests"]).To(Equal(map[string]string{"cpu": "0", "memory": "0"}))
			Expect(authService["replicas"]).To(Equal(1))
			Expect(config.Cluster.Monitoring.Grafana.Enabled).To(BeFalse())
		})

		It("should allow non-interactive collection to use profile defaults", func() {
			icg := newPlainInstallConfigManager()

			// Apply dev profile
			err := icg.ApplyProfile("dev")
			Expect(err).NotTo(HaveOccurred())

			// In non-interactive mode, CollectInteractively would use defaults
			// We simulate this by checking that the prompter returns defaults
			// when interactive=false
			prompter := prompt.NewPrompter(context.Background(), false)

			// Test that prompter returns defaults when not interactive
			Expect(prompter.String("Test", "default-value")).To(Equal("default-value"))
			Expect(prompter.Int("Test", 42)).To(Equal(42))
			Expect(prompter.Bool("Test", true)).To(BeTrue())
			Expect(prompter.Choice("Test", []string{"a", "b"}, "a")).To(Equal("a"))
			Expect(prompter.StringSlice("Test", []string{"1", "2"})).To(Equal([]string{"1", "2"}))
		})

		It("should generate valid config files with profile", func() {
			configPath, vaultPath := newTempConfigVaultPair()

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					GlobalOptions: &util.GlobalOptions{},
					ConfigFile:    configPath,
					VaultFile:     vaultPath,
					Profile:       "dev",
					Interactive:   false, // Non-interactive to avoid stdin issues
				},
				FileWriter: intutil.NewFilesystemWriter(),
			}

			icg := newPlainInstallConfigManager()
			err := c.InitInstallConfig(context.Background(), icg)
			Expect(err).NotTo(HaveOccurred())

			// Verify files were created
			_, err = os.Stat(configPath)
			Expect(err).NotTo(HaveOccurred())

			_, err = os.Stat(vaultPath)
			Expect(err).NotTo(HaveOccurred())

			// Verify config content
			err = icg.LoadInstallConfigFromFile(configPath)
			Expect(err).NotTo(HaveOccurred())

			config := icg.GetInstallConfig()
			Expect(config.Datacenter.Name).To(Equal("dev"))
			Expect(config.Codesphere.Domain).To(Equal("codesphere.local"))
			Expect(config.Codesphere.WorkspaceHostingBaseDomain).To(Equal("ws.local"))
		})
	})

	Context("when using production profile", func() {
		It("should set production-specific defaults", func() {
			icg := newPlainInstallConfigManager()

			err := icg.ApplyProfile("production")
			Expect(err).NotTo(HaveOccurred())

			config := icg.GetInstallConfig()

			// Verify production-specific values
			Expect(config.Datacenter.Name).To(Equal("production"))
			Expect(config.Cluster.Monitoring.Loki.Enabled).To(BeTrue())
		})
	})

	It("keeps existing vault credentials when rerunning the wizard with blank answers", func() {
		configPath, vaultPath := newTempConfigVaultPair()
		seed := newPlainInstallConfigManager()
		seed.GetVault().SetSecret(files.SecretEntry{
			Name: files.SecretOpenBaoPassword, Fields: &files.SecretFields{Password: "saved-password"},
		})
		seed.GetVault().SetSecret(files.SecretEntry{Name: "custom", Fields: &files.SecretFields{Password: "keep"}})
		seed.GetVault().SetSecret(files.SecretEntry{Name: files.SecretSelfSignedCaKeyPem, File: &files.SecretFile{Content: "old"}})
		seed.GetVault().SetSecret(files.SecretEntry{Name: files.SecretCephSSHPrivateKey, File: &files.SecretFile{Content: "old"}})
		seed.GetVault().SetSecret(files.SecretEntry{Name: files.SecretPostgresPassword, Fields: &files.SecretFields{Password: "saved-db"}})
		Expect(seed.WriteVault(vaultPath, false)).To(Succeed())

		stdin, err := os.Open(os.DevNull)
		Expect(err).NotTo(HaveOccurred())

		originalStdin := os.Stdin
		os.Stdin = stdin

		DeferCleanup(func() {
			os.Stdin = originalStdin

			Expect(stdin.Close()).To(Succeed())
		})

		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			GlobalOptions: &util.GlobalOptions{}, Profile: "dev", Interactive: true,
			ConfigFile: configPath, VaultFile: vaultPath,
		}}
		Expect(command.InitInstallConfig(context.Background(), newPlainInstallConfigManager())).To(Succeed())

		reloaded := newPlainInstallConfigManager()
		Expect(reloaded.LoadVaultFromFile(vaultPath)).To(Succeed())
		Expect(reloaded.LoadInstallConfigFromFile(configPath)).To(Succeed())

		saved := reloaded.GetVault()
		config := reloaded.GetInstallConfig()

		Expect(saved.Password(files.SecretOpenBaoPassword)).To(Equal("saved-password"))
		Expect(saved.Password("custom")).To(Equal("keep"))
		Expect(saved.Password(files.SecretPostgresPassword)).To(Equal("saved-db"))
		Expect(secrets.ValidateCertKeyPair(config.Cluster.Certificates.CA.CertPem, saved.GetSecret(files.SecretSelfSignedCaKeyPem).File.Content)).To(Succeed())
		Expect(config.Ceph.CephAdmSSHKey.PublicKey).NotTo(BeEmpty())
		Expect(saved.GetSecret(files.SecretCephSSHPrivateKey).File.Content).NotTo(Equal("old"))
		Expect(config.Postgres.Primary).NotTo(BeNil())
		Expect(secrets.ValidateCertKeyPair(config.Postgres.CACertPem, saved.GetSecret(files.SecretPostgresCaKeyPem).File.Content)).To(Succeed())
		Expect(secrets.ValidateCertKeyPair(config.Postgres.Primary.SSLConfig.ServerCertPem, saved.GetSecret(files.SecretPostgresPrimaryServerKeyPem).File.Content)).To(Succeed())
	})

	It("stops before prompting when the existing vault cannot be loaded", func() {
		manager := installer.NewMockInstallConfigManager(GinkgoT())
		manager.EXPECT().ApplyProfile("dev").Return(nil)
		manager.EXPECT().LoadVaultFromFileOrCreate("vault.yaml").Return(os.ErrPermission)

		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{Profile: "dev", Interactive: true, VaultFile: "vault.yaml"}}

		Expect(command.InitInstallConfig(context.Background(), manager)).To(MatchError(os.ErrPermission))
	})

	Context("when interactive mode has validation warnings", func() {
		It("should generate config files despite validation errors", func() {
			mockIcg := installer.NewMockInstallConfigManager(GinkgoT())
			config := &files.RootConfig{Registry: &files.RegistryConfig{Server: "mirror.example.com/team"}}

			mockIcg.EXPECT().ApplyProfile("dev").Return(nil)
			mockIcg.EXPECT().LoadVaultFromFileOrCreate("vault.yaml").Return(nil)
			mockIcg.EXPECT().GetVault().Return(&files.InstallVault{})
			mockIcg.EXPECT().CollectInteractively(context.Background()).Return(nil)
			mockIcg.EXPECT().GetInstallConfig().Return(config)
			mockIcg.EXPECT().ValidateInstallConfig().Return([]string{"configuration validation failed"})
			mockIcg.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
			mockIcg.EXPECT().WriteInstallConfig("config.yaml", false).Return(nil)
			mockIcg.EXPECT().WriteVault("vault.yaml", false).Return(nil)

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					GlobalOptions: &util.GlobalOptions{},
					ConfigFile:    "config.yaml",
					VaultFile:     "vault.yaml",
					Profile:       "dev",
					Interactive:   true,
				},
				FileWriter: intutil.NewFilesystemWriter(),
			}

			err := c.InitInstallConfig(context.Background(), mockIcg)
			Expect(err).NotTo(HaveOccurred())
			Expect(config.PcApps).To(HaveKeyWithValue("chartsRegistry", "mirror.example.com/team/codesphere-cloud/charts"))
		})

		It("should still fail in non-interactive mode with validation errors", func() {
			configPath, vaultPath := newTempConfigVaultPair()

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					GlobalOptions:        &util.GlobalOptions{},
					ConfigFile:           configPath,
					VaultFile:            vaultPath,
					Profile:              "dev",
					Interactive:          false,
					CodesphereOpenBaoURI: "not-a-valid-url",
				},
				FileWriter: intutil.NewFilesystemWriter(),
			}

			icg := newPlainInstallConfigManager()

			err := c.InitInstallConfig(context.Background(), icg)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("configuration validation failed"))
		})
	})
})

var _ = Describe("Non-interactive install-config generation", func() {
	DescribeTable("generates and validates the config for each profile",
		func(profile string) {
			configPath, vaultPath := newTempConfigVaultPair()

			c := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					GlobalOptions: &util.GlobalOptions{},
					ConfigFile:    configPath,
					VaultFile:     vaultPath,
					Profile:       profile,
					Interactive:   false,
				},
				FileWriter: intutil.NewFilesystemWriter(),
			}

			icg := newPlainInstallConfigManager()
			err := c.InitInstallConfig(context.Background(), icg)
			Expect(err).NotTo(HaveOccurred())

			// Both files must have been written.
			_, err = os.Stat(configPath)
			Expect(err).NotTo(HaveOccurred())
			_, err = os.Stat(vaultPath)
			Expect(err).NotTo(HaveOccurred())

			// The generated config must round-trip through the full load path and validate.
			err = icg.LoadInstallConfigFromFile(configPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(icg.ValidateInstallConfig()).To(BeEmpty())

			// The --validate CLI path must pass. The vault is skipped because the freshly
			// generated vault is plaintext and LoadVaultFromFile requires SOPS encryption.
			validateCmd := &InitInstallConfigCmd{
				Opts: &InitInstallConfigOpts{
					GlobalOptions: &util.GlobalOptions{},
					ConfigFile:    configPath,
					VaultFile:     "",
					ValidateOnly:  true,
				},
				FileWriter: intutil.NewFilesystemWriter(),
			}
			validateIcg := newPlainInstallConfigManager()
			Expect(validateCmd.validateOnly(validateIcg)).To(Succeed())
		},
		Entry("dev profile", "dev"),
		Entry("minimal profile", "minimal"),
		Entry("production profile", "production"),
	)
})

// newTempConfigVaultPair returns paths to fresh config/vault files inside an
// auto-cleaned temp directory.
func newTempConfigVaultPair() (configPath, vaultPath string) {
	dir := GinkgoT().TempDir()
	return filepath.Join(dir, "config.yaml"), filepath.Join(dir, "prod.vault.yaml")
}

var _ = Describe("Install-config vault encryption", func() {
	buildCmd := func(vaultType string) *InitInstallConfigCmd {
		configPath, vaultPath := newTempConfigVaultPair()

		return &InitInstallConfigCmd{
			Opts: &InitInstallConfigOpts{
				GlobalOptions: &util.GlobalOptions{},
				ConfigFile:    configPath,
				VaultFile:     vaultPath,
				VaultType:     vaultType,
				Profile:       "dev",
				Interactive:   false,
			},
			FileWriter: intutil.NewFilesystemWriter(),
		}
	}

	Context("without an age key", func() {
		BeforeEach(func() {
			GinkgoT().Setenv("SOPS_AGE_KEY", "")
			GinkgoT().Setenv("SOPS_AGE_KEY_FILE", "")
		})

		It("generates an age key and encrypts the vault with it", func() {
			if !testutil.SopsAndAgeAvailable() {
				Skip("sops and age-keygen not available")
			}

			c := buildCmd("sops")

			Expect(c.RunE(commandWithContext(), nil)).To(Succeed())
			Expect(c.Opts.VaultType).To(Equal("sops"))
			Expect(c.generatedAgeKey).To(HavePrefix("AGE-SECRET-KEY-"))
			Expect(c.generatedAgeRecipient).To(HavePrefix("age1"))
			Expect(os.Getenv("SOPS_AGE_KEY")).To(Equal(c.generatedAgeKey))

			vaultContent, err := os.ReadFile(c.Opts.VaultFile)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(vaultContent)).To(ContainSubstring("ENC["))
			Expect(string(vaultContent)).To(ContainSubstring(c.generatedAgeRecipient))

			ageKeyPath := filepath.Join(GinkgoT().TempDir(), "age_key.txt")
			Expect(os.WriteFile(ageKeyPath, []byte(c.generatedAgeKey+"\n"), 0600)).To(Succeed())

			manager, err := installer.NewInstallConfigManager("sops", ageKeyPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(manager.LoadVaultFromFile(c.Opts.VaultFile)).To(Succeed())
			Expect(manager.ValidateVault()).To(BeEmpty())
		})

		It("writes a plain vault only when requested explicitly", func() {
			c := buildCmd("plain")

			Expect(c.RunE(commandWithContext(), nil)).To(Succeed())
			Expect(c.Opts.VaultType).To(Equal("plain"))
			Expect(c.generatedAgeKey).To(BeEmpty())

			vaultContent, err := os.ReadFile(c.Opts.VaultFile)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(vaultContent)).NotTo(ContainSubstring("ENC["))
		})

		It("rejects an unsupported vault type", func() {
			c := buildCmd("auto")

			Expect(c.RunE(commandWithContext(), nil)).To(MatchError(ContainSubstring("unsupported vault type")))
		})

		It("fails validation with a hint to pass an age key or use a plain vault", func() {
			c := buildCmd("sops")
			c.Opts.ValidateOnly = true

			err := c.RunE(commandWithContext(), nil)
			Expect(err).To(MatchError(ContainSubstring("requires an age key")))
			Expect(err.Error()).To(ContainSubstring("--age-key"))
			Expect(err.Error()).To(ContainSubstring("--vault-type plain"))
			Expect(c.generatedAgeKey).To(BeEmpty())
		})

		It("refuses to replace an existing encrypted vault", func() {
			c := buildCmd("sops")
			encryptedVault := "sops:\n    age:\n        - recipient: age1test\n" +
				"secrets:\n    - name: registryPassword\n      fields:\n        password: keep-me\n"
			Expect(os.WriteFile(c.Opts.VaultFile, []byte(encryptedVault), 0600)).To(Succeed())

			err := c.RunE(commandWithContext(), nil)
			Expect(err).To(MatchError(ContainSubstring("already SOPS-encrypted")))
			Expect(err.Error()).To(ContainSubstring("--age-key"))

			vaultContent, readErr := os.ReadFile(c.Opts.VaultFile)
			Expect(readErr).NotTo(HaveOccurred())
			Expect(string(vaultContent)).To(Equal(encryptedVault))

			_, statErr := os.Stat(c.Opts.ConfigFile)
			Expect(statErr).To(MatchError(ContainSubstring("no such file")))
		})
	})

	Context("with an age key", func() {
		It("encrypts the vault with SOPS", func() {
			if !testutil.SopsAndAgeAvailable() {
				Skip("sops and age-keygen not available")
			}

			ageKeyPath := filepath.Join(GinkgoT().TempDir(), "age_key.txt")
			Expect(exec.Command("age-keygen", "-o", ageKeyPath).Run()).To(Succeed())
			GinkgoT().Setenv("SOPS_AGE_KEY", "")
			GinkgoT().Setenv("SOPS_AGE_KEY_FILE", ageKeyPath)

			c := buildCmd("sops")

			Expect(c.RunE(commandWithContext(), nil)).To(Succeed())
			Expect(c.Opts.VaultType).To(Equal("sops"))

			vaultContent, err := os.ReadFile(c.Opts.VaultFile)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(vaultContent)).To(ContainSubstring("ENC["))

			manager, err := installer.NewInstallConfigManager("sops", ageKeyPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(manager.LoadVaultFromFile(c.Opts.VaultFile)).To(Succeed())
			Expect(manager.ValidateVault()).To(BeEmpty())
		})
	})
})

var _ = Describe("Non-interactive Kubernetes CIDR flags", func() {
	// buildCmd returns a command wired to a real cobra.Command registering the
	// k8s flags (mirroring AddInitInstallConfigCmd), so Flags().Changed works.
	buildCmd := func(opts *InitInstallConfigOpts) *InitInstallConfigCmd {
		cmd := &cobra.Command{Use: "install-config"}
		cmd.Flags().BoolVar(&opts.KubernetesManagedByCodesphere, "k8s-managed", true, "Use Codesphere-managed Kubernetes")
		cmd.Flags().StringVar(&opts.KubernetesPodCIDR, "k8s-pod-cidr", "", "Pod CIDR (required when --k8s-managed=false)")
		cmd.Flags().StringVar(&opts.KubernetesServiceCIDR, "k8s-service-cidr", "", "Service CIDR (required when --k8s-managed=false)")

		return &InitInstallConfigCmd{cmd: cmd, Opts: opts}
	}

	It("applies --k8s-managed=false with both CIDRs", func() {
		c := buildCmd(&InitInstallConfigOpts{GlobalOptions: &util.GlobalOptions{}})
		Expect(c.cmd.Flags().Set("k8s-managed", "false")).To(Succeed())
		Expect(c.cmd.Flags().Set("k8s-pod-cidr", "10.200.0.0/16")).To(Succeed())
		Expect(c.cmd.Flags().Set("k8s-service-cidr", "10.100.0.0/16")).To(Succeed())

		root := files.NewRootConfig()
		config := &root
		c.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Kubernetes.ManagedByCodesphere).To(BeFalse())
		Expect(config.Kubernetes.PodCIDR).To(Equal("10.200.0.0/16"))
		Expect(config.Kubernetes.ServiceCIDR).To(Equal("10.100.0.0/16"))
	})

	It("does not override managed Kubernetes when --k8s-managed is not set", func() {
		c := buildCmd(&InitInstallConfigOpts{GlobalOptions: &util.GlobalOptions{}})

		// The flag is not passed, so its default (true) must not overwrite an
		// existing value on the config, e.g. one loaded from disk.
		root := files.NewRootConfig()
		config := &root
		config.Kubernetes.ManagedByCodesphere = false

		c.updateConfigFromOpts(config, &files.InstallVault{})

		Expect(config.Kubernetes.ManagedByCodesphere).To(BeFalse())
		Expect(config.Kubernetes.PodCIDR).To(BeEmpty())
		Expect(config.Kubernetes.ServiceCIDR).To(BeEmpty())
	})

	It("fails when --k8s-managed=false and the pod CIDR is missing", func() {
		configPath, vaultPath := newTempConfigVaultPair()
		opts := &InitInstallConfigOpts{
			GlobalOptions: &util.GlobalOptions{},
			ConfigFile:    configPath,
			VaultFile:     vaultPath,
			Profile:       "dev",
			Interactive:   false,
		}
		c := buildCmd(opts)
		Expect(c.cmd.Flags().Set("k8s-managed", "false")).To(Succeed())

		icg := newPlainInstallConfigManager()
		err := c.InitInstallConfig(context.Background(), icg)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("pod CIDR is required"))
	})
})

var _ = Describe("init install-config package selection", func() {
	DescribeTable("writes version and optional hash in either input mode", func(interactive bool, hash string, override bool) {
		cfg := files.NewRootConfig()
		cfg.Operations = &files.OperationsConfig{Skip: []string{"ceph"}}
		manager := installer.NewMockInstallConfigManager(GinkgoT())
		manager.EXPECT().ApplyProfile("minimal").Return(nil)
		manager.EXPECT().GetInstallConfig().Return(&cfg)

		expected := files.CodespherePackageConfig{Version: "1.111.0", Hash: hash}
		if override {
			expected = files.CodespherePackageConfig{Version: "master", Hash: "otherhash"}
		}

		if interactive {
			manager.EXPECT().LoadVaultFromFileOrCreate("vault.yaml").Return(nil)
			manager.EXPECT().GetVault().Return(&files.InstallVault{})
			manager.EXPECT().CollectInteractively(context.Background()).Run(func(context.Context) {
				Expect(cfg.Operations.Codesphere).To(Equal(files.CodespherePackageConfig{Version: "1.111.0", Hash: hash}))

				if override {
					cfg.SetCodespherePackage(expected.Version, expected.Hash)
				}
			}).Return(nil)
		} else {
			manager.EXPECT().GetVault().Return(&files.InstallVault{})
		}

		manager.EXPECT().ValidateInstallConfig().Return(nil)
		manager.EXPECT().GenerateSecrets(secrets.DefaultSSHKeyType).Return(nil)
		manager.EXPECT().WriteInstallConfig("config.yaml", false).Run(func(_ string, _ bool) {
			Expect(cfg.Operations.Codesphere).To(Equal(expected))
			Expect(cfg.Operations.Skip).To(Equal([]string{"ceph"}))
		}).Return(nil)
		manager.EXPECT().WriteVault("vault.yaml", false).Return(nil)

		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			GlobalOptions: &util.GlobalOptions{}, Profile: "minimal", Interactive: interactive,
			ConfigFile: "config.yaml", VaultFile: "vault.yaml", VaultType: "plain", CodesphereVersion: "1.111.0", CodesphereHash: hash,
		}}
		Expect(command.InitInstallConfig(context.Background(), manager)).To(Succeed())
	},
		Entry("noninteractive version only", false, "", false),
		Entry("noninteractive pinned build", false, "abc123", false),
		Entry("interactive pinned build", true, "abc123", false),
		Entry("interactive answers override flag defaults", true, "abc123", true),
	)
	It("rejects an unsupported SSH key type before generating files", func() {
		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{SSHKeyType: "dsa"}}
		Expect(command.InitInstallConfig(context.Background(), installer.NewMockInstallConfigManager(GinkgoT()))).
			To(MatchError(ContainSubstring(`invalid --ssh-key-type: unsupported SSH key type "dsa"`)))
	})
	It("generates secrets with the requested SSH key type", func() {
		manager := installer.NewMockInstallConfigManager(GinkgoT())
		cfg := &files.RootConfig{}

		manager.EXPECT().ApplyProfile("dev").Return(nil)
		manager.EXPECT().LoadVaultFromFileOrCreate("vault.yaml").Return(nil)
		manager.EXPECT().GetVault().Return(&files.InstallVault{})
		manager.EXPECT().CollectInteractively(context.Background()).Return(nil)
		manager.EXPECT().GetInstallConfig().Return(cfg)
		manager.EXPECT().ValidateInstallConfig().Return(nil)
		manager.EXPECT().GenerateSecrets(secrets.SSHKeyTypeRSA).Return(nil)
		manager.EXPECT().WriteInstallConfig("config.yaml", false).Return(nil)
		manager.EXPECT().WriteVault("vault.yaml", false).Return(nil)

		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			GlobalOptions: &util.GlobalOptions{}, Profile: "dev", Interactive: true,
			ConfigFile: "config.yaml", VaultFile: "vault.yaml", SSHKeyType: "rsa",
		}}
		Expect(command.InitInstallConfig(context.Background(), manager)).To(Succeed())
	})
	It("rejects a hash without a version before generating files", func() {
		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{CodesphereHash: "abc123"}}
		Expect(command.InitInstallConfig(context.Background(), installer.NewMockInstallConfigManager(GinkgoT()))).To(MatchError("--codesphere-hash requires --codesphere-version"))
	})
	It("registers optional install version and hash flags", func() {
		parent := &cobra.Command{Use: "init"}
		AddInitInstallConfigCmd(parent, &util.GlobalOptions{})
		child, _, err := parent.Find([]string{"install-config"})
		Expect(err).NotTo(HaveOccurred())

		child.RunE = func(cmd *cobra.Command, _ []string) error {
			Expect(cmd.Flags().GetString("codesphere-version")).To(Equal("1.111.0"))
			Expect(cmd.Flags().GetString("codesphere-hash")).To(Equal("abc123"))

			return nil
		}

		parent.SetArgs([]string{"install-config", "-c", "config.yaml", "--vault", "vault.yaml", "--codesphere-version", "1.111.0", "--codesphere-hash", "abc123"})
		Expect(parent.Execute()).To(Succeed())
	})
})

var _ = Describe("init install-config deployment options", func() {
	It("generates storage settings and external PostgreSQL with explicit in-cluster mode", func() {
		configPath, vaultPath := newTempConfigVaultPair()
		parent := &cobra.Command{Use: "init"}
		AddInitInstallConfigCmd(parent, &util.GlobalOptions{})
		parent.SetArgs([]string{
			"install-config", "--interactive=false", "--profile=dev", "--vault-type=plain",
			"--config", configPath, "--vault", vaultPath, "--public-ip=203.0.113.20",
			"--deployment-mode=in-cluster", "--storage-engine=local", "--storage-local-path=/mnt/codesphere",
			"--workspace-storage-class=workspace-rwx", "--rwo-storage-class=general-rwo",
			"--postgres-storage-class=database-rwo", "--prometheus-storage-class=metrics-rwo",
			"--storage-kubelet-dir=/var/lib/k0s/kubelet",
			"--postgres-mode=external", "--postgres-server=postgres.example.net",
			"--k8s-pod-cidr=10.244.0.0/16", "--k8s-service-cidr=10.96.0.0/12",
		})

		Expect(parent.Execute()).To(Succeed())

		manager := newPlainInstallConfigManager()
		Expect(manager.LoadInstallConfigFromFile(configPath)).To(Succeed())
		config := manager.GetInstallConfig()
		Expect(config.Deployment).To(Equal(&files.DeploymentConfig{
			Mode: files.DeploymentInCluster,
			Storage: files.DeploymentStorageConfig{
				Engine: files.StorageLocal, LocalPath: "/mnt/codesphere", KubeletDir: "/var/lib/k0s/kubelet",
				WorkspaceStorageClass: "workspace-rwx", RWOStorageClass: "general-rwo",
				PostgresStorageClass: "database-rwo", PrometheusStorageClass: "metrics-rwo",
			},
		}))
		Expect(config.Ceph.Hosts).To(BeEmpty())
		Expect(config.Postgres.Mode).To(Equal("external"))
		Expect(config.Postgres.ServerAddress).To(Equal("postgres.example.net"))
		Expect(config.Postgres.Primary).To(BeNil())
		Expect(config.Kubernetes.ManagedByCodesphere).To(BeFalse())
	})

	It("rejects storage flags without an explicit deployment mode before writing files", func() {
		configPath, vaultPath := newTempConfigVaultPair()
		parent := &cobra.Command{Use: "init"}
		AddInitInstallConfigCmd(parent, &util.GlobalOptions{})
		parent.SetArgs([]string{
			"install-config", "--interactive=false", "--vault-type=plain",
			"--config", configPath, "--vault", vaultPath, "--storage-engine=local",
		})

		Expect(parent.Execute()).To(MatchError("deployment storage options require --deployment-mode in-cluster"))
		Expect(configPath).NotTo(BeAnExistingFile())
		Expect(vaultPath).NotTo(BeAnExistingFile())
	})

	It("rejects an in-cluster Rook config without an OSD filter before generating files", func() {
		command := InitInstallConfigCmd{Opts: &InitInstallConfigOpts{
			GlobalOptions: &util.GlobalOptions{}, Profile: "dev",
			Deployment: files.DeploymentConfig{
				Mode: files.DeploymentInCluster, Storage: files.DeploymentStorageConfig{Engine: files.StorageRookCeph},
			},
		}}

		Expect(command.InitInstallConfig(context.Background(), newPlainInstallConfigManager())).
			To(MatchError(ContainSubstring("deployment.storage.rookDevicePathFilter is required for rook-ceph")))
	})
})

// commandWithContext returns a command carrying a background context, as cobra provides one to RunE.
func commandWithContext() *cobra.Command {
	command := &cobra.Command{}
	command.SetContext(context.Background())

	return command
}
