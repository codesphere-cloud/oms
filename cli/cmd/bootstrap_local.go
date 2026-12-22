// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	stdio "io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	csio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/bootstrap"
	"github.com/codesphere-cloud/oms/internal/bootstrap/gcp"
	"github.com/codesphere-cloud/oms/internal/bootstrap/local"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/prompt"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	rookcephv1 "github.com/rook/rook/pkg/apis/ceph.rook.io/v1"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"
	gwv1 "sigs.k8s.io/gateway-api/apis/v1"
	gwalpha "sigs.k8s.io/gateway-api/apis/v1alpha2"
)

// BootstrapLocalCmd implements the bootstrap-local command.
type BootstrapLocalCmd struct {
	cmd           *cobra.Command
	Opts          *util.GlobalOptions
	CodesphereEnv *local.CodesphereEnvironment
	Yes           bool
	StepTimer     bool
	// Experiments backs the deprecated --experiments flag; its values
	// are folded into the internal bucket for backwards compatibility.
	experiments []string
}

// RunE executes the bootstrap-local command.
func (c *BootstrapLocalCmd) RunE(_ *cobra.Command, _ []string) error {
	err := c.BootstrapLocal()
	if err != nil {
		return fmt.Errorf("failed to bootstrap: %w", err)
	}

	return nil
}

// AddBootstrapLocalCmd adds the local bootstrap command to parent.
func AddBootstrapLocalCmd(parent *cobra.Command, opts *util.GlobalOptions) {
	bootstrapLocalCmd := BootstrapLocalCmd{
		cmd: &cobra.Command{
			Use:   "bootstrap-local",
			Short: "Bootstrap a local Codesphere environment",
			Long: csio.Long(`Bootstraps a local Codesphere environment using a single Linux x86_64 Kubernetes cluster.
				Rook/Ceph or a local CSI provisioner provides storage, and CNPG is used for the PostgreSQL database.
				For local setups, use Minikube with a virtual machine on Linux.
				Not for production use.

				Environment variables:
				  OMS_REGISTRY_PASSWORD  Registry password/token; prompts when unset.
				  OMS_GIT_PASSWORD       Optional Git password/token for ArgoCD repository access.
				  OMS_PORTAL_API_KEY     OMS portal API key for installer downloads with --install-version.
				  OMS_PORTAL_API         Portal API URL (default: https://oms-portal.codesphere.com/api).
				  OMS_WORKDIR            Installer working directory (default: ` + env.DefaultOmsWorkdir + `).
				  KUBECONFIG             Kubeconfig file(s); uses the current context (default: ~/.kube/config).
				  HELM_DRIVER            Helm release storage driver (default: secret).
				  XDG_CONFIG_HOME       Overrides the config directory searched for sops/age/keys.txt.`),
		},
		Opts:          opts,
		CodesphereEnv: &local.CodesphereEnvironment{},
	}

	flags := bootstrapLocalCmd.cmd.Flags()
	flags.BoolVar(&bootstrapLocalCmd.StepTimer, util.TimerFlag, false, util.ShowStepDurationHelp)
	// Installer
	flags.BoolVarP(&bootstrapLocalCmd.Yes, "yes", "y", false, "Auto-approve the local bootstrapping warning prompt")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.InstallVersion, "install-version", "", "Codesphere version to install (downloaded from the OMS portal)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.InstallHash, "install-hash", "", "Optional Codesphere package hash used to select a specific build")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.InstallLocal, "install-local", "", "Path to a local installer package (tar.gz or unpacked directory)")
	// Registry
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.RegistryUser, "registry-user", "", "Custom Registry username")

	// Codesphere Environment
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.BaseDomain, "base-domain", "cs.local", "Base domain for Codesphere")
	flags.StringArrayVar(&bootstrapLocalCmd.CodesphereEnv.InternalFlags, "internal-flags", gcp.DefaultInternalFlags, "Internal flags to enable in Codesphere installation (optional)")
	flags.StringArrayVar(&bootstrapLocalCmd.experiments, "experiments", []string{}, "Deprecated: use --internal-flags instead. Values are added to the internal flags.")
	_ = flags.MarkDeprecated("experiments", "use --internal-flags instead")
	flags.StringArrayVar(&bootstrapLocalCmd.CodesphereEnv.PreviewFlags, "preview-flags", gcp.DefaultPreviewFlags, "Preview flags to enable in Codesphere installation (optional)")
	flags.StringArrayVar(&bootstrapLocalCmd.CodesphereEnv.FeatureFlags, "feature-flags", gcp.DefaultFeatureFlags, "Feature flags to enable in Codesphere installation (optional)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.Profile, "profile", installer.ProfileDev, "Profile to apply to the install config like resources (supported: dev, minimal, prod)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.StorageEngine, "storage-engine", local.StorageEngineRookCeph, "Storage engine (supported: rook-ceph, local)")
	flags.BoolVar(&bootstrapLocalCmd.CodesphereEnv.K0s, "k0s", false, "Use k0s-specific configuration (required to deploy to k0s clusters)")
	flags.BoolVar(&bootstrapLocalCmd.CodesphereEnv.CodesphereViaArgoCD, "codesphere-via-argocd", false, "Deploy Codesphere through the cs-applications ArgoCD app of apps instead of Helm")
	flags.BoolVar(&bootstrapLocalCmd.CodesphereEnv.MergedGateway, "merged-gateway", false, "Serve platform, workspace and SSH traffic with one Envoy proxy on a non-confidential single-node k0s installation")
	flags.BoolVar(&bootstrapLocalCmd.CodesphereEnv.ExposeShared, "expose-shared", false, "Expose both Envoy Gateways and the SSH workspace proxy through one edge Gateway (single-node k0s)")
	bootstrapLocalCmd.cmd.MarkFlagsMutuallyExclusive("merged-gateway", "expose-shared")

	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.ServiceCIDR, "service-cidr", "", "Service CIDR of the Kubernetes cluster. If not specified, OMS will try to determine it.")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.PodCIDR, "pod-cidr", "", "Service CIDR of the Kubernetes cluster. If not specified, OMS will try to determine it.")

	// Config
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.InstallDir, "install-dir", ".installer", "Directory for config, secrets, and bundle files")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.InstallConfigPath, "install-config", "", "Path to install config file (default: <install-dir>/config.yaml)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.SecretsFilePath, "secrets-file", "", "Path to secrets file (default: <install-dir>/prod.vault.yaml)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.AgeKey, "age-key", "", "Path to the age private key (required for sops unless SOPS_AGE_KEY or SOPS_AGE_KEY_FILE is set)")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.CephDeviceFilter, "ceph-device-filter", "", "Regular expression selecting Ceph block devices by name")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.CephDevicePathFilter, "ceph-device-path-filter", "", "Regular expression selecting Ceph block devices by path")
	flags.StringVar(&bootstrapLocalCmd.CodesphereEnv.RegistryURL, "registry-url", local.DefaultRegistryURL, "Registry host with optional port and repository path, without a scheme; prerequisite charts use this registry unless additionalRegistries configures the codesphere registry")
	bootstrapLocalCmd.cmd.RunE = bootstrapLocalCmd.RunE

	util.MarkFlagRequired(bootstrapLocalCmd.cmd, "registry-user")

	util.AddCmd(parent, bootstrapLocalCmd.cmd)
}

// BootstrapLocal validates the input and prerequisites and bootstraps Codesphere on the current Kubernetes cluster.
func (c *BootstrapLocalCmd) BootstrapLocal() error {
	if err := validateLocalStorageEngine(c.CodesphereEnv.StorageEngine); err != nil {
		return err
	}

	ctx := c.cmd.Context()
	if err := c.ConfirmLocalBootstrapWarning(ctx); err != nil {
		return err
	}

	if err := c.resolveRegistryPassword(ctx); err != nil {
		return err
	}

	// Resolve install-config and secrets-file defaults from install-dir.
	if c.CodesphereEnv.InstallConfigPath == "" {
		c.CodesphereEnv.InstallConfigPath = filepath.Join(c.CodesphereEnv.InstallDir, "config.yaml")
	}

	if c.CodesphereEnv.SecretsFilePath == "" {
		c.CodesphereEnv.SecretsFilePath = filepath.Join(c.CodesphereEnv.InstallDir, "prod.vault.yaml")
	}

	// Ensure the install directory exists.
	if err := os.MkdirAll(c.CodesphereEnv.InstallDir, 0755); err != nil {
		return fmt.Errorf("failed to create install directory %s: %w", c.CodesphereEnv.InstallDir, err)
	}

	if err := c.ValidatePrerequisites(ctx); err != nil {
		return err
	}

	if c.cmd.Flags().Changed("experiments") {
		if c.cmd.Flags().Changed("internal-flags") {
			log.Printf("Warning: both --experiments and --internal-flags were set; ignoring deprecated --experiments values %v", c.experiments)
		} else {
			c.CodesphereEnv.InternalFlags = c.experiments
		}
	}

	stlog := bootstrap.NewStepLogger(false, bootstrap.WithTimer(c.StepTimer))
	defer stlog.PrintSummary()

	fw := intutil.NewFilesystemWriter()

	var err error

	c.CodesphereEnv.AgeKey, err = util.ResolveVaultAgeKey(fw, c.CodesphereEnv.SecretsFilePath, c.CodesphereEnv.AgeKey, false)
	if err != nil {
		return fmt.Errorf("failed to open vault %s: %w", c.CodesphereEnv.SecretsFilePath, err)
	}

	icg, err := installer.NewAutoInstallConfigManager(c.CodesphereEnv.AgeKey)
	if err != nil {
		return fmt.Errorf("failed to initialize config manager: %w", err)
	}

	kubeClient, restConfig, err := c.GetKubeClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to initialize Kubernetes client: %w", err)
	}

	helmClient, err := installer.NewHelmClientWithRESTConfig("codesphere", restConfig)
	if err != nil {
		return fmt.Errorf("failed to initialize Helm client: %w", err)
	}

	c.CodesphereEnv.StorageEngineExplicit = c.cmd.Flags().Changed("storage-engine")
	bs := local.NewBootstrapper(ctx, stlog, kubeClient, restConfig, fw, icg, helmClient, c.CodesphereEnv, c.Opts.Verbose)

	if err := bs.Bootstrap(); err != nil {
		return fmt.Errorf("failed to bootstrap local cluster: %w", err)
	}

	return nil
}

func validateLocalStorageEngine(engine string) error {
	switch engine {
	case local.StorageEngineRookCeph, local.StorageEngineLocal:
		return nil
	default:
		return fmt.Errorf("unsupported storage engine %q (supported: %s, %s)", engine, local.StorageEngineRookCeph, local.StorageEngineLocal)
	}
}

func (c *BootstrapLocalCmd) resolveRegistryPassword(ctx context.Context) error {
	if pw := os.Getenv("OMS_REGISTRY_PASSWORD"); len(pw) != 0 {
		c.CodesphereEnv.RegistryPassword = pw
		return nil
	}

	fmt.Print("Registry password: ")

	pw, err := prompt.ReadPassword(ctx, prompt.OSTerminal{}, int(os.Stdin.Fd()))

	fmt.Println()

	if err != nil {
		return fmt.Errorf("failed to read registry password: %w", err)
	}

	if len(pw) == 0 {
		return fmt.Errorf("registry password is required; set OMS_REGISTRY_PASSWORD or enter it when prompted")
	}

	c.CodesphereEnv.RegistryPassword = string(pw)

	return nil
}

// ConfirmLocalBootstrapWarning asks the operator to confirm the local bootstrap, unless --yes is set.
func (c *BootstrapLocalCmd) ConfirmLocalBootstrapWarning(ctx context.Context) error {
	if c.CodesphereEnv.StorageEngine != local.StorageEngineLocal {
		fmt.Println(csio.Long(`
		############################################################
		# Local Bootstrap Warning                                  #
		############################################################
		#
		# Codesphere local bootstrap is for testing only.
		#
		# Currently supported:
		# - One Kubernetes cluster with Linux x86_64 nodes only
		# - Kubernetes Cluster on Linux with a VM and an extra disk for Rook/Ceph
		#   (use --k0s flag for k0s specific configuration)
		#
		# Not supported:
		# - Minikube on macOS
		#
		# Never run Rook directly on your host system; local disks may be consumed.
		#
		# Recommended command:
		#   minikube start --disk-size=40g --extra-disks=1 --driver kvm2
		############################################################
	`))
	} else {
		fmt.Println("Codesphere local bootstrap is for testing only. The local CSI provisioner stores workspace data on cluster nodes.")
	}

	if c.Yes {
		return nil
	}

	fmt.Print("\nType 'yes' to continue: ")

	reader := bufio.NewReader(prompt.NewContextReader(ctx, os.Stdin))

	input, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, stdio.EOF) {
		return fmt.Errorf("failed to read confirmation: %w", err)
	}

	if strings.TrimSpace(strings.ToLower(input)) != "yes" {
		return fmt.Errorf("aborted: type 'yes' to continue or pass --yes")
	}

	return nil
}

// GetKubeClient creates a controller-runtime client and REST config for the current Kubernetes context.
func (c *BootstrapLocalCmd) GetKubeClient(_ context.Context) (ctrlclient.Client, *rest.Config, error) {
	kubeConfig, err := ctrlconfig.GetConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load Kubernetes config: %w", err)
	}

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add Kubernetes core scheme: %w", err)
	}

	if err := cnpgv1.AddToScheme(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add CloudNativePG scheme: %w", err)
	}

	if err := rookcephv1.AddToScheme(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add Rook Ceph scheme: %w", err)
	}

	if err := argov1alpha1.AddToScheme(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add ArgoCD scheme: %w", err)
	}

	if err := gwv1.Install(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add Gateway API scheme: %w", err)
	}

	if err := gwalpha.Install(scheme); err != nil {
		return nil, nil, fmt.Errorf("failed to add experimental Gateway API scheme: %w", err)
	}

	kubeClient, err := ctrlclient.New(kubeConfig, ctrlclient.Options{Scheme: scheme})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to initialize Kubernetes client: %w", err)
	}

	return kubeClient, kubeConfig, nil
}

// ValidatePrerequisites checks that the Kubernetes cluster and the required encryption tools are available.
func (c *BootstrapLocalCmd) ValidatePrerequisites(ctx context.Context) error {
	if err := c.ValidateKubernetesCluster(ctx); err != nil {
		return err
	}

	if err := c.ValidateEncryptionTools(); err != nil {
		return err
	}

	return nil
}

// ValidateKubernetesCluster checks that the current Kubernetes cluster is reachable and has nodes.
func (c *BootstrapLocalCmd) ValidateKubernetesCluster(ctx context.Context) error {
	kubeClient, _, err := c.GetKubeClient(ctx)
	if err != nil {
		return err
	}

	nodeList := &corev1.NodeList{}
	if err := kubeClient.List(ctx, nodeList); err != nil {
		return fmt.Errorf("failed to list Kubernetes nodes: %w", err)
	}

	if len(nodeList.Items) == 0 {
		return fmt.Errorf("connected to Kubernetes cluster but no nodes are available")
	}

	return nil
}

// ValidateEncryptionTools checks that sops and age are installed.
func (c *BootstrapLocalCmd) ValidateEncryptionTools() error {
	if _, err := exec.LookPath("sops"); err != nil {
		return fmt.Errorf("sops binary not found in PATH; install it with: brew install sops")
	}

	if _, err := exec.LookPath("age-keygen"); err != nil {
		return fmt.Errorf("age binary not found in PATH (age-keygen missing); install it with: brew install age")
	}

	return nil
}
