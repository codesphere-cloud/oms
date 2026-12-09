// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package k0s implements the OMS commands to download, install and clean up k0s.
package k0s

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	packageio "github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/spf13/cobra"

	"github.com/codesphere-cloud/oms/cli/cmd/util"
	k0sinstaller "github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/installer/node"
	"github.com/codesphere-cloud/oms/internal/prompt"
	intutil "github.com/codesphere-cloud/oms/internal/util"
)

// CleanupK0sCmd represents the k0s cleanup command
type CleanupK0sCmd struct {
	cmd           *cobra.Command
	Opts          CleanupK0sOpts
	FileWriter    intutil.FileIO
	ConfirmReader io.Reader
}

// CleanupK0sOpts holds the flags of the k0s cleanup command
type CleanupK0sOpts struct {
	*util.GlobalOptions
	InstallConfig string
	SSHKeyPath    string
	SkipReboot    bool
	Force         bool
}

// RunE removes k0s from all nodes of the install-config via SSH
func (c *CleanupK0sCmd) RunE(cmd *cobra.Command, _ []string) error {
	config, err := k0sinstaller.LoadManagedInstallConfig(c.Opts.InstallConfig)
	if err != nil {
		return fmt.Errorf("failed to clean up k0s: %w", err)
	}

	nodeClient := node.NewSSHNodeClient(cmd.Context(), !c.Opts.Verbose)

	var nodes []*node.Node
	for _, ip := range k0sinstaller.K0sCleanupNodeIPs(config) {
		nodes = append(nodes, &node.Node{
			FileIO:     c.FileWriter,
			KeyPath:    intutil.ExpandPath(c.Opts.SSHKeyPath),
			Name:       ip,
			ExternalIP: ip,
			NodeClient: nodeClient,
		})
	}

	return c.CleanupK0s(cmd.Context(), nodes)
}

// AddCleanupCmd adds the k0s cleanup command to the given cleanup command
func AddCleanupCmd(cleanup *cobra.Command, opts *util.GlobalOptions) {
	k0s := CleanupK0sCmd{
		cmd: &cobra.Command{
			Use:   "k0s",
			Short: "Remove k0s from all nodes of a Codesphere install-config",
			Long: packageio.Long(`Remove k0s completely from all control plane and worker nodes of a Codesphere install-config.
			Use this to recover from a failed or corrupted k0s installation without recreating the machines.

			On every node this will:
			- Stop and disable the k0sworker and k0scontroller services
			- Run k0s reset
			- Delete the k0s service units, /var/lib/k0s and /etc/k0s
			- Reboot the node (skip with --skip-reboot)

			The nodes are accessed as root via SSH.`),
			Example: util.FormatExamples("cleanup k0s", []packageio.Example{
				{Cmd: "--install-config <path>", Desc: "Remove k0s from all nodes of the install-config"},
				{Cmd: "--install-config <path> --ssh-key-path <path>", Desc: "Use the given SSH private key to access the nodes"},
				{Cmd: "--install-config <path> --skip-reboot", Desc: "Remove k0s without rebooting the nodes"},
				{Cmd: "--install-config <path> --force", Desc: "Skip the confirmation prompt"},
			}),
		},
		Opts:          CleanupK0sOpts{GlobalOptions: opts},
		FileWriter:    intutil.NewFilesystemWriter(),
		ConfirmReader: os.Stdin,
	}
	k0s.cmd.Flags().StringVar(&k0s.Opts.InstallConfig, "install-config", "", "Path to Codesphere install-config file (required)")
	k0s.cmd.Flags().StringVar(&k0s.Opts.SSHKeyPath, "ssh-key-path", "", "SSH private key path to access the nodes")
	k0s.cmd.Flags().BoolVar(&k0s.Opts.SkipReboot, "skip-reboot", false, "Do not reboot the nodes after the cleanup")
	k0s.cmd.Flags().BoolVarP(&k0s.Opts.Force, "force", "f", false, "Skip the confirmation prompt")

	_ = k0s.cmd.MarkFlagRequired("install-config")

	util.AddCmd(cleanup, k0s.cmd)

	k0s.cmd.RunE = k0s.RunE
}

// CleanupK0s removes k0s from all given nodes and reboots them afterwards. A failing node does
// not stop the cleanup of the others; all failures are returned together and failed nodes are
// not rebooted. Once ctx is cancelled no further node is cleaned up or rebooted; a command
// already running on a node finishes, as the SSH client cannot abort it.
func (c *CleanupK0sCmd) CleanupK0s(ctx context.Context, nodes []*node.Node) error {
	if len(nodes) == 0 {
		return fmt.Errorf("install-config does not contain any Kubernetes nodes")
	}

	if err := c.confirmCleanup(ctx, nodes); err != nil {
		return err
	}

	var (
		errs    []error
		cleaned []*node.Node
	)

	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return cancelledCleanupError(err, errs)
		}

		log.Printf("Cleaning up k0s on %s...", n.GetName())

		if err := n.RunSSHCommand("root", k0sinstaller.K0sCleanupScript()); err != nil {
			errs = append(errs, fmt.Errorf("failed to clean up k0s on %s: %w", n.GetName(), err))
			continue
		}

		cleaned = append(cleaned, n)
	}

	if !c.Opts.SkipReboot {
		for _, n := range cleaned {
			if err := ctx.Err(); err != nil {
				return cancelledCleanupError(err, errs)
			}

			log.Printf("Rebooting %s...", n.GetName())

			if err := n.RunSSHCommand("root", k0sinstaller.K0sRebootCommand); err != nil {
				errs = append(errs, fmt.Errorf("failed to reboot %s: %w", n.GetName(), err))
			}
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	log.Printf("k0s removed from %d node(s)", len(nodes))

	if c.Opts.SkipReboot {
		log.Println("Reboot the nodes before installing k0s again")
	}

	return nil
}

// cancelledCleanupError reports the cancellation together with the node failures before it.
func cancelledCleanupError(cause error, errs []error) error {
	return errors.Join(append([]error{fmt.Errorf("k0s cleanup cancelled, remaining nodes were not touched: %w", cause)}, errs...)...)
}

func (c *CleanupK0sCmd) confirmCleanup(ctx context.Context, nodes []*node.Node) error {
	if c.Opts.Force {
		return nil
	}

	log.Println("WARNING: This will completely remove k0s and all cluster data from the following nodes:")

	for _, n := range nodes {
		log.Printf("  - %s", n.GetName())
	}

	if !c.Opts.SkipReboot {
		log.Println("The nodes will be rebooted afterwards.")
	}

	log.Println("Type 'yes' to continue: ")

	confirmation, err := bufio.NewReader(prompt.NewContextReader(ctx, c.ConfirmReader)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed to read confirmation: %w", err)
	}

	if strings.TrimSpace(confirmation) != "yes" {
		return fmt.Errorf("cleanup not confirmed, aborting")
	}

	return nil
}
