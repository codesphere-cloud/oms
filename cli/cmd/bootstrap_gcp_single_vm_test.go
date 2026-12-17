// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"

	"github.com/codesphere-cloud/oms/internal/bootstrap/gcp"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("Single VM bootstrap command", func() {
	It("registers single-node installation options", func() {
		root := GetRootCmd()
		command, _, err := root.Find([]string{"beta", "bootstrap-gcp", "single-node"})
		Expect(err).NotTo(HaveOccurred())
		Expect(command.Flags().Lookup("single-vm")).To(BeNil())
		Expect(command.Flags().Lookup("install-local")).NotTo(BeNil())
		Expect(command.Flags().Lookup("install-version")).NotTo(BeNil())
		Expect(command.Flags().Lookup("machine-type").DefValue).To(BeEmpty())
		Expect(command.Flags().Lookup("os").DefValue).To(BeEmpty())
		Expect(command.Flags().Lookup("ceph-os")).To(BeNil())
		Expect(command.Flags().Lookup("k0s-os")).To(BeNil())
		Expect(command.Flags().Lookup("spot-vms").DefValue).To(Equal("false"))
		Expect(command.Flags().Lookup("storage-engine").DefValue).To(Equal("rook-ceph"))
		Expect(command.Flags().Lookup("install-config-template")).NotTo(BeNil())
		Expect(command.Flags().Lookup("config")).NotTo(BeNil())
		Expect(command.Flags().Lookup("vault")).NotTo(BeNil())
		Expect(command.Flags().Lookup("priv-key")).NotTo(BeNil())
		Expect(command.Flags().Lookup("root-disk-size").DefValue).To(Equal("50"))

		beta, _, err := root.Find([]string{"beta"})
		Expect(err).NotTo(HaveOccurred())
		Expect(beta.Commands()).NotTo(ContainElement(HaveField("Use", "bootstrap-gcp-single-vm")))
	})

	It("validates single-node credentials before creating clients", func() {
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "portal-api-key")

		command, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-gcp", "single-node"})
		Expect(err).NotTo(HaveOccurred())
		Expect(command.RunE(command, nil)).To(MatchError(ContainSubstring("--registry-user is required for single-node")))
	})

	It("keeps the Ceph disk filter internal", func() {
		command, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-gcp", "single-node"})
		Expect(err).NotTo(HaveOccurred())
		Expect(command.Flags().Lookup("ceph-device-filter")).To(BeNil())
	})

	It("keeps cleanup and restart under the shared command", func() {
		cleanup, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-gcp", "cleanup"})
		Expect(err).NotTo(HaveOccurred())
		Expect(cleanup.Name()).To(Equal("cleanup"))

		restart, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-gcp", "restart-vms"})
		Expect(err).NotTo(HaveOccurred())
		Expect(restart.Name()).To(Equal("restart-vms"))
	})

	It("supplies VM-specific settings through the local install config", func() {
		local, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-local"})
		Expect(err).NotTo(HaveOccurred())
		Expect(local.Flags().Lookup("workspace-hosting-base-domain")).To(BeNil())
		Expect(local.Flags().Lookup("public-ip")).To(BeNil())
		Expect(local.Flags().Lookup("gateway-ip")).To(BeNil())
		Expect(local.Flags().Lookup("public-gateway-ip")).To(BeNil())
		Expect(local.Flags().Lookup("ssh-proxy-ip")).To(BeNil())
	})

	It("accepts Rook Ceph storage", func() {
		Expect(validateLocalStorageEngine("rook-ceph")).To(Succeed())
	})

	It("accepts local storage", func() {
		Expect(validateLocalStorageEngine("local")).To(Succeed())
	})

	It("rejects unsupported storage", func() {
		Expect(validateLocalStorageEngine("unknown")).To(MatchError(ContainSubstring("unsupported storage engine")))
	})
})

var _ = Describe("Single VM restart environment", func() {
	var (
		fw      *intutil.MockFileIO
		command *BootstrapGcpRestartVMsCmd
	)

	BeforeEach(func() {
		fw = intutil.NewMockFileIO(GinkgoT())
		command = &BootstrapGcpRestartVMsCmd{Opts: &BootstrapGcpRestartVMsOpts{}}
		path := gcp.GetInfraFilePath()
		fw.EXPECT().Exists(path).Return(true)
		fw.EXPECT().ReadFile(path).Return([]byte(`{"project_id":"project","zone":"zone","single_vm":true}`), nil)
	})

	It("restores the single VM layout from the infra file", func() {
		env, err := command.resolveEnvironment(fw)
		Expect(err).NotTo(HaveOccurred())
		Expect(env.SingleVM).To(BeTrue())
		Expect(env.ProjectID).To(Equal("project"))
		Expect(env.Zone).To(Equal("zone"))
		Expect(gcp.VMDefsForEnv(env)).To(ConsistOf(HaveField("Name", "codesphere")))
	})

	It("keeps the single VM layout when project and zone are explicit", func() {
		command.Opts.ProjectID = "other-project"
		command.Opts.Zone = "other-zone"
		env, err := command.resolveEnvironment(fw)
		Expect(err).NotTo(HaveOccurred())
		Expect(env.SingleVM).To(BeTrue())
		Expect(env.ProjectID).To(Equal("other-project"))
		Expect(env.Zone).To(Equal("other-zone"))
		Expect(gcp.VMDefsForEnv(env)).To(ConsistOf(HaveField("Name", "codesphere")))
	})
})

var _ = Describe("In-cluster GCP restart environment", func() {
	It("restores only the jumpbox and k0s nodes from a saved in-cluster deployment", func() {
		fw := intutil.NewMockFileIO(GinkgoT())
		path := gcp.GetInfraFilePath()
		fw.EXPECT().Exists(path).Return(true)
		fw.EXPECT().ReadFile(path).Return([]byte(`{"project_id":"project","zone":"zone","deployment_mode":"in-cluster"}`), nil)

		command := &BootstrapGcpRestartVMsCmd{Opts: &BootstrapGcpRestartVMsOpts{}}

		env, err := command.resolveEnvironment(fw)
		Expect(err).NotTo(HaveOccurred())
		Expect(env.DeploymentMode).To(Equal(files.DeploymentInCluster))
		Expect(gcp.VMDefsForEnv(env)).To(ConsistOf(
			HaveField("Name", "jumpbox"), HaveField("Name", "k0s-1"),
			HaveField("Name", "k0s-2"), HaveField("Name", "k0s-3"),
		))
	})
})

var _ = Describe("Multi-node GCP bootstrap options", func() {
	var command *BootstrapGcpCmd

	BeforeEach(func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "password")
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "portal-api-key")

		command = newBootstrapGcpMultiNodeCmd(nil)
		command.CodesphereEnv.RemoteOmsBinaryPath = "/oms"
		command.CodesphereEnv.RegistryUser = "registry"
	})

	It("preserves multi-VM defaults without single-VM credentials", func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "")

		command.CodesphereEnv.RemoteOmsBinaryPath = ""
		command.CodesphereEnv.RegistryUser = ""
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.RootDiskSize).To(Equal(int64(50)))
		Expect(command.CodesphereEnv.GitHubPAT).To(BeEmpty())
	})

	It("uses the registry password environment variable for multi-VM GitHub access", func() {
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.GitHubPAT).To(Equal("password"))
	})

	It("keeps an explicit GitHub PAT ahead of the registry password environment variable", func() {
		command.CodesphereEnv.GitHubPAT = "explicit-token"
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.GitHubPAT).To(Equal("explicit-token"))
	})

	It("keeps the GitHub PAT usable without the registry password environment variable", func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "")

		command.CodesphereEnv.GitHubPAT = "explicit-token"
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.GitHubPAT).To(Equal("explicit-token"))
	})

	It("accepts config and vault inputs in multi-VM mode", func() {
		Expect(command.cmd.Flags().Set("install-config-template", "template.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("config", "base.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("vault", "secrets.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("priv-key", "age-key")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
	})

	It("leaves the host OS of every role to its default unless one is selected", func() {
		Expect(command.cmd.Flags().Lookup("os").DefValue).To(BeEmpty())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.HostOS).To(BeEmpty())
		Expect(command.CodesphereEnv.CephHostOS).To(BeEmpty())
		Expect(command.CodesphereEnv.K0sHostOS).To(BeEmpty())
	})

	It("accepts a host OS per role in multi-node mode", func() {
		Expect(command.cmd.Flags().Set("ceph-os", "rhel-9")).To(Succeed())
		Expect(command.cmd.Flags().Set("k0s-os", "ubuntu")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.CephHostOS).To(Equal(gcp.HostOSRHEL9))
		Expect(command.CodesphereEnv.K0sHostOS).To(Equal(gcp.HostOSUbuntu))
	})

	It("accepts the host OS in multi-node mode", func() {
		Expect(command.cmd.Flags().Set("os", "rhel-9")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.HostOS).To(Equal(gcp.HostOSRHEL9))
	})

	It("rejects a private key without a vault in multi-node mode", func() {
		Expect(command.cmd.Flags().Set("priv-key", "age-key")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(MatchError("--priv-key requires --vault"))
	})

	It("enables the codesphere registry by default with the OMS portal API key as its password", func() {
		mockEnv := env.NewMockEnv(GinkgoT())
		mockEnv.EXPECT().GetOmsPortalApiKey().Return("portal-api-key", nil)
		command.Env = mockEnv

		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.CodesphereRegistry).To(Equal("registry.codesphere.com"))
		Expect(command.CodesphereEnv.CodesphereRegistryPassword).To(Equal("portal-api-key"))
	})

	It("accepts another codesphere registry for development", func() {
		Expect(command.cmd.Flags().Set("codesphere-registry", "registry.dev.codesphere.com")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.CodesphereEnv.CodesphereRegistry).To(Equal("registry.dev.codesphere.com"))
	})

	It("requires the OMS portal API key for the codesphere registry", func() {
		mockEnv := env.NewMockEnv(GinkgoT())
		mockEnv.EXPECT().GetOmsPortalApiKey().Return("", errors.New("OMS_PORTAL_API_KEY env var required, but not set"))
		command.Env = mockEnv

		Expect(command.prepareBootstrapOptions()).To(MatchError(ContainSubstring("OMS Portal Key not set")))
	})

	It("rejects an empty codesphere registry", func() {
		Expect(command.cmd.Flags().Set("codesphere-registry", "")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(MatchError("--codesphere-registry must not be empty"))
	})
})

var _ = Describe("Single-node GCP bootstrap options", func() {
	var command *BootstrapGcpCmd

	BeforeEach(func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "password")
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "portal-api-key")

		command = newBootstrapGcpSingleNodeCmd(nil)
		command.CodesphereEnv.RemoteOmsBinaryPath = "/oms"
		command.CodesphereEnv.RegistryUser = "registry"
	})

	It("uses the same root disk default in single-VM mode", func() {
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
		Expect(command.CodesphereEnv.SingleVM).To(BeTrue())
		Expect(command.CodesphereEnv.RootDiskSize).To(Equal(int64(50)))
	})

	It("defaults to 110 pods per node", func() {
		Expect(command.CodesphereEnv.MaxPods).To(Equal(int32(110)))
	})

	It("rejects zero pod capacity before provisioning", func() {
		Expect(command.cmd.Flags().Set("max-pods", "0")).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(MatchError(ContainSubstring("--max-pods")))
	})

	It("preserves an explicit larger single-VM disk size", func() {
		Expect(command.cmd.Flags().Set("root-disk-size", "100")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
		Expect(command.CodesphereEnv.RootDiskSize).To(Equal(int64(100)))
	})

	It("allows single-VM bootstrap without a local OMS binary", func() {
		command.CodesphereEnv.RemoteOmsBinaryPath = ""
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
	})

	It("requires a registry user in single-VM mode", func() {
		command.CodesphereEnv.RegistryUser = ""
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(MatchError(ContainSubstring("--registry-user is required")))
	})

	It("accepts a GitHub PAT without the registry password environment variable in single-VM mode", func() {
		command.CodesphereEnv.GitHubPAT = "explicit-token"

		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "")

		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
		Expect(command.CodesphereEnv.GitHubPAT).To(Equal("explicit-token"))
	})

	It("requires either credential in single-VM mode", func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "")
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(MatchError(ContainSubstring("--github-pat or OMS_REGISTRY_PASSWORD must be set")))
	})

	It("rejects an unsupported single-VM storage engine", func() {
		command.StorageEngine = "unknown"
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(MatchError(ContainSubstring("unsupported storage engine")))
	})

	It("accepts local storage and merged configuration in single-VM mode", func() {
		command.StorageEngine = "local"
		Expect(command.cmd.Flags().Set("config", "base.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("config", "override.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("vault", "secrets.yaml")).To(Succeed())
		Expect(command.cmd.Flags().Set("priv-key", "age-key")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
		Expect(command.CodesphereEnv.InstallConfigs).To(Equal([]string{"base.yaml", "override.yaml"}))
	})

	It("accepts the host OS in single-VM mode", func() {
		Expect(command.cmd.Flags().Set("os", "rhel-9")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
		Expect(command.CodesphereEnv.HostOS).To(Equal(gcp.HostOSRHEL9))
	})

	It("accepts inherited global flags in single-VM mode", func() {
		root := &cobra.Command{}
		root.PersistentFlags().Bool("verbose", false, "")
		root.AddCommand(command.cmd)
		Expect(root.PersistentFlags().Set("verbose", "true")).To(Succeed())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
		Expect(command.validateSingleVMOptions()).To(Succeed())
	})

	It("rejects a private key without a vault in single-node mode", func() {
		Expect(command.cmd.Flags().Set("priv-key", "age-key")).To(Succeed())
		Expect(command.cmd.RunE(command.cmd, nil)).To(MatchError("--priv-key requires --vault"))
	})
})

var _ = Describe("GCP bootstrap subcommands", func() {
	It("keeps the parent runnable with its original installation flags", func() {
		command, _, err := GetRootCmd().Find([]string{"beta", "bootstrap-gcp"})
		Expect(err).NotTo(HaveOccurred())
		Expect(command.Runnable()).To(BeTrue())
		Expect(command.Flags().Lookup("project-name")).NotTo(BeNil())
		Expect(command.Commands()).To(ContainElement(HaveField("Use", "single-node")))
		Expect(command.Commands()).To(ContainElement(HaveField("Use", "multi-node")))
		Expect(command.Commands()).To(ContainElement(HaveField("Use", "postconfig")))
	})

	It("registers multi-node flags and preserves shared defaults", func() {
		command := newBootstrapGcpMultiNodeCmd(nil)
		Expect(command.CodesphereEnv.SingleVM).To(BeFalse())
		Expect(command.cmd.Flags().Lookup("root-disk-size").DefValue).To(Equal("50"))
		Expect(command.cmd.Flags().Lookup("multi-dc")).NotTo(BeNil())
		Expect(command.cmd.Flags().Lookup("airgapped")).NotTo(BeNil())
		Expect(command.cmd.Flags().Lookup("config")).NotTo(BeNil())
		Expect(command.cmd.Flags().Lookup("single-vm")).To(BeNil())
		Expect(command.cmd.ParseFlags([]string{"--multi-dc", "--airgapped"})).To(Succeed())
		Expect(command.CodesphereEnv.MultiDC).To(BeTrue())
		Expect(command.CodesphereEnv.Airgapped).To(BeTrue())
	})

	It("selects single-node behavior and parses its storage option", func() {
		command := newBootstrapGcpSingleNodeCmd(nil)
		Expect(command.CodesphereEnv.SingleVM).To(BeTrue())
		Expect(command.cmd.ParseFlags([]string{"--storage-engine", "local"})).To(Succeed())
		Expect(command.StorageEngine).To(Equal("local"))
	})

	It("rejects single-node storage flags on multi-node", func() {
		command := newBootstrapGcpMultiNodeCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--storage-engine", "local"})).To(MatchError(ContainSubstring("unknown flag: --storage-engine")))
	})

	It("rejects a multi-data-center layout on single-node", func() {
		command := newBootstrapGcpSingleNodeCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--multi-dc"})).To(MatchError(ContainSubstring("unknown flag: --multi-dc")))
	})

	It("rejects airgapped installation on single-node", func() {
		command := newBootstrapGcpSingleNodeCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--airgapped"})).To(MatchError(ContainSubstring("unknown flag: --airgapped")))
	})

	It("rejects Codesphere-only installation on single-node", func() {
		command := newBootstrapGcpSingleNodeCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--install-codesphere-only"})).To(MatchError(ContainSubstring("unknown flag: --install-codesphere-only")))
	})

	It("rejects multi-node config output paths on single-node", func() {
		command := newBootstrapGcpSingleNodeCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--install-config", "custom.yaml"})).To(MatchError(ContainSubstring("unknown flag: --install-config")))
	})

	It("requires infrastructure flags on single-node before running", func() {
		root := GetRootCmd()
		root.SetArgs([]string{"beta", "bootstrap-gcp", "single-node"})
		Expect(root.Execute()).To(MatchError(ContainSubstring(`required flag(s) "base-domain", "billing-account", "project-name" not set`)))
	})

	It("requires infrastructure flags on multi-node before running", func() {
		root := GetRootCmd()
		root.SetArgs([]string{"beta", "bootstrap-gcp", "multi-node"})
		Expect(root.Execute()).To(MatchError(ContainSubstring(`required flag(s) "base-domain", "billing-account", "project-name" not set`)))
	})
})

var _ = Describe("Root GCP bootstrap command", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("OMS_REGISTRY_PASSWORD", "")
	})

	It("defaults the original command to the multi-node installer without single-node credentials", func() {
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "portal-api-key")

		command := newBootstrapGcpCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--multi-dc", "--airgapped"})).To(Succeed())
		Expect(command.CodesphereEnv.SingleVM).To(BeFalse())
		Expect(command.CodesphereEnv.MultiDC).To(BeTrue())
		Expect(command.CodesphereEnv.Airgapped).To(BeTrue())
		Expect(command.prepareBootstrapOptions()).To(Succeed())
	})

	It("rejects single-VM mode on the root command", func() {
		command := newBootstrapGcpCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--single-vm"})).To(MatchError(ContainSubstring("unknown flag: --single-vm")))
	})

	It("rejects storage selection on the root command", func() {
		command := newBootstrapGcpCmd(nil)
		Expect(command.cmd.ParseFlags([]string{"--storage-engine", "local"})).To(MatchError(ContainSubstring("unknown flag: --storage-engine")))
	})

	It("keeps infrastructure flags required on the original command", func() {
		root := GetRootCmd()
		root.SetArgs([]string{"beta", "bootstrap-gcp"})
		Expect(root.Execute()).To(MatchError(ContainSubstring(`required flag(s) "base-domain", "billing-account", "project-name" not set`)))
	})
})
