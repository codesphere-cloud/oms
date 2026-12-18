// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/util"
)

// canRunInstallBinaries reports whether binaries built for the installation platform
// can be executed on a host with the given goos and goarch.
func canRunInstallBinaries(goos, goarch string) bool {
	return goos == installer.InstallGoos && goarch == installer.InstallGoarch
}

// DownloadOptions configures how oms fetches an artifact from a remote release
// into the OMS cache.
type DownloadOptions struct {
	// Force downloads the artifact even when a matching cached copy exists.
	Force bool
	// Quiet suppresses informational output such as cache hits and download sources.
	Quiet bool
	// NoProgress suppresses the download progress bar.
	NoProgress bool
	// CacheOnly fails instead of downloading when no matching cached copy exists.
	CacheOnly bool
}

// DownloadResult describes an artifact that is available locally after a download request.
type DownloadResult struct {
	// Path is the local path of the artifact.
	Path string
	// Cached is true when an existing local copy was reused instead of being downloaded.
	Cached bool
}

// githubReleaseAsset is a single downloadable asset of a GitHub release.
type githubReleaseAsset struct {
	Name string `json:"name"`
}

// githubRelease is the subset of the GitHub release API response that oms uses.
type githubRelease struct {
	TagName string               `json:"tag_name"`
	Assets  []githubReleaseAsset `json:"assets"`
}

// getGitHubRelease fetches the GitHub release at url and decodes it. subject names
// the release in error messages.
func getGitHubRelease(h portal.HTTP, url, subject string) (*githubRelease, error) {
	responseBody, err := h.Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s: %w", subject, err)
	}

	var release githubRelease
	if err := json.Unmarshal(responseBody, &release); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", subject, err)
	}

	return &release, nil
}

func ensureCacheDir(fw util.FileIO, environment env.Env) (string, error) {
	cacheDir, err := environment.GetOmsCacheDir()
	if err != nil {
		return "", fmt.Errorf("failed to determine cache directory: %w", err)
	}

	if err := fw.MkdirAll(cacheDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create cache directory %s: %w", cacheDir, err)
	}

	return cacheDir, nil
}

// VersionCommand reads the raw output of a cached binary's version command.
//
//mockery:generate: true
type VersionCommand interface {
	Output(ctx context.Context, binaryPath string) (string, error)
}

type localVersionCommand struct{}

func (localVersionCommand) Output(ctx context.Context, binaryPath string) (string, error) {
	output, err := util.RunCommandWithOutput(ctx, binaryPath, []string{"version"}, "")
	if err != nil {
		return "", fmt.Errorf("run version command: %w", err)
	}

	return output, nil
}

// reuseCachedBinary reports whether the cached binary at cachePath exists, matches
// requestedVersion and opts do not force a fresh download. A host that cannot run the
// binary cannot ask it for its version, so there the version in the cache file name is
// trusted.
func reuseCachedBinary(ctx context.Context, fw util.FileIO, command VersionCommand, cachePath, requestedVersion, name string, canRun bool, opts DownloadOptions) bool {
	if !fw.Exists(cachePath) || opts.Force {
		return false
	}

	if !canRun {
		io.Verbosef(!opts.Quiet, "Using cached %s %s at %s", name, requestedVersion, cachePath)

		return true
	}

	cachedVersion, versionErr := localBinaryVersion(ctx, command, cachePath)
	if versionErr == nil && cachedVersion == requestedVersion {
		io.Verbosef(!opts.Quiet, "Using cached %s %s at %s", name, requestedVersion, cachePath)

		return true
	}

	if versionErr != nil {
		io.Verbosef(!opts.Quiet, "Replacing cached %s: version could not be determined: %v", name, versionErr)
	} else {
		io.Verbosef(!opts.Quiet, "Replacing cached %s %s: requested version %s", name, cachedVersion, requestedVersion)
	}

	return false
}

// logDownloadStart announces the download of subject, so the progress bar that follows
// can be attributed to it. The source URL is only shown unless opts are quiet.
func logDownloadStart(subject, downloadURL string, opts DownloadOptions) {
	log.Printf("Downloading %s", subject)
	io.Verbosef(!opts.Quiet, "Downloading from %s", downloadURL)
}

// downloadToPath downloads to a uniquely named partial file next to path and moves it
// into place with perm once complete, so neither an interrupted nor a concurrent
// download leaves a broken file at path.
func downloadToPath(fw util.FileIO, http portal.HTTP, path, downloadURL string, noProgress bool, perm os.FileMode) (err error) {
	partialPath, err := fw.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.partial")
	if err != nil {
		return fmt.Errorf("failed to create partial download for %s: %w", path, err)
	}

	defer func() {
		if err != nil {
			_ = fw.Remove(partialPath)
		}
	}()

	dstFile, err := fw.Create(partialPath)
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", partialPath, err)
	}

	if err := http.Download(downloadURL, dstFile, noProgress); err != nil {
		util.CloseFileIgnoreError(dstFile)

		return fmt.Errorf("failed to download %s: %w", downloadURL, err)
	}

	if err := dstFile.Close(); err != nil {
		return fmt.Errorf("failed to write %s: %w", partialPath, err)
	}

	if err := fw.Chmod(partialPath, perm); err != nil {
		return fmt.Errorf("failed to set permissions of %s: %w", partialPath, err)
	}

	if err := fw.Rename(partialPath, path); err != nil {
		return fmt.Errorf("failed to move download to %s: %w", path, err)
	}

	return nil
}

func localBinaryVersion(ctx context.Context, command VersionCommand, binaryPath string) (string, error) {
	if command == nil {
		command = localVersionCommand{}
	}

	output, err := command.Output(ctx, binaryPath)
	if err != nil {
		return "", fmt.Errorf("failed to get version of application %s: %w", binaryPath, err)
	}

	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if version, found := strings.CutPrefix(line, "version:"); found {
			return strings.TrimSpace(version), nil
		}

		if line != "" {
			return line, nil
		}
	}

	return "", fmt.Errorf("version output is empty")
}
