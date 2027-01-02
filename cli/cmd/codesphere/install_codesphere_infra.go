// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"context"
	"fmt"
	"runtime"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/system"
	"github.com/spf13/cobra"
)

// InstallCodesphereInfraCmd runs only the infrastructure steps (Phase 1).
type InstallCodesphereInfraCmd struct {
	cmd  *cobra.Command
	Opts *InstallCodesphereOpts
	Env  env.Env
}

// Run installs the infrastructure phase; cancelling ctx stops the installation.
func (c *InstallCodesphereInfraCmd) Run(ctx context.Context) error {
	if c.Opts.LocalComponents {
		return fmt.Errorf("--local-components requires install codesphere dependencies or install codesphere platform")
	}

	if err := validateInstallCodesphereVault(c.Opts); err != nil {
		return err
	}

	effectiveOpts, cfg, cleanup, err := prepareInstallConfig(c.Opts, installer.NewConfig())
	if err != nil {
		return err
	}
	defer cleanup()

	if cfg.InCluster() {
		return fmt.Errorf("deployment.mode in-cluster uses an existing Kubernetes cluster; use install codesphere")
	}

	if err := checkInstallRegistry(effectiveOpts, cfg); err != nil {
		return err
	}

	if err := ensureCodespherePackageForVersion(ctx, effectiveOpts, cfg, c.Env); err != nil {
		return err
	}

	return installCodesphereInfra(ctx, effectiveOpts, c.Env)
}

func installCodesphereInfra(ctx context.Context, opts *InstallCodesphereOpts, env env.Env) error {
	workdir := env.GetOmsWorkdir()
	pm := installer.NewPackage(workdir, opts.Package)
	cm := installer.NewConfig()
	im := system.NewImage(ctx)

	ci := &installer.CodesphereInstaller{
		ConfigPath:       opts.ConfigPath,
		VaultPath:        opts.Vault,
		PrivKey:          opts.PrivKey,
		Force:            opts.Force,
		Verbose:          opts.Verbose,
		SkipSteps:        opts.SkipSteps,
		AllowedSteps:     installer.InfraSteps,
		DirectConnection: opts.DirectConnection,
		AutoApprove:      opts.AutoApprove,
	}
	if err := ci.Install(ctx, pm, cm, im, runtime.GOOS, runtime.GOARCH); err != nil {
		return fmt.Errorf("failed to install infra: %w", err)
	}

	return nil
}

// AddInstallCodesphereInfraCmd adds the infra subcommand (Phase 1) to the given install codesphere command.
func AddInstallCodesphereInfraCmd(codesphere *cobra.Command, opts *InstallCodesphereOpts) {
	infra := InstallCodesphereInfraCmd{
		cmd: &cobra.Command{
			Use:   "infra",
			Short: "Install Codesphere infrastructure (Phase 1)",
			Long: io.Long(`Install infrastructure dependencies for a Codesphere instance (Phase 1).
			Runs steps: copy-dependencies, extract-dependencies, load-container-images, sops, docker, postgres, ceph, kubernetes.`),
			Example: util.FormatExamples("install codesphere infra", []io.Example{
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml",
					Desc: "Install infrastructure components only",
				},
				{
					Cmd:  "-p codesphere-v1.2.3-installer-lite.tar.gz -k <path-to-private-key> -c config.yaml -s load-container-images",
					Desc: "Skip loading container images when using a lite package",
				},
			}),
		},
		Opts: opts,
		Env:  env.NewEnv(),
	}

	util.AddCmd(codesphere, infra.cmd)
	infra.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return infra.Run(cmd.Context())
	}
}
