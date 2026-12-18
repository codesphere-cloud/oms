// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/k0s"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
)

// UninstallCmd represents the uninstall command
type UninstallCmd struct {
	cmd *cobra.Command
}

// AddUninstallCmd adds the uninstall command and its subcommands to the root command
func AddUninstallCmd(rootCmd *cobra.Command, opts *util.GlobalOptions) {
	uninstall := UninstallCmd{
		cmd: &cobra.Command{
			Use:   "uninstall",
			Short: "Uninstall components installed by OMS",
			Long:  io.Long(`Uninstall components installed by OMS, e.g. to recover from a failed installation.`),
		},
	}
	util.AddCmd(rootCmd, uninstall.cmd)

	k0s.AddUninstallCmd(uninstall.cmd, opts)
}
