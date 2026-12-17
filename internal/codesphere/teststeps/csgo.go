// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package teststeps implements the steps of the Codesphere smoke test, which create, use and delete a workspace through the Codesphere API.
package teststeps

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	cserrors "github.com/codesphere-cloud/cs-go/api/errors"
)

const (
	smoketestEnvVarKey     = "TEST_VAR"
	smoketestEnvVarValue   = "smoketest"
	smoketestPipelineStage = "run"

	stepNameCreateWorkspace = "createWorkspace"
	stepNameSetEnvVar       = "setEnvVar"
	stepNameCreateFiles     = "createFiles"
	stepNameSyncLandscape   = "syncLandscape"
	stepNameExecuteRunStage = "executeRunStage"
	stepNameDeleteWorkspace = "deleteWorkspace"

	ideServer              = "codesphere-ide"
	pipelineStateRunning   = "running"
	pipelineStateFailure   = "failure"
	pipelineStateAborted   = "aborted"
	pipelineStatePollDelay = 5 * time.Second

	createWorkspaceAttempts   = 5
	createWorkspaceRetryDelay = 5 * time.Second
	workspaceStatusPollDelay  = 5 * time.Second

	ciYmlContent = `schemaVersion: v0.2
prepare:
  steps: []
test:
  steps: []
run:
  service:
    steps:
      - name: Run php server
        command: php -S 0.0.0.0:3000 index.html
    plan: 20
    replicas: 1
    network:
      ports:
        - port: 3000
          isPublic: true
      paths:
        - port: 3000
          path: /
    env: {}
`

	indexHTMLContent = `<!DOCTYPE html>
<html>
<head>
    <title>Smoketest</title>
</head>
<body>
    <h1>Smoketest Successful</h1>
</body>
</html>
`
)

// getTeamID returns either the teamID given in the parameters or the team marked as first.
// returns an error if no team was found
func getTeamID(c *SmoketestCodesphereOpts) (int, error) {
	if c.TeamID != "" {
		teamID, err := strconv.Atoi(c.TeamID)
		if err != nil {
			return 0, fmt.Errorf("invalid team ID %q: %w", c.TeamID, err)
		}

		return teamID, nil
	}

	teams, err := c.Client.ListTeams("")
	if err != nil {
		return 0, fmt.Errorf("failed to get teams: %w", err)
	}

	if len(teams) == 0 {
		return 0, fmt.Errorf("no teams available")
	}

	for _, team := range teams {
		if team.IsFirst != nil && *team.IsFirst {
			return team.Id, nil
		}
	}

	return teams[0].Id, nil
}

// getPlanID returns either the PlanID given in the parameters or the first plan found in the Codesphere instance
// returns an error if no plan was found
func getPlanID(c *SmoketestCodesphereOpts) (int, error) {
	if c.PlanID != "" {
		planID, err := strconv.Atoi(c.PlanID)
		if err != nil {
			return 0, fmt.Errorf("invalid plan ID %q: %w", c.PlanID, err)
		}

		return planID, nil
	}

	plans, err := c.Client.ListWorkspacePlans()
	if err != nil {
		return 0, fmt.Errorf("failed to get plans: %w", err)
	}

	if len(plans) == 0 {
		return 0, fmt.Errorf("no workspace plans available")
	}

	return plans[0].Id, nil
}

// CreateWorkspaceStep creates the empty workspace the other smoke test steps run in.
type CreateWorkspaceStep struct{}

// Name returns the name of the step.
func (s *CreateWorkspaceStep) Name() string { return stepNameCreateWorkspace }

// Run creates the workspace in the configured team and plan and stores its ID in workspaceID.
func (s *CreateWorkspaceStep) Run(ctx context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	teamID, parseErr := getTeamID(c)
	if parseErr != nil {
		return fmt.Errorf("failed to determine team-id: %w", parseErr)
	}

	planID, parseErr := getPlanID(c)
	if parseErr != nil {
		return fmt.Errorf("failed to determine plan-id: %w", parseErr)
	}

	workspaceName := fmt.Sprintf("smoketest-%s", time.Now().Format("20060102-150405"))

	c.logStep(fmt.Sprintf("Creating empty workspace '%s'", workspaceName))

	id, err := createWorkspace(ctx, c, teamID, planID, workspaceName)
	if err != nil {
		c.logFailure()
		return fmt.Errorf("failed to create workspace: %w", err)
	}

	// Record the workspace before waiting, so it is deleted even if it never becomes ready.
	*workspaceID = id

	if err := waitForWorkspaceRunning(ctx, c, id); err != nil {
		c.logFailure()
		return err
	}

	c.logSuccess()

	return nil
}

// createWorkspace retries server errors like cs-go's DeployWorkspace does, but stops waiting
// between attempts once ctx is cancelled.
func createWorkspace(ctx context.Context, c *SmoketestCodesphereOpts, teamID, planID int, name string) (int, error) {
	for attempt := 1; ; attempt++ {
		id, err := c.Client.CreateWorkspace(teamID, planID, name, nil)
		if err == nil {
			return id, nil
		}

		if attempt == createWorkspaceAttempts || !cserrors.IsRetryable(err) {
			return 0, fmt.Errorf("attempt %d of %d: %w", attempt, createWorkspaceAttempts, err)
		}

		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("%w; last error: %w", ctx.Err(), err)
		case <-time.After(time.Duration(attempt) * createWorkspaceRetryDelay):
		}
	}
}

// waitForWorkspaceRunning polls the workspace status until it is running or ctx is done.
// Status errors are retried, as a workspace that is starting up may not report one yet.
func waitForWorkspaceRunning(ctx context.Context, c *SmoketestCodesphereOpts, workspaceID int) error {
	var lastErr error

	for {
		running, err := c.Client.WorkspaceRunning(workspaceID)
		if err == nil && running {
			return nil
		}

		if err != nil {
			lastErr = err
			log.Printf("failed to get workspace status, retrying: %s", err)
		}

		select {
		case <-ctx.Done():
			return workspaceNotRunningError(ctx.Err(), workspaceID, lastErr)
		case <-time.After(workspaceStatusPollDelay):
		}
	}
}

func workspaceNotRunningError(cause error, workspaceID int, lastErr error) error {
	if lastErr != nil {
		return fmt.Errorf("stopped waiting for workspace %d to be running: %w; last error: %w", workspaceID, cause, lastErr)
	}

	return fmt.Errorf("stopped waiting for workspace %d to be running: %w", workspaceID, cause)
}

// SetEnvVarStep sets the smoke test environment variable on the workspace.
type SetEnvVarStep struct{}

// Name returns the name of the step.
func (s *SetEnvVarStep) Name() string { return stepNameSetEnvVar }

// Run sets the smoke test environment variable on the workspace.
func (s *SetEnvVarStep) Run(_ context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	c.logStep(fmt.Sprintf("Setting environment variable %s=%s", smoketestEnvVarKey, smoketestEnvVarValue))

	if err := c.Client.SetEnvVar(*workspaceID, smoketestEnvVarKey, smoketestEnvVarValue); err != nil {
		c.logFailure()
		return fmt.Errorf("failed to set environment variable: %w", err)
	}

	c.logSuccess()

	return nil
}

// CreateFilesStep writes the ci.yml and index.html files the smoke test deploys into the workspace.
type CreateFilesStep struct{}

// Name returns the name of the step.
func (s *CreateFilesStep) Name() string { return stepNameCreateFiles }

// Run writes the ci.yml and index.html files into the workspace.
func (s *CreateFilesStep) Run(_ context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	c.logStep("Creating ci.yml file")

	ciYmlCmd := fmt.Sprintf(`echo '%s' > ci.yml`, ciYmlContent)

	err := c.Client.ExecuteCommand(*workspaceID, ciYmlCmd)
	if err != nil {
		c.logFailure()
		return fmt.Errorf("failed to create ci.yml: %w", err)
	}

	c.logSuccess()

	c.logStep("Creating index.html file")

	indexHTMLCmd := fmt.Sprintf(`echo '%s' > index.html`, indexHTMLContent)

	err = c.Client.ExecuteCommand(*workspaceID, indexHTMLCmd)
	if err != nil {
		c.logFailure()
		return fmt.Errorf("failed to create index.html: %w", err)
	}

	c.logSuccess()

	return nil
}

// SyncLandscapeStep syncs the workspace landscape with the configured profile.
type SyncLandscapeStep struct{}

// Name returns the name of the step.
func (s *SyncLandscapeStep) Name() string { return stepNameSyncLandscape }

// Run syncs the workspace landscape with the configured profile.
func (s *SyncLandscapeStep) Run(_ context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	c.logStep(fmt.Sprintf("Syncing landscape with profile '%s'", c.Profile))

	if err := c.Client.SyncLandscape(*workspaceID, c.Profile); err != nil {
		c.logFailure()
		return fmt.Errorf("failed to sync landscape: %w", err)
	}

	c.logSuccess()

	return nil
}

// ExecuteRunStageStep runs the run stage of the workspace pipeline and waits for it.
type ExecuteRunStageStep struct{}

// Name returns the name of the step.
func (s *ExecuteRunStageStep) Name() string { return stepNameExecuteRunStage }

// Run starts the run stage of the workspace pipeline and waits until it succeeds, fails or ctx is done.
func (s *ExecuteRunStageStep) Run(ctx context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	c.logStep(fmt.Sprintf("Executing '%s' pipeline stage", smoketestPipelineStage))

	if err := c.Client.StartPipeline(*workspaceID, c.Profile, smoketestPipelineStage); err != nil {
		c.logFailure()
		return fmt.Errorf("failed to start pipeline: %w", err)
	}

	var lastErr error

	for {
		select {
		case <-ctx.Done():
			c.logFailure()

			if lastErr != nil {
				return fmt.Errorf("timed out waiting for workspace to be running: %w", lastErr)
			}

			return fmt.Errorf("timed out waiting for workspace to be running")
		default:
		}

		states, err := c.Client.GetPipelineState(*workspaceID, smoketestPipelineStage)
		if err != nil {
			lastErr = err
			log.Printf("failed to get pipeline state, retrying: %s", err)

			select {
			case <-ctx.Done():
				c.logFailure()
				return fmt.Errorf("timed out waiting for workspace to be running: %w", lastErr)
			case <-time.After(pipelineStatePollDelay):
				continue
			}
		}

		for _, st := range states {
			if st.State == pipelineStateFailure || st.State == pipelineStateAborted {
				c.logFailure()
				return fmt.Errorf("workspace run stage reached unexpected state: %s (server: %s, replica: %s)", st.State, st.Server, st.Replica)
			}
		}

		hasNonIdeServer := false
		allNonIdeRunning := true

		for _, st := range states {
			if st.Server == ideServer {
				continue
			}

			hasNonIdeServer = true

			if st.State != pipelineStateRunning {
				allNonIdeRunning = false
				break
			}
		}

		if hasNonIdeServer && allNonIdeRunning {
			c.logSuccess()
			return nil
		}

		select {
		case <-ctx.Done():
			c.logFailure()
			return fmt.Errorf("timed out waiting for workspace to be running")
		case <-time.After(pipelineStatePollDelay):
		}
	}
}

// DeleteWorkspaceStep deletes the smoke test workspace.
type DeleteWorkspaceStep struct{}

// Name returns the name of the step.
func (s *DeleteWorkspaceStep) Name() string { return stepNameDeleteWorkspace }

// Run deletes the workspace.
func (s *DeleteWorkspaceStep) Run(_ context.Context, c *SmoketestCodesphereOpts, workspaceID *int) error {
	c.logStep(fmt.Sprintf("\nDeleting workspace %d", *workspaceID))

	deleteErr := c.Client.DeleteWorkspace(*workspaceID)
	if deleteErr != nil {
		c.logFailure()
		return fmt.Errorf("failed to delete workspace: %w", deleteErr)
	}

	c.logSuccess()

	return nil
}
