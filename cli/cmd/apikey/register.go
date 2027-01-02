// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package apikey implements the OMS commands to register, revoke and update OMS portal API keys.
package apikey

import (
	"fmt"
	"log"
	"time"

	"github.com/codesphere-cloud/cs-go/pkg/io"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/portal"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	"github.com/spf13/cobra"
)

// APIKeyRoleAdmin, APIKeyRoleDev and APIKeyRoleExt are the roles an OMS portal API key can be registered with.
const (
	APIKeyRoleAdmin = "Admin"
	APIKeyRoleDev   = "Dev"
	APIKeyRoleExt   = "Ext"
)

// RegisterCmd is the command that registers a new OMS portal API key.
type RegisterCmd struct {
	cmd  *cobra.Command
	Opts RegisterOpts
}

// RegisterOpts holds the flags of the register command.
type RegisterOpts struct {
	*util.GlobalOptions
	Owner        string
	Organization string
	Role         string
	ValidFor     string
}

// RunE registers the API key with the OMS portal and logs the new key.
func (c *RegisterCmd) RunE(_ *cobra.Command, _ []string) error {
	p := portal.NewPortalClient(c.cmd.Context())

	newKey, err := c.Register(p)
	if err != nil {
		return err
	}

	if newKey != nil {
		log.Printf("API key registered successfully!\nOwner: %s\nOrganisation: %s\nKey: %s\n", newKey.Owner, newKey.Organization, newKey.APIKey)
	}

	return nil
}

// AddRegisterCmd adds the register command to the given parent command.
func AddRegisterCmd(list *cobra.Command, opts *util.GlobalOptions) {
	c := RegisterCmd{
		cmd: &cobra.Command{
			Use:   "register",
			Short: "Register a new API key",
			Long:  io.Long(`Register a new API key for accessing the OMS portal.`),
		},
		Opts: RegisterOpts{GlobalOptions: opts},
	}
	c.cmd.Flags().StringVarP(&c.Opts.Owner, "owner", "o", "", "Owner of the new API key (must be a valid email address)")
	c.cmd.Flags().StringVarP(&c.Opts.Organization, "organization", "g", "", "Organization of the new API key")
	c.cmd.Flags().StringVarP(&c.Opts.Role, "role", "r", "Ext", "Role of the new API key. Available roles: Admin, Dev, Ext")
	c.cmd.Flags().StringVar(&c.Opts.ValidFor, "valid-for", "", "Validity duration of the new API key in days (e.g., 10d)")

	c.cmd.RunE = c.RunE

	util.AddCmd(list, c.cmd)
}

// Register validates the options and registers a new API key with the given portal.
func (c *RegisterCmd) Register(p portal.Portal) (*portal.APIKey, error) {
	if c.Opts.Role != APIKeyRoleAdmin && c.Opts.Role != APIKeyRoleDev && c.Opts.Role != APIKeyRoleExt {
		return nil, fmt.Errorf("invalid role: %s. Available roles are: Admin, Dev, Ext", c.Opts.Role)
	}

	if err := intutil.ValidateEmail(c.Opts.Owner); err != nil {
		return nil, fmt.Errorf("invalid owner: %w", err)
	}

	var expiresAt time.Time

	if c.Opts.ValidFor != "" {
		validForDuration, err := intutil.GetDurationFromString(c.Opts.ValidFor)
		if err != nil {
			return nil, fmt.Errorf("invalid duration %q: %w", c.Opts.ValidFor, err)
		}

		expiresAt = time.Now().Add(validForDuration)
	}

	newKey, err := p.RegisterAPIKey(c.Opts.Owner, c.Opts.Organization, c.Opts.Role, expiresAt)
	if err != nil {
		return nil, fmt.Errorf("failed to register API key: %w", err)
	}

	return newKey, nil
}
