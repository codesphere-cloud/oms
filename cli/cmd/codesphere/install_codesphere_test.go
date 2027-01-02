// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/codesphere"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
)

var _ = Describe("InstallCodesphereCmd", func() {
	var (
		c          codesphere.InstallCodesphereCmd
		opts       *codesphere.InstallCodesphereOpts
		globalOpts *util.GlobalOptions
		mockEnv    *env.MockEnv
	)

	BeforeEach(func() {
		mockEnv = env.NewMockEnv(GinkgoT())
		globalOpts = &util.GlobalOptions{}
		opts = &codesphere.InstallCodesphereOpts{
			GlobalOptions:   globalOpts,
			Package:         "codesphere-v1.66.0-installer-lite.tar.gz",
			Force:           false,
			VaultType:       "sops",
			PrivKey:         "age-key.txt",
			VaultSecretName: "cs-vault",
		}
		c = codesphere.InstallCodesphereCmd{
			Opts: opts,
			Env:  mockEnv,
		}
	})

	AfterEach(func() {
		mockEnv.AssertExpectations(GinkgoT())
	})

	Context("Run method", func() {
		It("requires a phase subcommand for local components", func() {
			c.Opts.LocalComponents = true
			err := c.Run(context.Background())
			Expect(err).To(MatchError("--local-components requires install codesphere dependencies or install codesphere platform"))
		})

		It("vault that cannot be loaded -> fails the registry check before any phase", func() {
			c.Opts.Package = "test-package.tar.gz"

			tempConfigFile, err := os.CreateTemp("", "test-config.yaml")
			Expect(err).To(BeNil())

			defer func() { _ = os.Remove(tempConfigFile.Name()) }()

			_, err = tempConfigFile.WriteString("codesphere:\n  deployConfig:\n    images: {}\n")
			Expect(err).To(BeNil())

			_ = tempConfigFile.Close()

			c.Opts.Configs = []string{tempConfigFile.Name()}

			err = c.Run(context.Background())

			Expect(err).To(MatchError(ContainSubstring("failed to load the vault to check the registry")))
		})
	})
})

var _ = Describe("AddInstallCodesphereCmd", func() {
	var (
		parentCmd  *cobra.Command
		globalOpts *util.GlobalOptions
	)

	BeforeEach(func() {
		parentCmd = &cobra.Command{Use: "install"}
		globalOpts = &util.GlobalOptions{}
	})

	It("adds the codesphere command with correct properties and flags", func() {
		codesphere.AddInstallCmd(parentCmd, globalOpts)

		var codesphereCmd *cobra.Command

		for _, c := range parentCmd.Commands() {
			if c.Use == "codesphere" {
				codesphereCmd = c
				break
			}
		}

		Expect(codesphereCmd).NotTo(BeNil())
		Expect(codesphereCmd.Use).To(Equal("codesphere"))
		Expect(codesphereCmd.Short).To(Equal("Install a Codesphere instance"))
		Expect(codesphereCmd.Long).To(ContainSubstring("Uses the private-cloud-installer.js script included in the package to perform the installation."))
		Expect(codesphereCmd.RunE).NotTo(BeNil())

		// Check flags (registered as PersistentFlags so subcommands inherit them)
		packageFlag := codesphereCmd.PersistentFlags().Lookup("package")
		Expect(packageFlag).NotTo(BeNil())
		Expect(packageFlag.Shorthand).To(Equal("p"))

		forceFlag := codesphereCmd.PersistentFlags().Lookup("force")
		Expect(forceFlag).NotTo(BeNil())
		Expect(forceFlag.Shorthand).To(Equal("f"))
		Expect(forceFlag.DefValue).To(Equal("false"))

		configFlag := codesphereCmd.PersistentFlags().Lookup("config")
		Expect(configFlag).NotTo(BeNil())
		Expect(configFlag.Shorthand).To(Equal("c"))

		privKeyFlag := codesphereCmd.PersistentFlags().Lookup("priv-key")
		Expect(privKeyFlag).NotTo(BeNil())
		Expect(privKeyFlag.Shorthand).To(Equal("k"))

		vaultFlag := codesphereCmd.PersistentFlags().Lookup("vault")
		Expect(vaultFlag).NotTo(BeNil())
		Expect(vaultFlag.DefValue).To(Equal(""))
		Expect(codesphereCmd.PersistentFlags().Lookup("vault-type")).To(BeNil())

		skipStepFlag := codesphereCmd.PersistentFlags().Lookup("skip-steps")
		Expect(skipStepFlag).NotTo(BeNil())
		Expect(skipStepFlag.Shorthand).To(Equal("s"))

		directConnection, err := codesphereCmd.PersistentFlags().GetBool("direct-connection")
		Expect(err).NotTo(HaveOccurred())
		Expect(directConnection).To(BeTrue())
		Expect(codesphereCmd.PersistentFlags().Lookup("local-components")).NotTo(BeNil())
		Expect(codesphereCmd.PersistentFlags().Lookup("local-config-dir")).NotTo(BeNil())

		for _, subcommand := range codesphereCmd.Commands() {
			if subcommand.Name() == "dependencies" || subcommand.Name() == "platform" {
				Expect(subcommand.InheritedFlags().Lookup("local-components")).NotTo(BeNil())
			}
		}

		vaultSecretNameFlag := codesphereCmd.PersistentFlags().Lookup("vault-secret-name")
		Expect(vaultSecretNameFlag).NotTo(BeNil())
		Expect(vaultSecretNameFlag.DefValue).To(Equal("cs-vault"))
	})

	It("allows a phase command to disable direct connections explicitly", func() {
		codesphere.AddInstallCmd(parentCmd, globalOpts)
		platformCmd, args, err := parentCmd.Find([]string{"codesphere", "platform", "--direct-connection=false"})
		Expect(err).NotTo(HaveOccurred())
		Expect(platformCmd.Name()).To(Equal("platform"))
		Expect(platformCmd.ParseFlags(args)).To(Succeed())

		directConnection, err := platformCmd.Flags().GetBool("direct-connection")
		Expect(err).NotTo(HaveOccurred())
		Expect(directConnection).To(BeFalse())
	})
})

var _ = Describe("install codesphere phase commands", func() {
	var (
		opts    *codesphere.InstallCodesphereOpts
		mockEnv *env.MockEnv
	)

	BeforeEach(func() {
		mockEnv = env.NewMockEnv(GinkgoT())
		configPath := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(configPath, []byte("codesphere:\n  deployConfig:\n    images: {}\n"), 0o600)).To(Succeed())
		opts = &codesphere.InstallCodesphereOpts{
			GlobalOptions:   &util.GlobalOptions{},
			Package:         "test-package.tar.gz",
			Configs:         []string{configPath},
			VaultType:       "sops",
			PrivKey:         "age-key.txt",
			VaultSecretName: "cs-vault",
		}
	})

	AfterEach(func() {
		mockEnv.AssertExpectations(GinkgoT())
	})

	It("infra, vault that cannot be loaded -> fails the registry check before the phase", func() {
		c := codesphere.InstallCodesphereInfraCmd{Opts: opts, Env: mockEnv}
		Expect(c.Run(context.Background())).To(MatchError(ContainSubstring("failed to load the vault to check the registry")))
	})

	It("dependencies, vault that cannot be loaded -> fails the registry check before the phase", func() {
		c := codesphere.InstallCodesphereDepenciesCmd{Opts: opts, Env: mockEnv}
		Expect(c.Run(context.Background())).To(MatchError(ContainSubstring("failed to load the vault to check the registry")))
	})

	It("platform, vault that cannot be loaded -> fails the registry check before the phase", func() {
		c := codesphere.InstallCodespherePlatformCmd{Opts: opts, Env: mockEnv}
		Expect(c.Run(context.Background())).To(MatchError(ContainSubstring("failed to load the vault to check the registry")))
	})
})
