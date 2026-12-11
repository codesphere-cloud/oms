// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package apikey

import (
	"fmt"
	"log"
	"time"

	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/portal"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	"github.com/spf13/cobra"
)

type UpdateAPIKeyCmd struct {
	Opts UpdateAPIKeyOpts
}

type UpdateAPIKeyOpts struct {
	*util.GlobalOptions
	APIKeyID string
	ValidFor string
}

func AddUpdateCmd(parentCmd *cobra.Command) {
	cmdState := &UpdateAPIKeyCmd{
		Opts: UpdateAPIKeyOpts{},
	}

	apiKeyCmd := &cobra.Command{
		Use:   "api-key",
		Short: "Update an API key's expiration date",
		Long:  `Updates the expiration date for a given API key using the --id and --valid-for flags.`,
		Args:  cobra.ExactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := portal.NewPortalClient(cmd.Context())
			return cmdState.UpdateAPIKey(p)
		},
	}

	apiKeyCmd.Flags().StringVarP(&cmdState.Opts.APIKeyID, "id", "i", "", "The ID of the API key to update")
	apiKeyCmd.Flags().StringVar(&cmdState.Opts.ValidFor, "valid-for", "", "Validity duration in days to extend the API key (e.g., 10d)")

	util.MarkFlagRequired(apiKeyCmd, "id")
	util.MarkFlagRequired(apiKeyCmd, "valid-for")

	util.AddCmd(parentCmd, apiKeyCmd)
}

func (c *UpdateAPIKeyCmd) UpdateAPIKey(p portal.Portal) error {
	validForDuration, err := intutil.GetDurationFromString(c.Opts.ValidFor)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", c.Opts.ValidFor, err)
	}

	expiresAt := time.Now().Add(validForDuration)

	if err := p.UpdateAPIKey(c.Opts.APIKeyID, expiresAt); err != nil {
		return fmt.Errorf("failed to update API key: %w", err)
	}

	log.Printf("Successfully updated API key '%s' with new expiration date %s.\n", c.Opts.APIKeyID, expiresAt.Format(time.RFC1123))

	return nil
}
