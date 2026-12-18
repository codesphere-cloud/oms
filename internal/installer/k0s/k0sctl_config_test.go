// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/k0s"
)

var _ = Describe("K0sctlConfig", func() {
	Describe("GenerateK0sctlConfig", func() {
		It("persists the IPv4 mask in the generated controller manager arguments", func() {
			config := files.NewRootConfig()
			Expect(config.Unmarshal([]byte("kubernetes:\n  managedByCodesphere: true\n  nodeCidrMaskSize: 23\n"))).To(Succeed())
			persisted, err := config.Clone()
			Expect(err).NotTo(HaveOccurred())
			result, err := k0s.GenerateK0sctlConfig(persisted, k0s.K0sctlOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Spec.K0s.Config.Spec.ControllerManager.ExtraArgs).To(Equal(map[string]string{"node-cidr-mask-size": "23"}))
		})

		It("omits controller manager overrides when no mask is configured", func() {
			result, err := k0s.GenerateK0sctlConfig(newTestConfig("dc", true), k0s.K0sctlOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Spec.K0s.Config.Spec.ControllerManager).To(BeNil())
		})

		It("rejects a node subnet larger than the configured cluster pod range", func() {
			config := newTestConfig("dc", true)
			config.Kubernetes.PodCIDR = "10.1.0.0/24"
			config.Kubernetes.NodeCIDRMaskSize = new(23)
			_, err := k0s.GenerateK0sctlConfig(config, k0s.K0sctlOptions{})
			Expect(err).To(MatchError(ContainSubstring("kubernetes.nodeCidrMaskSize")))
		})

		It("persists kubernetes.maxPods in the default k0s worker profile", func() {
			config := files.NewRootConfig()
			Expect(config.Unmarshal([]byte("kubernetes:\n  managedByCodesphere: true\n  maxPods: 200\n"))).To(Succeed())
			persisted, err := config.Clone()
			Expect(err).NotTo(HaveOccurred())

			result, err := k0s.GenerateK0sctlConfig(persisted, k0s.K0sctlOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Spec.K0s.Config.Spec.WorkerProfiles).To(Equal([]k0s.WorkerProfile{{
				Name:   "default",
				Values: k0s.KubeletConfig{MaxPods: 200},
			}}))
		})

		It("omits worker profiles when the pod limit is unset", func() {
			result, err := k0s.GenerateK0sctlConfig(newTestConfig("dc", true), k0s.K0sctlOptions{})
			Expect(err).NotTo(HaveOccurred())
			data, err := result.Marshal()
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("workerProfiles"))
		})

		It("rejects an explicit zero pod limit", func() {
			config := newTestConfig("dc", true)
			config.Kubernetes.MaxPods = new(int32(0))
			_, err := k0s.GenerateK0sctlConfig(config, k0s.K0sctlOptions{})
			Expect(err).To(MatchError(ContainSubstring("kubernetes.maxPods must be positive")))
		})

		Context("with valid install-config", func() {
			It("should generate k0sctl config with control plane nodes", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10", "10.0.1.11", "10.0.1.12")
				installConfig.Kubernetes.APIServerHost = "k8s.example.com"
				installConfig.Kubernetes.PodCIDR = "10.244.0.0/16"
				installConfig.Kubernetes.ServiceCIDR = "10.96.0.0/12"

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0s.K0sctlOptions{
					K0sVersion:    "v1.30.0+k0s.0",
					SSHKeyPath:    "/path/to/key",
					K0sBinaryPath: "/path/to/k0s",
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(k0sctlConfig).ToNot(BeNil())

				// Check basic structure
				Expect(k0sctlConfig.APIVersion).To(Equal("k0sctl.k0sproject.io/v1beta1"))
				Expect(k0sctlConfig.Kind).To(Equal("Cluster"))
				Expect(k0sctlConfig.Metadata.Name).To(Equal("codesphere-test-dc"))

				// Check k0s version
				Expect(k0sctlConfig.Spec.K0s.Version).To(Equal("v1.30.0+k0s.0"))

				// Check hosts count matches control planes
				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(3))
			})

			It("should assign controller role to control plane nodes", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(1))
				Expect(k0sctlConfig.Spec.Hosts[0].Role).To(Equal("controller"))
				Expect(k0sctlConfig.Spec.Hosts[0].InstallFlags).To(BeNil())
			})

			It("should assign worker role to dedicated worker nodes", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.2.10"},
					{IPAddress: "10.0.2.11"},
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(3))

				// First host should be controller
				Expect(k0sctlConfig.Spec.Hosts[0].Role).To(Equal("controller"))

				// Worker nodes should have worker role with no install flags
				Expect(k0sctlConfig.Spec.Hosts[1].Role).To(Equal("worker"))
				Expect(k0sctlConfig.Spec.Hosts[1].InstallFlags).To(BeNil())
				Expect(k0sctlConfig.Spec.Hosts[2].Role).To(Equal("worker"))
			})

			It("should enable the worker role on control planes also listed as workers", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.1.10"}, // Duplicate
					{IPAddress: "10.0.2.10"}, // Unique
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				// The overlapping node is emitted once, but retains both roles in
				// the same way as the TypeScript installer.
				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(2))
				Expect(k0sctlConfig.Spec.Hosts[0].SSH.Address).To(Equal("10.0.1.10"))
				Expect(k0sctlConfig.Spec.Hosts[0].Role).To(Equal("controller"))
				Expect(k0sctlConfig.Spec.Hosts[0].InstallFlags).To(Equal([]string{"--enable-worker", "--no-taints=true"}))
				Expect(k0sctlConfig.Spec.Hosts[1].SSH.Address).To(Equal("10.0.2.10"))
				Expect(k0sctlConfig.Spec.Hosts[1].Role).To(Equal("worker"))
			})

			It("should enable UploadBinary when k0sBinaryPath is provided", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", "/path/to/k0s"))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].UploadBinary).To(BeTrue())
				Expect(k0sctlConfig.Spec.Hosts[0].K0sBinaryPath).To(Equal("/path/to/k0s"))
			})

			It("should not enable UploadBinary when k0sBinaryPath is empty", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].UploadBinary).To(BeFalse())
				Expect(k0sctlConfig.Spec.Hosts[0].K0sBinaryPath).To(BeEmpty())
			})

			It("should set SSH key path correctly", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/home/user/.ssh/id_rsa", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].SSH.KeyPath).To(Equal("/home/user/.ssh/id_rsa"))
			})

			It("should set SSH user to root", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].SSH.User).To(Equal("root"))
			})

			It("should set KUBELET_EXTRA_ARGS environment variable", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].Environment).To(HaveKeyWithValue("KUBELET_EXTRA_ARGS", "--node-ip=10.0.1.10"))
			})

			It("should upload the airgap bundle to worker nodes when airgapped", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.2.10"},
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlAirgapOptions("v1.30.0+k0s.0", "/cache/k0s-airgap-bundle-amd64"))
				Expect(err).ToNot(HaveOccurred())

				// Controllers without the worker role do not import image bundles.
				Expect(k0sctlConfig.Spec.Hosts[0].Role).To(Equal("controller"))
				Expect(k0sctlConfig.Spec.Hosts[0].Files).To(BeEmpty())

				Expect(k0sctlConfig.Spec.Hosts[1].Role).To(Equal("worker"))
				Expect(k0sctlConfig.Spec.Hosts[1].Files).To(Equal([]k0s.K0sctlFile{{
					Src:    "/cache/k0s-airgap-bundle-amd64",
					DstDir: "/var/lib/k0s/images",
					Perm:   "0644",
				}}))
			})

			It("should upload the airgap bundle to control planes that also run a worker", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.1.10"}, // Same node, so it also runs a worker
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlAirgapOptions("v1.30.0+k0s.0", "/cache/bundle"))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(1))
				Expect(k0sctlConfig.Spec.Hosts[0].InstallFlags).To(Equal([]string{"--enable-worker", "--no-taints=true"}))
				Expect(k0sctlConfig.Spec.Hosts[0].Files).To(HaveLen(1))
			})

			It("should stop pulling images when airgapped", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlAirgapOptions("v1.30.0+k0s.0", "/cache/bundle"))
				Expect(err).ToNot(HaveOccurred())
				Expect(k0sctlConfig.Spec.K0s.Config.Spec.Images.DefaultPullPolicy).To(Equal("Never"))

				yamlData, err := k0sctlConfig.Marshal()
				Expect(err).ToNot(HaveOccurred())
				Expect(string(yamlData)).To(ContainSubstring("default_pull_policy: Never"))
			})

			It("should keep the pull policy and upload no files for installations with internet access", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.2.10"},
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.K0s.Config.Spec.Images.DefaultPullPolicy).To(Equal("IfNotPresent"))
				Expect(k0sctlConfig.Spec.Hosts[0].Files).To(BeEmpty())
				Expect(k0sctlConfig.Spec.Hosts[1].Files).To(BeEmpty())
			})

			It("should generate valid YAML", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.PodCIDR = "10.244.0.0/16"
				installConfig.Kubernetes.ServiceCIDR = "10.96.0.0/12"

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				yamlData, err := k0sctlConfig.Marshal()
				Expect(err).ToNot(HaveOccurred())
				Expect(yamlData).ToNot(BeEmpty())

				// Verify it can be unmarshalled back
				var parsedConfig k0s.K0sctlConfig

				err = yaml.Unmarshal(yamlData, &parsedConfig)
				Expect(err).ToNot(HaveOccurred())
				Expect(parsedConfig.Metadata.Name).To(Equal("codesphere-test-dc"))
			})
		})

		Context("with invalid input", func() {
			It("should return error for nil install-config", func() {
				k0sctlConfig, err := k0s.GenerateK0sctlConfig(nil, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("installConfig cannot be nil"))
				Expect(k0sctlConfig).To(BeNil())
			})

			It("should return error for non-managed Kubernetes", func() {
				installConfig := newTestConfig("test-dc", false)

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("k0sctl is only supported for Codesphere-managed Kubernetes"))
				Expect(k0sctlConfig).To(BeNil())
			})
		})

		Context("edge cases", func() {
			It("should handle empty control plane list", func() {
				installConfig := newTestConfig("test-dc", true)
				installConfig.Kubernetes.ControlPlanes = []files.K8sNode{}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())
				Expect(k0sctlConfig.Spec.Hosts).To(BeEmpty())
			})

			It("should handle nil control plane list", func() {
				installConfig := newTestConfig("test-dc", true)

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())
				Expect(k0sctlConfig.Spec.Hosts).To(BeEmpty())
			})

			It("should handle only worker nodes (no control planes)", func() {
				installConfig := newTestConfig("test-dc", true)
				installConfig.Kubernetes.ControlPlanes = []files.K8sNode{}
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.2.10"},
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())
				// Workers should still be added even without control planes
				Expect(k0sctlConfig.Spec.Hosts).To(HaveLen(1))
				Expect(k0sctlConfig.Spec.Hosts[0].Role).To(Equal("worker"))
			})

			It("should handle empty SSH key path", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "", ""))
				Expect(err).ToNot(HaveOccurred())

				Expect(k0sctlConfig.Spec.Hosts[0].SSH.KeyPath).To(BeEmpty())
			})

			It("should set PrivateAddress for all host types", func() {
				installConfig := newTestConfig("test-dc", true, "10.0.1.10")
				installConfig.Kubernetes.Workers = []files.K8sNode{
					{IPAddress: "10.0.2.10"},
				}

				k0sctlConfig, err := k0s.GenerateK0sctlConfig(installConfig, k0sctlOptions("v1.30.0+k0s.0", "/path/to/key", ""))
				Expect(err).ToNot(HaveOccurred())

				// Both hosts should have PrivateAddress set to the internal IP
				Expect(k0sctlConfig.Spec.Hosts[0].PrivateAddress).To(Equal("10.0.1.10"))
				Expect(k0sctlConfig.Spec.Hosts[1].PrivateAddress).To(Equal("10.0.2.10"))
			})
		})
	})
})

// k0sctlOptions builds k0sctl options for installations with internet access.
func k0sctlOptions(k0sVersion, sshKeyPath, k0sBinaryPath string) k0s.K0sctlOptions {
	return k0s.K0sctlOptions{
		K0sVersion:    k0sVersion,
		SSHKeyPath:    sshKeyPath,
		K0sBinaryPath: k0sBinaryPath,
	}
}

// k0sctlAirgapOptions builds k0sctl options for airgapped installations.
func k0sctlAirgapOptions(k0sVersion, bundlePath string) k0s.K0sctlOptions {
	return k0s.K0sctlOptions{
		K0sVersion:       k0sVersion,
		SSHKeyPath:       "/path/to/key",
		AirgapBundlePath: bundlePath,
	}
}
