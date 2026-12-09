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
	"github.com/codesphere-cloud/oms/internal/installer"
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

type DownloadK0sOpts struct {
	*util.GlobalOptions
	Version       string
	K0sctlVersion string
	Force         bool
	Airgap        bool
	Path          string
}

func (c *DownloadK0sCmd) RunE(_ *cobra.Command, args []string) error {
	ctx := c.cmd.Context()
	hw := portal.NewHTTPWrapper(ctx)
	env := c.Env
	k0s := installer.NewK0s(ctx, hw, env, c.FileWriter)
	k0sctl := installer.NewK0sctl(ctx, hw, env, c.FileWriter)

	return c.DownloadK0s(k0s, k0sctl)
}

func AddDownloadCmd(download *cobra.Command, opts *util.GlobalOptions) {
	k0s := DownloadK0sCmd{
		cmd: &cobra.Command{
			Use:   "k0s",
			Short: "Download k0s Kubernetes distribution",
			Long: packageio.Long(`Download the k0s and k0sctl binaries to the OMS cache.
			Defaults to the versions 'oms install k0s' expects, so a later installation finds
			them in the cache and does not need internet access.

			The binaries are always for Linux amd64, the platform k0s is installed on, so they
			can also be downloaded on macOS or Windows and copied to the installation host.`),
			Example: util.FormatExamples("download k0s", []packageio.Example{
				{Cmd: "", Desc: "Download k0s using the Go-native implementation"},
				{Cmd: "--version 1.22.0", Desc: "Download a specific version of k0s"},
				{Cmd: "--k0sctl-version v0.33.1", Desc: "Download a specific version of k0sctl"},
				{Cmd: "--force", Desc: "Force download even if k0s binary exists"},
				{Cmd: "--airgapped", Desc: "Also download the airgap image bundle for that version into the OMS cache"},
				{Cmd: "--airgapped --path <file>", Desc: "Also download the airgap image bundle for that version to the given file"},
			}),
		},
		Opts:       DownloadK0sOpts{GlobalOptions: opts},
		Env:        env.NewEnv(),
		FileWriter: intutil.NewFilesystemWriter(),
	}
	k0s.cmd.Flags().StringVarP(&k0s.Opts.Version, "version", "v", installer.DefaultK0sVersion, "Version of k0s to download")
	k0s.cmd.Flags().StringVar(&k0s.Opts.K0sctlVersion, "k0sctl-version", installer.DefaultK0sctlVersion, "Version of k0sctl to download")
	k0s.cmd.Flags().BoolVarP(&k0s.Opts.Force, "force", "f", false, "Force download even if k0s binary exists")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.Airgap, "airgapped", false, "Also download the airgap image bundle for that version")
	k0s.cmd.Flags().StringVar(&k0s.Opts.Path, "path", "", "File to save the airgap image bundle to (requires --airgapped; default: the OMS cache)")

	util.AddCmd(download, k0s.cmd)

	k0s.cmd.RunE = k0s.RunE
}

// DownloadK0s downloads the k0s and k0sctl binaries and, with --airgapped, the airgap
// image bundle.
func (c *DownloadK0sCmd) DownloadK0s(k0s installer.K0sManager, k0sctl installer.K0sctlManager) error {
	if c.Opts.Path != "" && !c.Opts.Airgap {
		return fmt.Errorf("--path requires --airgapped")
	}

	version, err := installer.ResolveK0sVersion(k0s, c.Opts.Version)
	if err != nil {
		return err
	}

	opts := installer.DownloadOptions{Force: c.Opts.Force, Quiet: !c.Opts.Verbose}

	k0sPath, err := k0s.Download(version, opts)
	if err != nil {
		return fmt.Errorf("failed to download k0s: %w", err)
	}

	log.Printf("k0s binary downloaded successfully to '%s'", k0sPath)

	k0sctlPath, err := k0sctl.Download(c.Opts.K0sctlVersion, opts)
	if err != nil {
		return fmt.Errorf("failed to download k0sctl: %w", err)
	}

	log.Printf("k0sctl binary downloaded successfully to '%s'", k0sctlPath)

	if c.Opts.Airgap {
		bundlePath, err := k0s.DownloadAirgapBundle(version, c.Opts.Path, opts)
		if err != nil {
			return fmt.Errorf("failed to download k0s airgap bundle: %w", err)
		}

		log.Printf("k0s airgap bundle downloaded to '%s'", bundlePath)
	}

	return nil
}
