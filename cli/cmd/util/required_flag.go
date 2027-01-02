// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"

	"github.com/spf13/cobra"
)

// MarkFlagRequired marks the flag as required and panics if the flag does not exist.
func MarkFlagRequired(cmd *cobra.Command, name string) {
	err := cmd.MarkFlagRequired(name)
	if err != nil {
		panic(fmt.Errorf("failed to mark flag as required, please check existence: %w", err))
	}
}

// MarkPersistentFlagRequired marks the persistent flag as required and panics if the flag does not exist.
func MarkPersistentFlagRequired(cmd *cobra.Command, name string) {
	err := cmd.MarkPersistentFlagRequired(name)
	if err != nil {
		panic(fmt.Errorf("failed to mark persistent flag as required, please check existence: %w", err))
	}
}
