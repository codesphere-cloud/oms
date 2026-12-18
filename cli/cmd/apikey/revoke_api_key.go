// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package apikey

import (
	"fmt"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/spf13/cobra"
)

// RevokeAPIKeyCmd is the command that revokes an OMS portal API key.
type RevokeAPIKeyCmd struct {
	cmd  *cobra.Command
	Opts RevokeAPIKeyOpts
}

// RevokeAPIKeyOpts holds the flags of the revoke api-key command.
type RevokeAPIKeyOpts struct {
	*util.GlobalOptions
	ID string
}

// RunE revokes the API key through the OMS portal.
func (c *RevokeAPIKeyCmd) RunE(_ *cobra.Command, _ []string) error {
	p := portal.NewPortalClient(c.cmd.Context())
	return c.Revoke(p)
}

// Revoke revokes the API key with the configured ID through the given portal.
func (c *RevokeAPIKeyCmd) Revoke(p portal.Portal) error {
	err := p.RevokeAPIKey(c.Opts.ID)
	if err != nil {
		return fmt.Errorf("failed to revoke API key: %w", err)
	}

	return nil
}

// AddRevokeCmd adds the revoke api-key command to the given parent command.
func AddRevokeCmd(list *cobra.Command, opts *util.GlobalOptions) {
	c := RevokeAPIKeyCmd{
		cmd: &cobra.Command{
			Use:   "api-key",
			Short: "Revoke an API key",
			Long:  io.Long(`Revoke an OMS portal API key.`),
		},
		Opts: RevokeAPIKeyOpts{GlobalOptions: opts},
	}
	c.cmd.Flags().StringVarP(&c.Opts.ID, "id", "i", "", "API key id to revoke")

	util.MarkFlagRequired(c.cmd, "id")

	c.cmd.RunE = c.RunE

	util.AddCmd(list, c.cmd)
}
