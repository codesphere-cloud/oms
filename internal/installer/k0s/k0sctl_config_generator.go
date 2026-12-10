// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"fmt"
	"log"
	"net"
	"path/filepath"
	"strings"

	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/codesphere-cloud/oms/internal/util"
)

const defaultK0sPath = "kubernetes/files/k0s"

// K0sctlConfigOpts are the options from which oms generates a k0sctl config out of a
// Codesphere install-config, an Ansible inventory and host flags.
type K0sctlConfigOpts struct {
	Version       string
	Package       string
	InstallConfig string
	SSHKeyPath    string
	Force         bool
	NoDownload    bool
	// K0sBinaryPath is the local k0s binary to upload. Empty takes it from the package or
	// the OMS cache.
	K0sBinaryPath string
	// Airgap uploads the airgap image bundle to the nodes and stops k0s from pulling images.
	Airgap bool
	// AirgapBundlePath is the airgap image bundle to upload. Empty uses the OMS cache.
	AirgapBundlePath string
	// Only exposed by 'oms init k0s-config', with precedence
	// install-config < AnsibleInventory < the remaining flags.
	AnsibleInventory string
	ControlPlanes    []string
	Workers          []string
	DatacenterName   string
	APIServerHost    string
}

// K0sctlConfigGenerator generates a k0sctl config and writes it to disk.
type K0sctlConfigGenerator struct {
	Opts       K0sctlConfigOpts
	Verbose    bool
	Env        env.Env
	FileWriter util.FileIO
	// CacheOnly takes the k0s binary and the airgap bundle from the OMS cache and fails
	// if they are missing, instead of downloading them.
	CacheOnly bool
	// Overwrite replaces an existing k0sctl config without asking.
	Overwrite bool
	// Prompter asks whether to replace an existing k0sctl config. Without one, an existing
	// config is only replaced with Overwrite.
	Prompter prompt.Prompter
}

// Generate writes the k0sctl config to outputPath, or to the OMS workdir when outputPath
// is empty, and returns its path.
func (g *K0sctlConfigGenerator) Generate(pm installer.PackageManager, k0s Manager, outputPath string) (string, error) {
	if err := g.validateK0sSource(); err != nil {
		return "", err
	}

	config, err := g.loadClusterConfig()
	if err != nil {
		return "", err
	}

	if outputPath == "" {
		outputPath = filepath.Join(g.Env.GetOmsWorkdir(), fmt.Sprintf("k0sctl-config-%s.yaml", config.Datacenter.Name))
	}

	if err := g.confirmOverwrite(outputPath); err != nil {
		return "", err
	}

	k0sVersion, err := ResolveK0sVersion(k0s, g.Opts.Version)
	if err != nil {
		return "", err
	}

	k0sBinaryPath, err := g.getK0sBinaryPath(pm, k0s, k0sVersion)
	if err != nil {
		return "", err
	}

	airgapBundlePath, err := g.getAirgapBundlePath(k0s, k0sVersion)
	if err != nil {
		return "", err
	}

	sshKeyPath, err := absolutePath(g.Opts.SSHKeyPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve SSH key path: %w", err)
	}

	k0sctlOptions := K0sctlOptions{
		K0sVersion:       k0sVersion,
		SSHKeyPath:       sshKeyPath,
		K0sBinaryPath:    k0sBinaryPath,
		AirgapBundlePath: airgapBundlePath,
	}

	return g.writeK0sctlConfig(config, k0sctlOptions, outputPath)
}

// validateK0sSource fails for options that take the k0s binary from more than one source,
// or that make airgapped nodes download k0s from the internet.
func (g *K0sctlConfigGenerator) validateK0sSource() error {
	if g.Opts.NoDownload && g.Opts.Airgap {
		return fmt.Errorf("--no-download cannot be combined with --airgapped, as the nodes would download k0s from the internet")
	}

	if g.Opts.K0sBinaryPath == "" {
		return nil
	}

	if g.Opts.Package != "" || g.Opts.NoDownload {
		return fmt.Errorf("--k0s-binary cannot be combined with --package or --no-download")
	}

	return nil
}

// confirmOverwrite fails if a k0sctl config already exists at path, unless it may be
// overwritten or the operator agrees to overwrite it.
func (g *K0sctlConfigGenerator) confirmOverwrite(path string) error {
	if g.Overwrite || !g.FileWriter.Exists(path) {
		return nil
	}

	if g.Prompter != nil && g.Prompter.Bool(fmt.Sprintf("k0sctl config '%s' already exists. Overwrite it?", path), false) {
		return nil
	}

	return fmt.Errorf("k0sctl config '%s' already exists, confirm overwriting it or use --yes", path)
}

// ResolveK0sVersion returns the requested k0s version, or the latest version when
// none was requested, and logs the version that is used.
func ResolveK0sVersion(k0s Manager, version string) (string, error) {
	if version == "" {
		latestVersion, err := k0s.GetLatestVersion()
		if err != nil {
			return "", fmt.Errorf("failed to get latest k0s version: %w", err)
		}

		version = latestVersion
	}

	log.Printf("Using k0s version %s", version)

	return version, nil
}

// loadClusterConfig builds the install-config the k0sctl config is generated from: the
// install-config, if given, with its Kubernetes hosts replaced by the ones of the Ansible
// inventory, and everything replaced by the values given as flags.
func (g *K0sctlConfigGenerator) loadClusterConfig() (*files.RootConfig, error) {
	config, err := g.loadBaseConfig()
	if err != nil {
		return nil, err
	}

	if err := g.applyAnsibleInventory(config); err != nil {
		return nil, err
	}

	if err := g.applyFlags(config); err != nil {
		return nil, err
	}

	normalizeK8sNodeIPs(config)

	if len(config.Kubernetes.ControlPlanes) == 0 {
		return nil, fmt.Errorf("no Kubernetes control plane defined")
	}

	if config.Datacenter.Name == "" {
		return nil, fmt.Errorf("no data center name defined")
	}

	return config, nil
}

// loadBaseConfig returns the install-config, or an empty Codesphere-managed config when
// none is given.
func (g *K0sctlConfigGenerator) loadBaseConfig() (*files.RootConfig, error) {
	if g.Opts.InstallConfig == "" {
		return &files.RootConfig{Kubernetes: files.KubernetesConfig{ManagedByCodesphere: true}}, nil
	}

	return LoadManagedInstallConfig(g.Opts.InstallConfig)
}

// applyAnsibleInventory replaces the control planes and workers of the config with the
// k8s-cp and k8s-workers hosts of the Ansible inventory, keeping the ones of groups the
// inventory does not define. Unlike FetchFromAnsibleInventory, it keeps the API server
// host of the install-config, as that usually is a DNS name or load balancer that stays
// valid when the control plane nodes change.
func (g *K0sctlConfigGenerator) applyAnsibleInventory(config *files.RootConfig) error {
	if g.Opts.AnsibleInventory == "" {
		return nil
	}

	controlPlanes, workers, err := g.readAnsibleKubernetesHosts()
	if err != nil {
		return fmt.Errorf("failed to load Ansible inventory %q: %w", g.Opts.AnsibleInventory, err)
	}

	if len(controlPlanes) == 0 && len(workers) == 0 {
		return fmt.Errorf("no k8s-cp or k8s-workers hosts defined in Ansible inventory %q", g.Opts.AnsibleInventory)
	}

	if err := replaceK8sNodes(&config.Kubernetes.ControlPlanes, controlPlanes, "k8s-cp host"); err != nil {
		return fmt.Errorf("failed to load Ansible inventory %q: %w", g.Opts.AnsibleInventory, err)
	}

	if err := replaceK8sNodes(&config.Kubernetes.Workers, workers, "k8s-workers host"); err != nil {
		return fmt.Errorf("failed to load Ansible inventory %q: %w", g.Opts.AnsibleInventory, err)
	}

	return nil
}

// readAnsibleKubernetesHosts reads the Kubernetes hosts of the Ansible inventory.
func (g *K0sctlConfigGenerator) readAnsibleKubernetesHosts() (controlPlanes, workers []files.K8sNode, err error) {
	data, err := g.FileWriter.ReadFile(g.Opts.AnsibleInventory)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read file: %w", err)
	}

	controlPlanes, workers, err = installer.ParseAnsibleKubernetesHosts(data)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse Kubernetes hosts: %w", err)
	}

	return controlPlanes, workers, nil
}

// applyFlags replaces the values of the config with the ones set in the options.
func (g *K0sctlConfigGenerator) applyFlags(config *files.RootConfig) error {
	if err := replaceK8sNodes(&config.Kubernetes.ControlPlanes, k8sNodesFromIPs(g.Opts.ControlPlanes), "control plane"); err != nil {
		return err
	}

	if err := replaceK8sNodes(&config.Kubernetes.Workers, k8sNodesFromIPs(g.Opts.Workers), "worker"); err != nil {
		return err
	}

	if g.Opts.DatacenterName != "" {
		config.Datacenter.Name = g.Opts.DatacenterName
	}

	if g.Opts.APIServerHost != "" {
		config.Kubernetes.APIServerHost = g.Opts.APIServerHost
	}

	return nil
}

// k8sNodesFromIPs turns IP addresses into Kubernetes nodes.
func k8sNodesFromIPs(addresses []string) []files.K8sNode {
	nodes := make([]files.K8sNode, 0, len(addresses))
	for _, address := range addresses {
		nodes = append(nodes, files.K8sNode{IPAddress: address})
	}

	return nodes
}

// replaceK8sNodes replaces target with nodes after checking that they have valid IP
// addresses. Without nodes, target is kept.
func replaceK8sNodes(target *[]files.K8sNode, nodes []files.K8sNode, source string) error {
	for _, node := range nodes {
		if !installer.IsValidIP(node.IPAddress) {
			return fmt.Errorf("invalid %s: invalid IP address %q", source, node.IPAddress)
		}
	}

	if len(nodes) > 0 {
		*target = nodes
	}

	return nil
}

// normalizeK8sNodeIPs rewrites the IP addresses of the control planes and workers into
// their canonical form, so that a node given in different notations by different sources
// is recognized as the same node. Addresses of the install-config that are no valid IP
// addresses are kept as they are.
func normalizeK8sNodeIPs(config *files.RootConfig) {
	for _, nodes := range [][]files.K8sNode{config.Kubernetes.ControlPlanes, config.Kubernetes.Workers} {
		for i := range nodes {
			if ip := net.ParseIP(nodes[i].IPAddress); ip != nil {
				nodes[i].IPAddress = ip.String()
			}
		}
	}
}

// LoadManagedInstallConfig loads the install-config and ensures its Kubernetes is managed by
// Codesphere, as only then OMS handles k0s on its nodes.
func LoadManagedInstallConfig(path string) (*files.RootConfig, error) {
	config, err := installer.NewConfig().ParseConfigYaml(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load install-config: %w", err)
	}

	if !config.Kubernetes.ManagedByCodesphere {
		return nil, fmt.Errorf("install-config specifies external Kubernetes, k0s installation is only supported for Codesphere-managed Kubernetes")
	}

	return &config, nil
}

// downloadOptions returns the options for fetching the k0s binary and the airgap bundle.
// A cache-only lookup never forces a download.
func (g *K0sctlConfigGenerator) downloadOptions() DownloadOptions {
	if g.CacheOnly {
		return DownloadOptions{CacheOnly: true}
	}

	return DownloadOptions{Force: g.Opts.Force}
}

func (g *K0sctlConfigGenerator) getK0sBinaryPath(pm installer.PackageManager, k0s Manager, k0sVersion string) (string, error) {
	if g.Opts.NoDownload {
		return "", nil
	}

	if g.Opts.K0sBinaryPath != "" {
		return g.getLocalK0sBinaryPath()
	}

	if g.Opts.Package != "" {
		if err := pm.ExtractDependency(defaultK0sPath, g.Opts.Force, g.Verbose); err != nil {
			return "", fmt.Errorf("failed to extract k0s from package: %w", err)
		}

		return pm.GetDependencyPath(defaultK0sPath), nil
	}

	k0sBinaryPath, err := k0s.Download(k0sVersion, g.downloadOptions())
	if err != nil {
		return "", fmt.Errorf("failed to get k0s binary: %w", err)
	}

	return k0sBinaryPath, nil
}

// getLocalK0sBinaryPath returns the absolute path of the k0s binary given in the options and
// fails if it does not exist.
func (g *K0sctlConfigGenerator) getLocalK0sBinaryPath() (string, error) {
	binaryPath, err := localFilePath(g.Opts.K0sBinaryPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve k0s binary path: %w", err)
	}

	if !g.FileWriter.Exists(binaryPath) {
		return "", fmt.Errorf("k0s binary '%s' does not exist", binaryPath)
	}

	return binaryPath, nil
}

// getAirgapBundlePath returns the local airgap image bundle that k0sctl uploads to the
// worker nodes. It is empty for installations with internet access.
func (g *K0sctlConfigGenerator) getAirgapBundlePath(k0s Manager, k0sVersion string) (string, error) {
	if !g.Opts.Airgap {
		return "", nil
	}

	if g.Opts.AirgapBundlePath != "" {
		bundlePath, err := localFilePath(g.Opts.AirgapBundlePath)
		if err != nil {
			return "", fmt.Errorf("failed to resolve airgap bundle path: %w", err)
		}

		if !g.FileWriter.Exists(bundlePath) {
			return "", fmt.Errorf("airgap bundle '%s' does not exist", bundlePath)
		}

		return bundlePath, nil
	}

	bundlePath, err := k0s.DownloadAirgapBundle(k0sVersion, "", g.downloadOptions())
	if err != nil {
		return "", fmt.Errorf("failed to get k0s airgap bundle: %w", err)
	}

	return bundlePath, nil
}

// absolutePath makes a path absolute, so that the k0sctl config works independent of the
// directory k0sctl is run from. Empty paths and paths starting with '~', which k0sctl
// expands itself, are returned unchanged.
func absolutePath(path string) (string, error) {
	if path == "" || strings.HasPrefix(path, "~") {
		return path, nil
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("failed to resolve absolute path of '%s': %w", path, err)
	}

	return absPath, nil
}

// localFilePath makes the path of a file that oms checks on this host absolute. Unlike
// absolutePath, it expands a leading '~/', as the existence check does not.
func localFilePath(path string) (string, error) {
	return absolutePath(util.ExpandPath(path))
}

func (g *K0sctlConfigGenerator) writeK0sctlConfig(config *files.RootConfig, options K0sctlOptions, path string) (string, error) {
	log.Println("Generating k0sctl configuration from install-config...")

	k0sctlConfig, err := GenerateK0sctlConfig(config, options)
	if err != nil {
		return "", fmt.Errorf("failed to generate k0sctl config: %w", err)
	}

	k0sctlConfigData, err := k0sctlConfig.Marshal()
	if err != nil {
		return "", fmt.Errorf("failed to marshal k0sctl config: %w", err)
	}

	if err := g.FileWriter.WriteFile(path, k0sctlConfigData, 0644); err != nil {
		return "", fmt.Errorf("failed to write k0sctl config: %w", err)
	}

	log.Printf("Generated k0sctl configuration at %s", path)

	return path, nil
}
