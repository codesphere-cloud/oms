// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere_test

import (
	"context"
	"os"
	"runtime"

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

		It("calls GetOmsWorkdir and fails on non-linux platform", func() {
			c.Opts.Package = "test-package.tar.gz"
			// Without the codesphere step the install needs no vault.
			c.Opts.SkipSteps = []string{"codesphere"}

			tempConfigFile, err := os.CreateTemp("", "test-config.yaml")
			Expect(err).To(BeNil())

			defer func() { _ = os.Remove(tempConfigFile.Name()) }()

			_, err = tempConfigFile.WriteString("codesphere:\n  deployConfig:\n    images: {}\n")
			Expect(err).To(BeNil())

			_ = tempConfigFile.Close()

			c.Opts.Configs = []string{tempConfigFile.Name()}

			mockEnv.EXPECT().GetOmsWorkdir().Return("/test/workdir")

			err = c.Run(context.Background())

			Expect(err).To(HaveOccurred())

			if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
				// Should fail with platform error on non-Linux platform
				Expect(err.Error()).To(ContainSubstring("codesphere installation is only supported on Linux amd64"))
			} else {
				// On Linux amd64, it should fail on package extraction since the package doesn't exist
				Expect(err.Error()).To(ContainSubstring("failed to extract package to workdir"))
			}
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
