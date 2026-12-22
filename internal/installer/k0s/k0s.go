// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package k0s downloads k0s and k0sctl and generates and applies their configuration
// to install k0s on the nodes of a Codesphere install-config.
package k0s

import (
	"context"
	"fmt"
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
	// DefaultMaxPods matches the kubelet default.
	DefaultMaxPods = 110
	// DefaultK0sVersion is the k0s version installed unless another one is requested.
	DefaultK0sVersion = "v1.36.8+k0s.0"
	k0sReleaseURL     = "https://github.com/k0sproject/k0s/releases/download"
	k0sReleaseAPIURL  = "https://api.github.com/repos/k0sproject/k0s/releases/tags"
	k0sBinaryName     = "k0s"
)

// SingleNodeInstallArgs builds the k0s command that creates the systemd unit.
func SingleNodeInstallArgs(maxPods int32) []string {
	args := []string{"install", "controller", "--single", "--enable-worker", "--no-taints=true"}
	if maxPods != DefaultMaxPods {
		args = append(args, fmt.Sprintf("--kubelet-extra-args=--max-pods=%d", maxPods))
	}

	return args
}

// Manager resolves k0s versions and downloads the k0s binary and airgap bundle.
//
//mockery:generate: true
type Manager interface {
	GetLatestVersion() (string, error)
	Download(version string, opts DownloadOptions) (DownloadResult, error)
	DownloadAirgapBundle(version, path string, opts DownloadOptions) (DownloadResult, error)
}

// K0s downloads k0s releases from GitHub into the OMS cache.
type K0s struct {
	Env            env.Env
	HTTP           portal.HTTP
	FileWriter     util.FileIO
	VersionCommand VersionCommand
	// Goos and Goarch are the platform oms runs on. The downloaded artifacts are always
	// for the installation platform, see installer.InstallGoos and installer.InstallGoarch.
	Goos   string
	Goarch string
	// ctx is the command context. The binaries started by this manager are interrupted with it.
	ctx context.Context
}

// NewK0s returns a K0s manager whose started binaries are interrupted once ctx is cancelled.
// HTTP requests are cancelled through hw, which carries its own context.
func NewK0s(ctx context.Context, hw portal.HTTP, env env.Env, fw util.FileIO) Manager {
	return &K0s{
		Env:        env,
		HTTP:       hw,
		FileWriter: fw,
		Goos:       runtime.GOOS,
		Goarch:     runtime.GOARCH,
		ctx:        ctx,
	}
}

// context returns the manager's context, or a background context for one built without it.
func (k *K0s) context() context.Context {
	if k.ctx == nil {
		return context.Background()
	}

	return k.ctx
}

// GetLatestVersion returns the current stable k0s version.
func (k *K0s) GetLatestVersion() (string, error) {
	versionBytes, err := k.HTTP.Get("https://docs.k0sproject.io/stable.txt")
	if err != nil {
		return "", fmt.Errorf("failed to fetch version info: %w", err)
	}

	version := strings.TrimSpace(string(versionBytes))
	if version == "" {
		return "", fmt.Errorf("version info is empty, cannot proceed with download")
	}

	return version, nil
}

// Download downloads the Linux amd64 k0s binary of the specified version to the OMS cache
// dir. It works on every host platform, so the binary can be prepared elsewhere and copied
// to the installation host.
func (k *K0s) Download(version string, opts DownloadOptions) (DownloadResult, error) {
	cacheDir, err := ensureCacheDir(k.FileWriter, k.Env)
	if err != nil {
		return DownloadResult{}, err
	}

	assetName := fmt.Sprintf("%s-%s-%s", k0sBinaryName, version, installer.InstallGoarch)

	cachePath := filepath.Join(cacheDir, assetName)

	binary := cachedBinary{
		name:             k0sBinaryName,
		path:             cachePath,
		requestedVersion: version,
		canRun:           canRunInstallBinaries(k.Goos, k.Goarch),
	}
	if binary.canReuse(k.context(), k.FileWriter, k.VersionCommand, opts) {
		return DownloadResult{Path: cachePath, Cached: true}, nil
	}

	if opts.CacheOnly {
		return DownloadResult{}, fmt.Errorf("k0s %s not found in OMS cache at '%s', download it first with 'oms download k0s --version %s'", version, cachePath, version)
	}

	downloadURL := fmt.Sprintf("%s/%s/%s", k0sReleaseURL, version, assetName)

	logDownloadStart(fmt.Sprintf("k0s %s binary", version), downloadURL, opts)

	if err := downloadToPath(k.FileWriter, k.HTTP, cachePath, downloadURL, opts.NoProgress, 0755); err != nil {
		return DownloadResult{}, err
	}

	io.Verbosef(!opts.Quiet, "k0s binary downloaded and made executable at '%s'", cachePath)

	return DownloadResult{Path: cachePath}, nil
}
