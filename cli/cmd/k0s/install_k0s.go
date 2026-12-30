// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	packageio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	k0sinstaller "github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/codesphere-cloud/oms/internal/system"
	intutil "github.com/codesphere-cloud/oms/internal/util"
)

// InstallK0sCmd represents the k0s download command
type InstallK0sCmd struct {
	cmd        *cobra.Command
	Opts       InstallK0sOpts
	Env        env.Env
	FileWriter intutil.FileIO
	// Prompter asks whether to overwrite an existing generated k0sctl config.
	Prompter prompt.Prompter
}

// InstallK0sOpts holds the flags of the k0s install command.
type InstallK0sOpts struct {
	*util.GlobalOptions
	k0sinstaller.K0sctlConfigOpts
	// K0sctlConfig is an existing k0sctl config to apply instead of generating one.
	K0sctlConfig     string
	Single           bool
	MaxPods          int32
	NodeCIDRMaskSize int
	K0sctlVersion    string
	Vault            string
	VaultPrivKey     string
	VaultType        string
	// Yes overwrites an existing generated k0sctl config without asking.
	Yes bool
}

// RunE validates the options and installs k0s with the real package, k0s and k0sctl implementations.
func (c *InstallK0sCmd) RunE(cmd *cobra.Command, _ []string) error {
	if c.Opts.Single && (c.Opts.InstallConfig != "" || c.Opts.K0sctlConfig != "") {
		return fmt.Errorf("--install-config and --config cannot be used with --single")
	}

	if !c.Opts.Single && c.Opts.InstallConfig == "" && c.Opts.K0sctlConfig == "" {
		return fmt.Errorf("--install-config or --config is required unless --single is set")
	}

	if c.Opts.Single && c.Opts.MaxPods < 1 {
		return fmt.Errorf("--max-pods must be positive")
	}

	if c.Opts.Single {
		if err := k0sinstaller.ValidateSingleNodeMask(c.Opts.NodeCIDRMaskSize); err != nil {
			return fmt.Errorf("invalid --node-cidr-mask-size: %w", err)
		}
	}

	if err := installer.CheckInstallPlatform(runtime.GOOS, runtime.GOARCH); err != nil {
		return fmt.Errorf("cannot install k0s: %w", err)
	}

	ctx := cmd.Context()
	hw := portal.NewHTTPWrapper(ctx)
	env := c.Env
	pm := installer.NewPackage(env.GetOmsWorkdir(), c.Opts.Package)
	k0s := k0sinstaller.NewK0s(ctx, hw, env, c.FileWriter)
	k0sctl := k0sinstaller.NewK0sctl(ctx, hw, env, c.FileWriter)
	c.Prompter = prompt.NewPrompter(ctx, true)

	return c.InstallK0s(ctx, pm, k0s, k0sctl)
}

// AddInstallCmd adds the k0s install command to the given install command.
func AddInstallCmd(install *cobra.Command, opts *util.GlobalOptions) {
	k0s := InstallK0sCmd{
		cmd: &cobra.Command{
			Use:   "k0s",
			Short: "Install k0s Kubernetes distribution",
			Long: packageio.Long(`Install k0s either from the package or by downloading it.
			This command uses k0sctl to deploy k0s clusters from a Codesphere install-config.
			With --single, install a controller and worker on this machine without k0sctl or an install-config.
			
			For multi-node deployment, provide a Codesphere install-config file, which will:
			- Generate a k0s configuration from the install-config
			- Generate a k0sctl configuration for cluster deployment
			- Deploy k0s to all nodes defined in the install-config using k0sctl

			An existing generated k0sctl config is only overwritten after confirmation or with --yes.

			Alternatively, apply a k0sctl config created with 'oms init k0s-config' with --config.

			k0s and k0sctl are taken from the OMS cache when they are there, see 'oms download k0s'.
			The OMS cache is OMS_CACHE_DIR, or the oms directory in the user cache directory
			(~/.cache/oms on Linux) when it is unset.`),
			Example: util.FormatExamples("install k0s", []packageio.Example{
				{Cmd: "--install-config <path>", Desc: "Path to Codesphere install-config file to generate k0s config from"},
				{Cmd: "--install-config <path> --yes", Desc: "Overwrite a previously generated k0sctl config without asking"},
				{Cmd: "--config <path>", Desc: "Path to an existing k0sctl config to apply"},
				{Cmd: "--version <version>", Desc: fmt.Sprintf("Version of k0s to install (e.g., %s)", k0sinstaller.DefaultK0sVersion)},
				{Cmd: "--k0sctl-version <version>", Desc: "Version of k0sctl to use (e.g., v0.17.4)"},
				{Cmd: "--package <file>", Desc: "Package file (e.g. codesphere-v1.2.3-installer-lite.tar.gz) to load k0s from"},
				{Cmd: "--ssh-key-path <path>", Desc: "SSH private key path for remote installation"},
				{Cmd: "--force", Desc: "Force new download and installation"},
				{Cmd: "--no-download", Desc: "Skip downloading k0s binary (expects it to be on remote nodes)"},
				{Cmd: "--single --package <file>", Desc: "Install a single-node cluster on this machine using bundled k0s"},
			}),
		},
		Opts:       InstallK0sOpts{GlobalOptions: opts},
		Env:        env.NewEnv(),
		FileWriter: intutil.NewFilesystemWriter(),
	}
	k0s.cmd.Flags().StringVarP(&k0s.Opts.Version, "version", "v", k0sinstaller.DefaultK0sVersion, "Version of k0s to install")
	k0s.cmd.Flags().StringVar(&k0s.Opts.K0sctlVersion, "k0sctl-version", k0sinstaller.DefaultK0sctlVersion, "Version of k0sctl to use")
	k0s.cmd.Flags().StringVarP(&k0s.Opts.Package, "package", "p", "", "Package file (e.g. codesphere-v1.2.3-installer-lite.tar.gz) to load k0s from")
	k0s.cmd.Flags().StringVar(&k0s.Opts.InstallConfig, "install-config", "", "Path to Codesphere install-config file to generate the k0sctl config from")
	k0s.cmd.Flags().StringVar(&k0s.Opts.K0sctlConfig, "config", "", "Path to an existing k0sctl config to apply, e.g. created with 'oms init k0s-config'")
	k0s.cmd.Flags().StringVar(&k0s.Opts.SSHKeyPath, "ssh-key-path", "", "SSH private key path for remote installation")
	k0s.cmd.Flags().BoolVarP(&k0s.Opts.Force, "force", "f", false, "Force new download and installation")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.NoDownload, "no-download", false, "Skip downloading k0s binary")
	k0s.cmd.Flags().BoolVarP(&k0s.Opts.Yes, "yes", "y", false, "Overwrite an existing generated k0sctl config without asking")

	k0s.cmd.Flags().Int32Var(&k0s.Opts.MaxPods, "max-pods", k0sinstaller.DefaultMaxPods, "Maximum pods on a new single-node installation (requires --single)")
	k0s.cmd.Flags().IntVar(&k0s.Opts.NodeCIDRMaskSize, "node-cidr-mask-size", k0sinstaller.DefaultNodeCIDRMaskSize, "IPv4 pod subnet prefix length per node (requires --single)")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.Single, "single", false, "Install a single-node controller and worker on this machine")

	k0s.cmd.Flags().StringVar(&k0s.Opts.Vault, "vault", "", "Path to prod.vault.yaml to save the kubeconfig into (optional)")
	k0s.cmd.Flags().StringVar(&k0s.Opts.VaultPrivKey, "vault-priv-key", "", "Path to the age private key to decrypt the vault (optional, for SOPS-encrypted vaults)")
	k0s.cmd.Flags().StringVar(&k0s.Opts.VaultType, "vault-type", "sops", "Vault storage type (sops or plain)")

	k0s.cmd.MarkFlagsMutuallyExclusive("install-config", "max-pods")
	k0s.cmd.MarkFlagsMutuallyExclusive("install-config", "node-cidr-mask-size")
	k0s.cmd.MarkFlagsOneRequired("install-config", "config", "single")
	k0s.cmd.MarkFlagsMutuallyExclusive("install-config", "config", "single")

	for _, flag := range []string{"version", "package", "ssh-key-path", "no-download", "yes", "max-pods", "node-cidr-mask-size"} {
		k0s.cmd.MarkFlagsMutuallyExclusive("config", flag)
	}

	util.AddCmd(install, k0s.cmd)

	k0s.cmd.RunE = k0s.RunE
}

const vaultSecretNameKubeconfig = "kubeConfig"

// InstallK0s installs k0s with the given k0sctl config, or with one generated from the
// command options.
func (c *InstallK0sCmd) InstallK0s(ctx context.Context, pm installer.PackageManager, k0s k0sinstaller.Manager, k0sctl k0sinstaller.K0sctlManager) error {
	if err := c.FileWriter.MkdirAll(c.Env.GetOmsWorkdir(), 0755); err != nil {
		return fmt.Errorf("failed to create oms workdir: %w", err)
	}

	if c.Opts.Single {
		return c.installSingle(ctx, pm, k0s)
	}

	k0sctlConfigPath, err := c.getK0sctlConfigPath(pm, k0s)
	if err != nil {
		return err
	}

	k0sctlPath, err := c.downloadK0sctl(k0sctl)
	if err != nil {
		return err
	}

	if err := c.deployK0sCluster(k0sctl, k0sctlPath, k0sctlConfigPath); err != nil {
		return fmt.Errorf("failed to deploy k0s cluster: %w", err)
	}

	if c.Opts.Vault != "" {
		if err := c.saveKubeconfigToVault(k0sctl, k0sctlConfigPath, k0sctlPath); err != nil {
			return fmt.Errorf("failed to save kubeconfig to vault: %w", err)
		}
	}

	return nil
}

// getK0sctlConfigPath returns the k0sctl config given with --config, or generates one
// into the OMS workdir.
func (c *InstallK0sCmd) getK0sctlConfigPath(pm installer.PackageManager, k0s k0sinstaller.Manager) (string, error) {
	if c.Opts.K0sctlConfig != "" {
		if !c.FileWriter.Exists(c.Opts.K0sctlConfig) {
			return "", fmt.Errorf("k0sctl config '%s' does not exist", c.Opts.K0sctlConfig)
		}

		return c.Opts.K0sctlConfig, nil
	}

	generator := k0sinstaller.K0sctlConfigGenerator{
		Opts:       c.Opts.K0sctlConfigOpts,
		Verbose:    c.Opts.Verbose,
		Env:        c.Env,
		FileWriter: c.FileWriter,
		Overwrite:  c.Opts.Yes,
		Prompter:   c.Prompter,
	}

	path, err := generator.Generate(pm, k0s, "")
	if err != nil {
		return "", fmt.Errorf("failed to generate k0sctl config: %w", err)
	}

	return path, nil
}

func (c *InstallK0sCmd) downloadK0sctl(k0sctl k0sinstaller.K0sctlManager) (string, error) {
	log.Println("Downloading k0sctl...")

	k0sctlBinary, err := k0sctl.Download(c.Opts.K0sctlVersion, k0sinstaller.DownloadOptions{Force: c.Opts.Force})
	if err != nil {
		return "", fmt.Errorf("failed to download k0sctl: %w", err)
	}

	return k0sctlBinary.Path, nil
}

func (c *InstallK0sCmd) deployK0sCluster(k0sctl k0sinstaller.K0sctlManager, k0sctlPath string, k0sctlConfigPath string) error {
	log.Println("Applying k0sctl configuration to deploy k0s cluster...")

	if err := k0sctl.Apply(k0sctlConfigPath, k0sctlPath, c.Opts.Force); err != nil {
		return fmt.Errorf("failed to apply k0sctl config: %w", err)
	}

	log.Println("k0s cluster deployed successfully!")
	log.Printf("To manage your cluster, use: %s kubeconfig --config %s", k0sctlPath, k0sctlConfigPath)

	return nil
}

func (c *InstallK0sCmd) saveKubeconfigToVault(k0sctl k0sinstaller.K0sctlManager, k0sctlConfigPath, k0sctlPath string) error {
	log.Println("Retrieving kubeconfig from k0sctl for vault...")

	kubeconfigContent, err := k0sctl.GetKubeconfig(k0sctlConfigPath, k0sctlPath)
	if err != nil {
		return fmt.Errorf("failed to retrieve kubeconfig from k0sctl: %w", err)
	}

	kubeconfigContent = strings.TrimRight(kubeconfigContent, "\n\r")

	store, err := c.vaultStore()
	if err != nil {
		return err
	}

	vaultData, err := store.LoadOrCreate()
	if err != nil {
		return fmt.Errorf("failed to load vault: %w", err)
	}

	if vaultData.GetSecret(vaultSecretNameKubeconfig) != nil {
		log.Printf("Updating existing %s secret in vault", vaultSecretNameKubeconfig)
	}

	vaultData.SetSecret(files.SecretEntry{
		Name: vaultSecretNameKubeconfig,
		File: &files.SecretFile{
			Name:    vaultSecretNameKubeconfig,
			Content: kubeconfigContent,
		},
	})

	if err := store.Save(vaultData); err != nil {
		return fmt.Errorf("failed to save vault %s: %w", c.Opts.Vault, err)
	}

	log.Printf("Saved kubeconfig to %s", c.Opts.Vault)

	return nil
}

func (c *InstallK0sCmd) vaultStore() (vault.Vault, error) {
	vault, err := vault.NewFromString(c.Opts.VaultType, vault.Options{Path: c.Opts.Vault, AgeKey: c.Opts.VaultPrivKey})
	if err != nil {
		return nil, fmt.Errorf("failed to load vault: %w", err)
	}

	return vault, nil
}

const k0sControllerUnitPath = "/etc/systemd/system/k0scontroller.service"

// K0sControllerUnitInstalled reports whether `k0s install controller` already wrote the systemd unit
// at unitPath. k0s creates the unit empty and fills it shortly after, so an interrupted install can
// leave an empty or incomplete unit behind. A unit without an ExecStart= line is removed and reported
// as missing so the install is retried.
func (c *InstallK0sCmd) K0sControllerUnitInstalled(unitPath string) (bool, error) {
	content, err := c.FileWriter.ReadFile(unitPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("failed to inspect k0s service: %w", err)
	}

	if strings.Contains(string(content), "ExecStart=") {
		return true, nil
	}

	if err := c.FileWriter.Remove(unitPath); err != nil {
		return false, fmt.Errorf("failed to remove incomplete k0s service %s: %w", unitPath, err)
	}

	return false, nil
}

func (c *InstallK0sCmd) installSingle(ctx context.Context, pm installer.PackageManager, k0s k0sinstaller.Manager) error {
	if c.Opts.SSHKeyPath != "" || c.Opts.Vault != "" {
		return fmt.Errorf("--ssh-key-path and --vault are not supported with --single")
	}

	if os.Geteuid() != 0 {
		return fmt.Errorf("--single requires root privileges")
	}

	version, err := k0sinstaller.ResolveK0sVersion(k0s, c.Opts.Version)
	if err != nil {
		return fmt.Errorf("failed to resolve k0s version: %w", err)
	}

	path, err := c.getK0sBinaryPath(pm, k0s, version)
	if err != nil {
		return err
	}

	const installedPath = "/usr/local/bin/k0s"
	if path != "" && path != installedPath {
		stagedPath := installedPath + ".new"
		if out, err := exec.CommandContext(ctx, "install", "-m", "0755", path, stagedPath).CombinedOutput(); err != nil {
			return fmt.Errorf("failed to install k0s binary: %w: %s", err, strings.TrimSpace(string(out)))
		}

		if err := os.Rename(stagedPath, installedPath); err != nil {
			return fmt.Errorf("failed to activate k0s binary: %w", err)
		}
	}

	if _, err := os.Stat(installedPath); err != nil {
		return fmt.Errorf("k0s binary is unavailable at %s: %w", installedPath, err)
	}

	unitInstalled, err := c.K0sControllerUnitInstalled(k0sControllerUnitPath)
	if err != nil {
		return err
	}

	if !unitInstalled {
		if err := k0sinstaller.ConfigureSingleNodeMask(c.FileWriter, c.Opts.NodeCIDRMaskSize); err != nil {
			return fmt.Errorf("configure single-node pod subnet: %w", err)
		}

		// Not cancelled with the command: k0s writes the unit in many small writes, and on a terminal
		// Ctrl-C it already gets the terminal's SIGINT. A second one from the cancellation could stop
		// it mid-write and leave an incomplete unit. The step only takes a moment.
		installCtx := context.WithoutCancel(ctx)

		args := []string{"install", "controller", "--single", "--enable-worker", "--no-taints=true"}
		if c.Opts.MaxPods != k0sinstaller.DefaultMaxPods {
			args = append(args, fmt.Sprintf("--kubelet-extra-args=--max-pods=%d", c.Opts.MaxPods))
		}

		if out, err := exec.CommandContext(installCtx, installedPath, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("failed to install k0s controller: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}

	if err := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "k0scontroller").Run(); err != nil {
		if out, err := system.CommandContext(ctx, installedPath, "start").CombinedOutput(); err != nil {
			return fmt.Errorf("failed to start k0s: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}

	statusCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	readiness := k0sinstaller.NewReadinessClient(installedPath)
	if err := waitForK0sReady(statusCtx, 2*time.Second, readiness); err != nil {
		return fmt.Errorf("failed to wait for k0s installation: %w", err)
	}

	nodeCtx, cancelNodeWait := context.WithTimeout(ctx, 30*time.Minute)
	defer cancelNodeWait()

	node, err := waitForK0sNode(nodeCtx, 2*time.Second, readiness)
	if err != nil {
		return fmt.Errorf("failed to wait for k0s node registration: %w", err)
	}

	if out, err := exec.CommandContext(nodeCtx, installedPath, "kubectl", "wait", "--for=condition=Ready", node, "--timeout=30m").CombinedOutput(); err != nil {
		return fmt.Errorf("failed to wait for k0s node: %w: %s", err, strings.TrimSpace(string(out)))
	}

	kubeconfig, err := exec.CommandContext(ctx, installedPath, "kubeconfig", "admin").Output()
	if err != nil {
		return fmt.Errorf("failed to get k0s kubeconfig: %w", err)
	}

	kubeDir := "/root/.kube"
	if err := os.MkdirAll(kubeDir, 0700); err != nil {
		return fmt.Errorf("failed to create kubeconfig directory: %w", err)
	}

	if err := os.WriteFile(filepath.Join(kubeDir, "config"), kubeconfig, 0600); err != nil {
		return fmt.Errorf("failed to write kubeconfig: %w", err)
	}

	return nil
}

func waitForK0sNode(ctx context.Context, interval time.Duration, readiness k0sinstaller.ReadinessClient) (string, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastResult string

	for {
		out, err := readiness.Nodes(ctx)
		if err == nil {
			for _, node := range strings.Fields(string(out)) {
				if strings.HasPrefix(node, "node/") {
					return node, nil
				}
			}

			lastResult = "no nodes registered: " + strings.TrimSpace(string(out))
		} else {
			lastResult = fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(out)))
		}

		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w (last node query: %s)", ctx.Err(), lastResult)
		case <-ticker.C:
		}
	}
}

func waitForK0sReady(ctx context.Context, interval time.Duration, readiness k0sinstaller.ReadinessClient) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastStatus string

	for {
		out, err := readiness.Status(ctx)
		if err == nil {
			var state struct {
				Pid                         int
				Role                        string
				WorkerToAPIConnectionStatus struct {
					Success bool
					Message string
				}
			}
			if err = json.Unmarshal(out, &state); err == nil && state.Pid > 0 && state.Role == "controller" && state.WorkerToAPIConnectionStatus.Success {
				return nil
			}

			if err == nil {
				lastStatus = fmt.Sprintf("pid=%d role=%q apiReady=%t: %s", state.Pid, state.Role, state.WorkerToAPIConnectionStatus.Success, state.WorkerToAPIConnectionStatus.Message)
			}
		}

		if err != nil {
			lastStatus = fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(out)))
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last k0s status: %s)", ctx.Err(), lastStatus)
		case <-ticker.C:
		}
	}
}

func (c *InstallK0sCmd) getK0sBinaryPath(pm installer.PackageManager, k0s k0sinstaller.Manager, k0sVersion string) (string, error) {
	if c.Opts.NoDownload {
		return "", nil
	}

	if c.Opts.Package != "" {
		if err := pm.ExtractDependency("kubernetes/files/k0s", c.Opts.Force, c.Opts.Verbose); err != nil {
			return "", fmt.Errorf("failed to extract k0s from package: %w", err)
		}

		return pm.GetDependencyPath("kubernetes/files/k0s"), nil
	}

	k0sBinary, err := k0s.Download(k0sVersion, k0sinstaller.DownloadOptions{Force: c.Opts.Force})
	if err != nil {
		return "", fmt.Errorf("failed to download k0s: %w", err)
	}

	return k0sBinary.Path, nil
}
