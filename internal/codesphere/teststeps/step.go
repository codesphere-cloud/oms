// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package teststeps

import (
	"context"
	"fmt"
	"time"

	"github.com/codesphere-cloud/oms/internal/codesphere"
)

const (
	// ANSI color codes
	colorGreen = "\033[32m"
	colorRed   = "\033[31m"
	colorReset = "\033[0m"
)

// SmokeTestStep is one step of the Codesphere smoke test.
type SmokeTestStep interface {
	Run(ctx context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error
	Name() string
}

// SmoketestCodesphereOpts holds the client and options shared by the smoke test steps.
type SmoketestCodesphereOpts struct {
	Client codesphere.Client
	// Configuration options
	BaseURL string
	Token   string
	TeamID  string
	PlanID  string
	Verbose bool
	Timeout time.Duration
	Profile string
	Steps   []string
}

// Logging helpers

func (c *SmoketestCodesphereOpts) logStep(message string) {
	if c.Verbose {
		fmt.Printf("%s...", message)
	}
}

func (c *SmoketestCodesphereOpts) logSuccess() {
	if c.Verbose {
		fmt.Printf(" %ssucceeded%s\n", colorGreen, colorReset)
	}
}

func (c *SmoketestCodesphereOpts) logFailure() {
	if c.Verbose {
		fmt.Printf(" %sfailed%s\n", colorRed, colorReset)
	}
}
