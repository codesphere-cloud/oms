// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/util"
)

const (
	k0sctlBinaryName    = "k0sctl"
	k0sctlReleaseURL    = "https://github.com/k0sproject/k0sctl/releases/download"
	k0sctlReleaseAPIURL = "https://api.github.com/repos/k0sproject/k0sctl/releases/latest"
)

// DefaultK0sctlVersion is the currently verified k0sctl version. It mirrors
// DefaultK0sVersion in k0s.go: the pair is the version combination we test
// against, while users can override k0sctl via --k0sctl-version.
//
// renovate: datasource=github-releases depName=k0sproject/k0sctl
const DefaultK0sctlVersion = "v0.35.0"

// K0sctlManager downloads k0sctl and runs it to install, reset and access k0s clusters.
//
//mockery:generate: true
type K0sctlManager interface {
	GetLatestVersion() (string, error)
	Download(version string, opts DownloadOptions) (DownloadResult, error)
	Apply(configPath string, k0sctlPath string, force bool) error
	Reset(configPath string, k0sctlPath string) error
	GetKubeconfig(configPath string, k0sctlPath string) (string, error)
}

// K0sctl downloads k0sctl releases from GitHub into the OMS cache and runs k0sctl.
type K0sctl struct {
	Env            env.Env
	HTTP           portal.HTTP
	FileWriter     util.FileIO
	VersionCommand VersionCommand
	// Goos and Goarch are the platform oms runs on. The downloaded binary is always for
	// the installation platform, see installer.InstallGoos and installer.InstallGoarch.
	Goos   string
	Goarch string
	// ctx is the command context. The binaries started by this manager are interrupted with it.
	ctx context.Context
}

// NewK0sctl returns a K0sctl manager whose started binaries are interrupted once ctx is cancelled.
// HTTP requests are cancelled through hw, which carries its own context.
func NewK0sctl(ctx context.Context, hw portal.HTTP, env env.Env, fw util.FileIO) *K0sctl {
	return &K0sctl{
		Env:        env,
		HTTP:       hw,
		FileWriter: fw,
		Goos:       runtime.GOOS,
		Goarch:     runtime.GOARCH,
		ctx:        ctx,
	}
}

// context returns the manager's context, or a background context for one built without it.
func (k *K0sctl) context() context.Context {
	if k.ctx == nil {
		return context.Background()
	}

	return k.ctx
}

// GetLatestVersion returns the version of the latest k0sctl release.
func (k *K0sctl) GetLatestVersion() (string, error) {
	release, err := getGitHubRelease(k.HTTP, k0sctlReleaseAPIURL, "latest k0sctl release")
	if err != nil {
		return "", err
	}

	if release.TagName == "" {
		return "", fmt.Errorf("no tag_name found in GitHub API response")
	}

	return release.TagName, nil
}

// Download stores the Linux amd64 k0sctl binary of the requested version in the OMS cache
// dir and returns its path. It works on every host platform, so the binary can be prepared
// elsewhere and copied to the installation host. An empty version resolves to the latest release.
func (k *K0sctl) Download(version string, opts DownloadOptions) (DownloadResult, error) {
	cacheDir, err := ensureCacheDir(k.FileWriter, k.Env)
	if err != nil {
		return DownloadResult{}, err
	}

	if version == "" {
		version, err = k.GetLatestVersion()
		if err != nil {
			return DownloadResult{}, fmt.Errorf("failed to get latest version: %w", err)
		}

		io.Verbosef(!opts.Quiet, "Using latest k0sctl version: %s", version)
	}

	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}

	// The version is part of the name, so a host that cannot run the binary to ask for its
	// version still finds the right one in the cache.
	cachePath := filepath.Join(cacheDir, fmt.Sprintf("%s-%s", k0sctlBinaryName, version))

	binary := cachedBinary{
		name:             k0sctlBinaryName,
		path:             cachePath,
		requestedVersion: version,
		canRun:           canRunInstallBinaries(k.Goos, k.Goarch),
	}
	if binary.canReuse(k.context(), k.FileWriter, k.VersionCommand, opts) {
		return DownloadResult{Path: cachePath, Cached: true}, nil
	}

	assetName := fmt.Sprintf("%s-%s-%s", k0sctlBinaryName, installer.InstallGoos, installer.InstallGoarch)
	downloadURL := fmt.Sprintf("%s/%s/%s", k0sctlReleaseURL, version, assetName)

	logDownloadStart(fmt.Sprintf("k0sctl %s binary", version), downloadURL, opts)

	if err := downloadToPath(k.FileWriter, k.HTTP, cachePath, downloadURL, opts.NoProgress, 0755); err != nil {
		return DownloadResult{}, err
	}

	io.Verbosef(!opts.Quiet, "k0sctl downloaded successfully to %s", cachePath)

	return DownloadResult{Path: cachePath}, nil
}

// requireBinaryAndConfig checks that both the k0sctl binary and config exist,
// returning an error if either is missing.
func (k *K0sctl) requireBinaryAndConfig(configPath, k0sctlPath string) error {
	if !k.FileWriter.Exists(k0sctlPath) {
		return fmt.Errorf("k0sctl binary does not exist at '%s', please download first", k0sctlPath)
	}

	if !k.FileWriter.Exists(configPath) {
		return fmt.Errorf("k0sctl config does not exist at '%s'", configPath)
	}

	return nil
}

// Apply deploys the k0s cluster of the k0sctl config at configPath.
func (k *K0sctl) Apply(configPath string, k0sctlPath string, force bool) error {
	if err := k.requireBinaryAndConfig(configPath, k0sctlPath); err != nil {
		return err
	}

	args := []string{"apply", "--config", configPath}

	if force {
		args = append(args, "--force")
	}

	// Add debug flag for more verbose output
	args = append(args, "--debug")

	log.Printf("Running k0sctl apply with config: %s", configPath)

	// In its own process group, k0sctl gets a single SIGINT on cancellation and runs its clean-up. Sharing
	// oms' group, a terminal Ctrl-C would reach it twice, which k0sctl treats as a forced exit.
	err := util.RunCommandInOwnGroup(k.context(), k0sctlPath, args, "")
	if err != nil {
		return fmt.Errorf("k0sctl apply failed: %w", err)
	}

	log.Println("k0sctl apply completed successfully")

	return nil
}

// Reset removes k0s from all hosts of the k0sctl config at configPath. It does nothing
// if the k0sctl binary does not exist.
func (k *K0sctl) Reset(configPath string, k0sctlPath string) error {
	if !k.FileWriter.Exists(k0sctlPath) {
		return nil
	}

	if err := k.requireBinaryAndConfig(configPath, k0sctlPath); err != nil {
		return err
	}

	log.Println("Resetting k0s cluster using k0sctl...")

	args := []string{"reset", "--config", configPath, "--force"}

	err := util.RunCommandInOwnGroup(k.context(), k0sctlPath, args, "")
	if err != nil {
		return fmt.Errorf("k0sctl reset failed: %w", err)
	}

	log.Println("k0sctl reset completed successfully")

	return nil
}

// GetKubeconfig returns the admin kubeconfig of the k0s cluster of the k0sctl config at configPath.
func (k *K0sctl) GetKubeconfig(configPath string, k0sctlPath string) (string, error) {
	if err := k.requireBinaryAndConfig(configPath, k0sctlPath); err != nil {
		return "", err
	}

	args := []string{"kubeconfig", "--config", configPath}

	log.Println("Retrieving kubeconfig from k0sctl...")

	output, err := util.RunCommandWithOutput(k.context(), k0sctlPath, args, "")
	if err != nil {
		return "", fmt.Errorf("k0sctl kubeconfig failed: %w", err)
	}

	return output, nil
}
