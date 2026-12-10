// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"fmt"
	"log"

	packageio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	k0sinstaller "github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/portal"
	intutil "github.com/codesphere-cloud/oms/internal/util"
)

// DownloadK0sCmd represents the k0s download command
type DownloadK0sCmd struct {
	cmd        *cobra.Command
	Opts       DownloadK0sOpts
	Env        env.Env
	FileWriter intutil.FileIO
}

// DownloadK0sOpts holds the flags of the k0s download command.
type DownloadK0sOpts struct {
	*util.GlobalOptions
	Version       string
	K0sctlVersion string
	Force         bool
	Airgap        bool
	Path          string
	NoProgress    bool
}

// RunE downloads k0s and k0sctl with the real k0s and k0sctl implementations.
func (c *DownloadK0sCmd) RunE(_ *cobra.Command, _ []string) error {
	ctx := c.cmd.Context()
	hw := portal.NewHTTPWrapper(ctx)
	env := c.Env
	k0s := k0sinstaller.NewK0s(ctx, hw, env, c.FileWriter)
	k0sctl := k0sinstaller.NewK0sctl(ctx, hw, env, c.FileWriter)

	return c.DownloadK0s(k0s, k0sctl)
}

// AddDownloadCmd adds the k0s download command to the given download command.
func AddDownloadCmd(download *cobra.Command, opts *util.GlobalOptions) {
	k0s := DownloadK0sCmd{
		cmd: &cobra.Command{
			Use:   "k0s",
			Short: "Download k0s Kubernetes distribution",
			Long: packageio.Long(`Download the k0s and k0sctl binaries to the OMS cache.
			Defaults to the versions 'oms install k0s' expects, so a later installation finds
			them in the cache and does not need internet access.

			The binaries are always for Linux amd64, the platform k0s is installed on, so they
			can also be downloaded on macOS or Windows and copied to the installation host.

			The OMS cache is OMS_CACHE_DIR, or the oms directory in the user cache directory
			(~/.cache/oms on Linux) when it is unset.`),
			Example: util.FormatExamples("download k0s", []packageio.Example{
				{Cmd: "", Desc: "Download k0s using the Go-native implementation"},
				{Cmd: "--version 1.22.0", Desc: "Download a specific version of k0s"},
				{Cmd: "--k0sctl-version v0.35.0", Desc: "Download a specific version of k0sctl"},
				{Cmd: "--force", Desc: "Force download even if k0s binary exists"},
				{Cmd: "--no-progress", Desc: "Download without showing a progress bar"},
				{Cmd: "--airgapped", Desc: "Also download the airgap image bundle for that version into the OMS cache"},
				{Cmd: "--airgapped --path <file>", Desc: "Also download the airgap image bundle for that version to the given file"},
				{Cmd: "--airgapped", Desc: "With OMS_CACHE_DIR=<dir>, download k0s, k0sctl and the airgap image bundle into <dir> to copy to an airgapped host"},
			}),
		},
		Opts:       DownloadK0sOpts{GlobalOptions: opts},
		Env:        env.NewEnv(),
		FileWriter: intutil.NewFilesystemWriter(),
	}
	k0s.cmd.Flags().StringVarP(&k0s.Opts.Version, "version", "v", k0sinstaller.DefaultK0sVersion, "Version of k0s to download")
	k0s.cmd.Flags().StringVar(&k0s.Opts.K0sctlVersion, "k0sctl-version", k0sinstaller.DefaultK0sctlVersion, "Version of k0sctl to download")
	k0s.cmd.Flags().BoolVarP(&k0s.Opts.Force, "force", "f", false, "Force download even if k0s binary exists")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.Airgap, "airgapped", false, "Also download the airgap image bundle for that version")
	k0s.cmd.Flags().StringVar(&k0s.Opts.Path, "path", "", "File to save the airgap image bundle to (requires --airgapped; default: the OMS cache)")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.NoProgress, "no-progress", false, "Suppress the download progress bar")

	util.AddCmd(download, k0s.cmd)

	k0s.cmd.RunE = k0s.RunE
}

// DownloadK0s downloads the k0s and k0sctl binaries and, with --airgapped, the airgap
// image bundle.
func (c *DownloadK0sCmd) DownloadK0s(k0s k0sinstaller.Manager, k0sctl k0sinstaller.K0sctlManager) error {
	if c.Opts.Path != "" && !c.Opts.Airgap {
		return fmt.Errorf("--path requires --airgapped")
	}

	version, err := k0sinstaller.ResolveK0sVersion(k0s, c.Opts.Version)
	if err != nil {
		return fmt.Errorf("failed to resolve k0s version: %w", err)
	}

	opts := k0sinstaller.DownloadOptions{Force: c.Opts.Force, Quiet: !c.Opts.Verbose, NoProgress: c.Opts.NoProgress}

	k0sBinary, err := k0s.Download(version, opts)
	if err != nil {
		return fmt.Errorf("failed to download k0s: %w", err)
	}

	logDownloadResult("k0s binary", k0sBinary)

	k0sctlBinary, err := k0sctl.Download(c.Opts.K0sctlVersion, opts)
	if err != nil {
		return fmt.Errorf("failed to download k0sctl: %w", err)
	}

	logDownloadResult("k0sctl binary", k0sctlBinary)

	if c.Opts.Airgap {
		bundle, err := k0s.DownloadAirgapBundle(version, c.Opts.Path, opts)
		if err != nil {
			return fmt.Errorf("failed to download k0s airgap bundle: %w", err)
		}

		logDownloadResult("k0s airgap bundle", bundle)
	}

	return nil
}

// logDownloadResult tells the user where an artifact is and whether it was downloaded
// or an existing copy was reused.
func logDownloadResult(name string, result k0sinstaller.DownloadResult) {
	if result.Cached {
		log.Printf("%s already present at '%s', skipped download (use --force to download again)", name, result.Path)

		return
	}

	log.Printf("%s downloaded successfully to '%s'", name, result.Path)
}
