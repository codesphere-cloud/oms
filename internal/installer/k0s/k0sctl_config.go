// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"fmt"
	"slices"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"gopkg.in/yaml.v3"
)

// K0sctlConfig represents the k0sctl configuration file structure
type K0sctlConfig struct {
	APIVersion string     `yaml:"apiVersion"`
	Kind       string     `yaml:"kind"`
	Metadata   K0sctlMeta `yaml:"metadata,omitempty"`
	Spec       K0sctlSpec `yaml:"spec"`
}

// K0sctlMeta is the metadata of the k0sctl cluster config.
type K0sctlMeta struct {
	Name string `yaml:"name"`
}

// K0sctlSpec lists the hosts of the k0sctl cluster config and the k0s to install on them.
type K0sctlSpec struct {
	Hosts []K0sctlHost `yaml:"hosts"`
	K0s   K0sctlK0s    `yaml:"k0s"`
}

// K0sctlHost is a node that k0sctl installs k0s on.
type K0sctlHost struct {
	Role             string            `yaml:"role"`
	SSH              K0sctlSSH         `yaml:"ssh"`
	InstallFlags     []string          `yaml:"installFlags,omitempty"`
	PrivateInterface string            `yaml:"privateInterface,omitempty"`
	PrivateAddress   string            `yaml:"privateAddress,omitempty"`
	Environment      map[string]string `yaml:"environment,omitempty"`
	UploadBinary     bool              `yaml:"uploadBinary,omitempty"`
	K0sBinaryPath    string            `yaml:"k0sBinaryPath,omitempty"`
	Files            []K0sctlFile      `yaml:"files,omitempty"`
	Hooks            *K0sctlHooks      `yaml:"hooks,omitempty"`
}

// K0sctlFile is a file that k0sctl uploads to a node before installing k0s, for
// example the airgap image bundle that worker nodes import.
type K0sctlFile struct {
	Src    string `yaml:"src"`
	DstDir string `yaml:"dstDir"`
	Perm   string `yaml:"perm,omitempty"`
}

// K0sctlOptions configures the k0sctl cluster configuration that oms generates from
// an install-config.
type K0sctlOptions struct {
	MaxPods int32
	// K0sVersion is the version of k0s that k0sctl installs on the nodes.
	K0sVersion string
	// SSHKeyPath is the private key k0sctl uses to connect to the nodes.
	SSHKeyPath string
	// K0sBinaryPath is the local k0s binary that k0sctl uploads to the nodes.
	K0sBinaryPath string
	// AirgapBundlePath is the image bundle that k0sctl uploads to the worker nodes.
	AirgapBundlePath string
}

// K0sctlSSH configures how k0sctl connects to a host.
type K0sctlSSH struct {
	Address string         `yaml:"address"`
	User    string         `yaml:"user"`
	Port    int            `yaml:"port"`
	KeyPath string         `yaml:"keyPath,omitempty"`
	Bastion *K0sctlBastion `yaml:"bastion,omitempty"`
}

// K0sctlBastion is a jump host through which k0sctl connects to a host.
type K0sctlBastion struct {
	Address string `yaml:"address"`
	User    string `yaml:"user"`
	Port    int    `yaml:"port"`
	KeyPath string `yaml:"keyPath,omitempty"`
}

// K0sctlK0s is the k0s version and config that k0sctl installs.
type K0sctlK0s struct {
	Version string  `yaml:"version"`
	Config  *Config `yaml:"config,omitempty"`
}

// K0sctlHooks are commands that k0sctl runs on a host during its operations.
type K0sctlHooks struct {
	Apply *K0sctlApplyHooks `yaml:"apply,omitempty"`
}

// K0sctlApplyHooks are commands that k0sctl runs on a host before and after applying the config.
type K0sctlApplyHooks struct {
	Before []string `yaml:"before,omitempty"`
	After  []string `yaml:"after,omitempty"`
}

// addUniqueK0sctlHost appends a host to the cluster config unless its address is
// already present. runsWorker marks hosts that run the k0s worker role, either
// dedicated workers or control planes installed with --enable-worker.
func (k *K0sctlSpec) addUniqueK0sctlHost(node files.K8sNode, role string, installFlags []string, runsWorker bool, options K0sctlOptions) {
	for _, host := range k.Hosts {
		if host.PrivateAddress == node.IPAddress {
			return
		}
	}

	if runsWorker {
		installFlags = WorkerInstallFlags(installFlags, options.MaxPods)
	}

	host := K0sctlHost{
		Role: role,
		SSH: K0sctlSSH{
			Address: node.IPAddress,
			User:    "root",
			Port:    22,
			KeyPath: options.SSHKeyPath,
		},
		InstallFlags:   installFlags,
		PrivateAddress: node.IPAddress,
		Environment: map[string]string{
			"KUBELET_EXTRA_ARGS": fmt.Sprintf("--node-ip=%s", node.IPAddress),
		},
	}

	if options.K0sBinaryPath != "" {
		host.UploadBinary = true
		host.K0sBinaryPath = options.K0sBinaryPath
	}

	if runsWorker && options.AirgapBundlePath != "" {
		host.Files = []K0sctlFile{{Src: options.AirgapBundlePath, DstDir: AirgapImagesDir, Perm: "0644"}}
	}

	k.Hosts = append(k.Hosts, host)
}

// GenerateK0sctlConfig generates a k0sctl configuration from a Codesphere install-config
func GenerateK0sctlConfig(installConfig *files.RootConfig, options K0sctlOptions) (*K0sctlConfig, error) {
	if installConfig == nil {
		return nil, fmt.Errorf("installConfig cannot be nil")
	}

	if !installConfig.Kubernetes.ManagedByCodesphere {
		return nil, fmt.Errorf("k0sctl is only supported for Codesphere-managed Kubernetes")
	}

	// Generate k0s config that will be embedded in k0sctl config
	k0sConfig, err := GenerateK0sConfig(installConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to generate k0s config: %w", err)
	}

	if options.AirgapBundlePath != "" {
		k0sConfig.Spec.Images.DefaultPullPolicy = "Never"
	}

	k0sctlConfig := &K0sctlConfig{
		APIVersion: "k0sctl.k0sproject.io/v1beta1",
		Kind:       "Cluster",
		Metadata: K0sctlMeta{
			Name: fmt.Sprintf("codesphere-%s", installConfig.Datacenter.Name),
		},
		Spec: K0sctlSpec{
			Hosts: []K0sctlHost{},
			K0s: K0sctlK0s{
				Version: options.K0sVersion,
				Config:  k0sConfig,
			},
		},
	}

	// Add control-plane nodes, enabling their worker role when configured.
	for _, cp := range installConfig.Kubernetes.ControlPlanes {
		var installFlags []string
		// A node may intentionally be listed as both a control plane and a worker.
		runsWorker := slices.Contains(installConfig.Kubernetes.Workers, cp)
		if runsWorker {
			installFlags = []string{"--enable-worker", "--no-taints=true"}
		}

		k0sctlConfig.Spec.addUniqueK0sctlHost(cp, "controller", installFlags, runsWorker, options)
	}

	// Add dedicated worker nodes if present
	for _, worker := range installConfig.Kubernetes.Workers {
		k0sctlConfig.Spec.addUniqueK0sctlHost(worker, "worker", nil, true, options)
	}

	return k0sctlConfig, nil
}

// Marshal serializes the k0sctl config to YAML
func (c *K0sctlConfig) Marshal() ([]byte, error) {
	data, err := yaml.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal k0sctl config: %w", err)
	}

	return data, nil
}

// Unmarshal deserializes YAML to a k0sctl config
func (c *K0sctlConfig) Unmarshal(data []byte) error {
	if err := yaml.Unmarshal(data, c); err != nil {
		return fmt.Errorf("failed to unmarshal k0sctl config: %w", err)
	}

	return nil
}
