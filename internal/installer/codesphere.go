// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/codesphere-cloud/oms/internal/system"
	"github.com/codesphere-cloud/oms/internal/util"
)

// KnownInstallerSteps mirrors SKIPPABLE_STEPS from private-cloud-installer.ts.
var KnownInstallerSteps = []string{
	"copy-dependencies",
	"extract-dependencies",
	"load-container-images",
	"sops",
	"docker",
	"postgres",
	"ceph",
	"kubernetes",
	SetUpClusterStep,
	CodesphereStep,
	MsBackendsStep,
}

// ArgoCDStep is the skip-step name for the dependency-phase ArgoCD pre-step.
const ArgoCDStep = "argocd"

// CodesphereStep is the skip-step name for deploying the Codesphere release.
const CodesphereStep = "codesphere"

// SetUpClusterStep is the skip-step name for setting up the cluster components.
const SetUpClusterStep = "set-up-cluster"

// MsBackendsStep is the skip-step name for installing the managed service backends.
const MsBackendsStep = "ms-backends"

// InfraSteps are run in Phase 1 (before ArgoCD) when --argocd is active.
var InfraSteps = []string{
	"copy-dependencies",
	"extract-dependencies",
	"load-container-images",
	"sops",
	"docker",
	"postgres",
	"ceph",
	"kubernetes",
}

// DependenciesSteps run in Phase 2 after infrastructure is ready.
var DependenciesSteps = []string{"copy-dependencies", "extract-dependencies", SetUpClusterStep, MsBackendsStep}

// PlatformSteps run in Phase 3 and install the Codesphere platform only.
var PlatformSteps = []string{"copy-dependencies", "extract-dependencies", CodesphereStep}

// CodesphereInstaller encapsulates the logic for running the private-cloud-installer.js script.
type CodesphereInstaller struct {
	// ConfigPath is the path to the Codesphere Private Cloud configuration YAML file.
	ConfigPath string
	// VaultPath is the path to the SOPS-encrypted vault file used for config templating.
	// When non-empty, the config is rendered as a template before use.
	VaultPath string
	// PrivKey is the path to the age/GPG private key used to decrypt the vault.
	PrivKey string
	// VaultType selects the vault backend that holds the kubeconfig.
	VaultType string
	// VaultSecretName is the source Secret used by the in-cluster database setup Job.
	VaultSecretName string
	// Force re-extracts the package even if the work directory already exists.
	Force bool
	// Verbose enables detailed package extraction output.
	Verbose bool
	// SkipSteps lists installer steps to skip within the active step set.
	SkipSteps []string
	// AllowedSteps restricts execution to a subset of KnownInstallerSteps.
	// When nil, all KnownInstallerSteps are used. Set to InfraSteps, DependenciesSteps,
	// or PlatformSteps for the split-phase commands.
	AllowedSteps []string
	// CodesphereOnly skips all dependency steps and only runs the Codesphere helm charts.
	CodesphereOnly bool
	// DirectConnection routes installer traffic directly to cluster nodes instead of
	// going through a bastion; requires network access to those nodes from the local machine.
	DirectConnection bool
	// AutoApprove suppresses the confirmation prompt before executing steps.
	AutoApprove bool
	// SkipImageBuilding skips the custom workspace image build-and-push step.
	// Set when a prior phase already built the images so they are not rebuilt redundantly.
	SkipImageBuilding bool
	// LocalComponents runs install-components.js on this host for the selected steps.
	LocalComponents bool
	LocalConfigDir  string
	// SkipChartDeploy sets up the Codesphere secrets and database, but leaves the chart to OMS,
	// which deploys it through ArgoCD.
	SkipChartDeploy bool
	// InstalledVersion is the Codesphere version ArgoCD last deployed, which the installer
	// migrates the database from. ArgoCD leaves no Helm release to read it from.
	InstalledVersion string
}

// Install validates the platform, extracts the package, builds any custom workspace images,
// and runs the private-cloud-installer.js script. Cancelling ctx interrupts the installer process.
func (ci *CodesphereInstaller) Install(ctx context.Context, pm PackageManager, cm ConfigManager, im system.ImageManager, goos, goarch string) error {
	if goos != "linux" || goarch != "amd64" {
		return fmt.Errorf("codesphere installation is only supported on Linux amd64. Current platform: %s/%s", goos, goarch)
	}

	config, err := ci.loadConfig(cm)
	if err != nil {
		return err
	}

	if !ci.HasExecutableSteps(config) {
		log.Println("No executable installer steps remain after applying skip configuration. Skipping installer run.")
		return nil
	}

	if err := ci.validatePublicIP(config); err != nil {
		return err
	}

	if err := ci.ExtractAndValidatePackage(pm); err != nil {
		return err
	}

	if err := ci.buildWorkspaceImages(pm, im, config); err != nil {
		return err
	}

	return ci.runInstaller(ctx, pm, config)
}

func (ci *CodesphereInstaller) loadConfig(cm ConfigManager) (files.RootConfig, error) {
	config, err := cm.ParseConfigYaml(ci.ConfigPath)
	if err != nil {
		return files.RootConfig{}, fmt.Errorf("failed to extract config.yaml: %w", err)
	}

	if err := validatePostgresServerAddress(config.Postgres); err != nil {
		return files.RootConfig{}, fmt.Errorf("invalid postgres configuration: %w", err)
	}

	ci.warnIfVaultDirDiffersFromSecretsDir(config)

	return config, nil
}

// validatePublicIP rejects deploying Codesphere without a reachable public IP for custom domains.
// Local component installs are exempt because local dev clusters cannot serve custom domains.
func (ci *CodesphereInstaller) validatePublicIP(config files.RootConfig) error {
	if ci.LocalComponents || !ci.executableInstallerSteps(config)[CodesphereStep] {
		return nil
	}

	if err := config.Codesphere.ValidateReachablePublicIP(); err != nil {
		return fmt.Errorf("invalid codesphere configuration: %w", err)
	}

	return nil
}

// IsStepSkipped reports whether step is present in persisted or CLI skip steps.
func IsStepSkipped(config files.RootConfig, skipSteps []string, step string) bool {
	skippedSteps := map[string]bool{}

	if config.Operations != nil {
		for _, skippedStep := range config.Operations.Skip {
			skippedSteps[skippedStep] = true
		}
	}

	for _, skippedStep := range skipSteps {
		skippedSteps[skippedStep] = true
	}

	return skippedSteps[step]
}

// ApplySkippedSteps marks known executable steps as skipped from persisted or CLI skip steps.
func ApplySkippedSteps(executableSteps map[string]bool, config files.RootConfig, skipSteps []string) {
	if config.Operations != nil {
		for _, step := range config.Operations.Skip {
			if _, ok := executableSteps[step]; ok {
				executableSteps[step] = false
			}
		}
	}

	for _, step := range skipSteps {
		if _, ok := executableSteps[step]; ok {
			executableSteps[step] = false
		}
	}
}

func (ci *CodesphereInstaller) warnIfVaultDirDiffersFromSecretsDir(config files.RootConfig) {
	if ci.VaultPath == "" || config.Secrets.BaseDir == "" {
		return
	}

	vaultDir, err := filepath.Abs(filepath.Dir(ci.VaultPath))
	if err != nil {
		log.Printf("Warning: failed to resolve vault directory for %s: %v", ci.VaultPath, err)
		return
	}

	secretsDir, err := filepath.Abs(config.Secrets.BaseDir)
	if err != nil {
		log.Printf("Warning: failed to resolve configured secrets baseDir %s: %v", config.Secrets.BaseDir, err)
		return
	}

	if vaultDir != secretsDir {
		log.Printf("Warning: config secrets.baseDir (%s) does not match the directory of --vault (%s)", secretsDir, vaultDir)
	}
}

func (ci *CodesphereInstaller) ExtractAndValidatePackage(pm PackageManager) error {
	if err := pm.Extract(ci.Force, ci.Verbose); err != nil {
		return fmt.Errorf("failed to extract package to workdir: %w", err)
	}

	foundFiles, err := ci.listPackageFiles(pm)
	if err != nil {
		return err
	}

	if !slices.Contains(foundFiles, "deps.tar.gz") {
		return fmt.Errorf("deps.tar.gz not found in package")
	}

	installerScript := "private-cloud-installer.js"
	if ci.LocalComponents {
		installerScript = "install-components.js"
	}

	if !slices.Contains(foundFiles, installerScript) {
		return fmt.Errorf("%s not found in package", installerScript)
	}

	if !slices.Contains(foundFiles, "node") {
		return fmt.Errorf("node executable not found in package")
	}

	if err := pm.ExtractDependency(bom.Filename, ci.Force, ci.Verbose); err != nil {
		return fmt.Errorf("failed to extract package to workdir: %w", err)
	}

	return nil
}

func (ci *CodesphereInstaller) listPackageFiles(pm PackageManager) ([]string, error) {
	packageDir := pm.GetWorkDir()
	if !pm.FileIO().Exists(packageDir) {
		return nil, fmt.Errorf("failed to list available files: work dir not found: %s", packageDir)
	}

	entries, err := pm.FileIO().ReadDir(packageDir)
	if err != nil {
		return nil, fmt.Errorf("failed to list available files: failed to read directory contents: %w", err)
	}

	log.Printf("Listing contents of %s", packageDir)

	foundFiles := []string{}

	for _, entry := range entries {
		filename := entry.Name()
		log.Printf("- %s", filename)
		foundFiles = append(foundFiles, filename)
	}

	return foundFiles, nil
}

func (ci *CodesphereInstaller) buildWorkspaceImages(pm PackageManager, im system.ImageManager, config files.RootConfig) error {
	if ci.SkipImageBuilding {
		return nil
	}

	for imageKey, imageConfig := range config.Codesphere.DeployConfig.Images {
		for flavorKey, flavor := range imageConfig.Flavors {
			if !shouldBuildWorkspaceImage(config, flavor) {
				continue
			}

			if err := ci.buildWorkspaceImage(pm, im, config, imageKey, flavorKey, flavor); err != nil {
				return err
			}
		}
	}

	return nil
}

func shouldBuildWorkspaceImage(config files.RootConfig, flavor files.FlavorConfig) bool {
	return flavor.Image.Dockerfile != "" && config.Registry != nil && config.Registry.Server != ""
}

func (ci *CodesphereInstaller) buildWorkspaceImage(
	pm PackageManager,
	im system.ImageManager,
	config files.RootConfig,
	imageKey string,
	flavorKey string,
	flavor files.FlavorConfig,
) error {
	bomRef := flavor.Image.BomRef
	dockerfile := flavor.Image.Dockerfile

	fullImageTag, err := pm.GetFullImageTag(bomRef)
	if err != nil {
		return fmt.Errorf("failed to get full image tag for %s: %w", bomRef, err)
	}

	rootImageName, version, err := splitImageTag(fullImageTag)
	if err != nil {
		return err
	}

	if err := ci.extractAndLoadRootImage(pm, im, rootImageName, dockerfile); err != nil {
		return err
	}

	if err := updateDockerfileFromStatement(pm, dockerfile, fullImageTag); err != nil {
		return err
	}

	buildTag := fmt.Sprintf("%s:%s", config.Registry.WorkspaceImage(imageKey, flavorKey), version)
	dockerfileName := filepath.Base(dockerfile)
	dockerfileDir := filepath.Dir(dockerfile)

	if err := im.BuildImage(dockerfileName, buildTag, dockerfileDir); err != nil {
		return fmt.Errorf("failed to build workspace image from Dockerfile %s: %w", dockerfile, err)
	}

	log.Printf("Pushing image to %s", buildTag)

	if err := im.PushImage(buildTag); err != nil {
		return fmt.Errorf("failed to push image %s: %w", buildTag, err)
	}

	return nil
}

func splitImageTag(fullImageTag string) (string, string, error) {
	parts := strings.Split(fullImageTag, ":")
	if len(parts) < 2 {
		return "", "", fmt.Errorf("invalid image tag format: %s", fullImageTag)
	}

	imageNameAndPath := parts[0]
	version := parts[1]

	return path.Base(imageNameAndPath), version, nil
}

func (ci *CodesphereInstaller) extractAndLoadRootImage(pm PackageManager, im system.ImageManager, rootImageName, dockerfile string) error {
	imagePath := filepath.Join("codesphere", "images", fmt.Sprintf("%s.tar", rootImageName))
	if err := pm.ExtractDependency(imagePath, ci.Force, ci.Verbose); err != nil {
		return fmt.Errorf("failed to extract root image %s: %w", imagePath, err)
	}

	extractedImagePath := pm.GetDependencyPath(imagePath)
	if err := im.LoadImage(extractedImagePath); err != nil {
		return fmt.Errorf("failed to load workspace image from Dockerfile %s: %w", dockerfile, err)
	}

	log.Printf("Loaded root image '%s'", extractedImagePath)

	return nil
}

func updateDockerfileFromStatement(pm PackageManager, dockerfile, fullImageTag string) error {
	dockerfileFile, err := pm.FileIO().Open(dockerfile)
	if err != nil {
		return fmt.Errorf("failed to open dockerfile %s: %w", dockerfile, err)
	}
	defer util.CloseFileIgnoreError(dockerfileFile)

	dockerfileManager := util.NewDockerfileManager()

	updatedContent, err := dockerfileManager.UpdateFromStatement(dockerfileFile, fullImageTag)
	if err != nil {
		return fmt.Errorf("failed to update FROM statement: %w", err)
	}

	if err := pm.FileIO().WriteFile(dockerfile, []byte(updatedContent), 0644); err != nil {
		return fmt.Errorf("failed to write updated dockerfile: %w", err)
	}

	log.Printf("Successfully updated FROM statement in %s to use %s", dockerfile, fullImageTag)

	return nil
}

func (ci *CodesphereInstaller) runInstaller(ctx context.Context, pm PackageManager, config files.RootConfig) error {
	if ci.LocalComponents {
		// TODO(nate): remove once ESO is persisted, i.e. no release without external secrets is left to roll back to.
		if err := ci.orphanExternalSecretsForCodesphereStep(ctx, config); err != nil {
			return err
		}

		return ci.runLocalComponents(ctx, pm, config)
	}

	nodePath := filepath.Join(pm.GetWorkDir(), "node")
	if err := os.Chmod(nodePath, 0755); err != nil {
		return fmt.Errorf("failed to make node executable: %w", err)
	}

	log.Printf("Using Node.js executable: %s", nodePath)
	log.Println("Starting private cloud installer script...")

	cmdArgs, err := ci.installerCommandArgs(ctx, pm, config)
	if err != nil {
		return err
	}

	// TODO(nate): remove once ESO is persisted, i.e. no release without external secrets is left to roll back to.
	if err := ci.orphanExternalSecretsForCodesphereStep(ctx, config); err != nil {
		return err
	}

	cmd := system.CommandContext(ctx, nodePath, cmdArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	log.Printf("Running private cloud installer command: %s", shellQuotedCommand(append([]string{nodePath}, cmdArgs...)...))

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to run installer script: %w", err)
	}

	log.Println("Private cloud installer script finished.")

	return nil
}

// orphanExternalSecretsForCodesphereStep runs after validation and confirmation, so an aborted
// install leaves the ExternalSecrets in place.
//
// TODO(nate): remove once ESO is persisted, i.e. no release without external secrets is left to roll back to.
func (ci *CodesphereInstaller) orphanExternalSecretsForCodesphereStep(ctx context.Context, config files.RootConfig) error {
	if !ci.executableInstallerSteps(config)[CodesphereStep] {
		return nil
	}

	if err := OrphanCodesphereExternalSecrets(ctx, ci.VaultPath, ci.PrivKey, ci.VaultType, config); err != nil {
		return fmt.Errorf("failed to hand the Codesphere Secrets over to Helm: %w", err)
	}

	return nil
}

func (ci *CodesphereInstaller) runLocalComponents(ctx context.Context, pm PackageManager, config files.RootConfig) error {
	bundleDir, err := filepath.Abs(pm.GetWorkDir())
	if err != nil {
		return fmt.Errorf("failed to resolve installer bundle path: %w", err)
	}

	configDir, err := filepath.Abs(ci.LocalConfigDir)
	if err != nil {
		return fmt.Errorf("failed to resolve local config directory: %w", err)
	}

	privKey, err := filepath.Abs(ci.PrivKey)
	if err != nil {
		return fmt.Errorf("failed to resolve private key path: %w", err)
	}

	components := map[string]string{SetUpClusterStep: "setUpCluster", CodesphereStep: "codesphere", MsBackendsStep: "msBackends"}

	selected := ci.executableInstallerSteps(config)
	for _, step := range []string{SetUpClusterStep, CodesphereStep, MsBackendsStep} {
		if !selected[step] {
			continue
		}

		if step == CodesphereStep && config.InCluster() {
			if err := ci.runDatabaseSetupJob(ctx, pm, config); err != nil {
				return fmt.Errorf("set up the Codesphere database: %w", err)
			}
		}

		args := []string{filepath.Join(bundleDir, "install-components.js"),
			"--component", components[step], "--configDir", configDir,
			"--dependenciesDir", filepath.Join(bundleDir, "deps"),
			"--config", ci.ConfigPath, "--privKey", privKey}
		if step == CodesphereStep {
			args = append(args, ci.argoCDHandoverArgs()...)
		}

		cmd := system.CommandContext(ctx, filepath.Join(bundleDir, "node"), args...)

		cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("install-components.js --component %s failed: %w", components[step], err)
		}
	}

	return nil
}

func (ci *CodesphereInstaller) installerCommandArgs(ctx context.Context, pm PackageManager, config files.RootConfig) ([]string, error) {
	installerPath := filepath.Join(pm.GetWorkDir(), "private-cloud-installer.js")
	archivePath := filepath.Join(pm.GetWorkDir(), "deps.tar.gz")
	cmdArgs := []string{installerPath, "--archive", archivePath, "--config", ci.ConfigPath, "--privKey", ci.PrivKey}

	executableSteps := ci.executableInstallerSteps(config)

	for _, step := range KnownInstallerSteps {
		if _, ok := executableSteps[step]; !ok {
			cmdArgs = append(cmdArgs, "--skipStep", step)
		}
	}

	executedSteps := []string{}

	for step, executed := range executableSteps {
		if !executed {
			cmdArgs = append(cmdArgs, "--skipStep", step)
		} else {
			executedSteps = append(executedSteps, step)
		}
	}

	sort.Strings(executedSteps)

	prompter := prompt.NewPrompter(ctx, !ci.AutoApprove)

	msg := fmt.Sprintf("The following steps will be executed: %s. Type \"yes\" to continue.", strings.Join(executedSteps, ", "))
	if prompter.String(msg, "yes") != "yes" {
		return nil, fmt.Errorf("installation aborted")
	}

	if ci.CodesphereOnly {
		cmdArgs = append(cmdArgs, "--codesphereOnly")
	}

	if ci.DirectConnection {
		cmdArgs = append(cmdArgs, "--directConnection")
	}

	return append(cmdArgs, ci.argoCDHandoverArgs()...), nil
}

func (ci *CodesphereInstaller) argoCDHandoverArgs() []string {
	args := []string{}
	if ci.SkipChartDeploy {
		args = append(args, "--skipChartDeploy")
	}

	if ci.InstalledVersion != "" {
		args = append(args, "--installedVersion", ci.InstalledVersion)
	}

	return args
}

func (ci *CodesphereInstaller) executableInstallerSteps(config files.RootConfig) map[string]bool {
	executableSteps := map[string]bool{}
	for _, step := range KnownInstallerSteps {
		executableSteps[step] = len(ci.AllowedSteps) == 0
	}

	if len(ci.AllowedSteps) > 0 {
		for _, step := range ci.AllowedSteps {
			executableSteps[step] = true
		}
	}

	ApplySkippedSteps(executableSteps, config, ci.SkipSteps)

	// Installer-lite packages contain no image archives; registries are populated separately.
	executableSteps["load-container-images"] = false

	return executableSteps
}

// ExecutableSteps returns the sorted installer steps that remain after allowlist and skip filtering.
func (ci *CodesphereInstaller) ExecutableSteps(config files.RootConfig) []string {
	executableSteps := ci.executableInstallerSteps(config)

	steps := make([]string, 0, len(executableSteps))
	for _, step := range KnownInstallerSteps {
		if executableSteps[step] {
			steps = append(steps, step)
		}
	}

	return steps
}

// HasExecutableSteps reports whether at least one installer step remains after applying skips.
func (ci *CodesphereInstaller) HasExecutableSteps(config files.RootConfig) bool {
	return len(ci.ExecutableSteps(config)) > 0
}

func shellQuotedCommand(args ...string) string {
	quotedArgs := make([]string, 0, len(args))
	for _, arg := range args {
		quotedArgs = append(quotedArgs, strconv.Quote(arg))
	}

	return strings.Join(quotedArgs, " ")
}
