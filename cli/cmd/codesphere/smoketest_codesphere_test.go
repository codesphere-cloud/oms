// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/codesphere-cloud/cs-go/api"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/mock"

	"github.com/codesphere-cloud/oms/cli/cmd/codesphere"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	intcs "github.com/codesphere-cloud/oms/internal/codesphere"
	"github.com/codesphere-cloud/oms/internal/codesphere/teststeps"
)

func mockFullTestRun(mockClient *intcs.MockClient, teamID, planID, workspaceID int) {
	// Expect the rest of the steps to run with the fetched plan ID
	mockClient.EXPECT().CreateWorkspace(
		teamID,
		planID,                        // fetched planID
		mock.AnythingOfType("string"), // workspace name is timestamped
		(*string)(nil),                // empty workspace
	).Return(workspaceID, nil).Once()

	mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

	mockClient.EXPECT().SetEnvVar(
		workspaceID,
		"TEST_VAR",
		"smoketest",
	).Return(nil).Once()

	mockClient.EXPECT().ExecuteCommand(
		workspaceID,
		mock.MatchedBy(func(cmd string) bool {
			return strings.Contains(cmd, "> ci.yml")
		}),
	).Return(nil).Once()

	mockClient.EXPECT().ExecuteCommand(
		workspaceID,
		mock.MatchedBy(func(cmd string) bool {
			return strings.Contains(cmd, "> index.html")
		}),
	).Return(nil).Once()

	mockClient.EXPECT().SyncLandscape(
		workspaceID,
		"ci.yml",
	).Return(nil).Once()

	mockClient.EXPECT().StartPipeline(
		workspaceID,
		"ci.yml",
		"run",
	).Return(nil).Once()

	mockClient.EXPECT().GetPipelineState(
		workspaceID,
		"run",
	).Return([]api.PipelineStatus{
		{State: "running", Server: "customer-server", Replica: "replica-0"},
	}, nil).Once()

	mockClient.EXPECT().DeleteWorkspace(
		workspaceID,
	).Return(nil).Once()
}

var _ = Describe("SmoketestCodesphereCmd", func() {
	var (
		mockClient  *intcs.MockClient
		c           codesphere.SmoketestCodesphereCmd
		opts        *teststeps.SmoketestCodesphereOpts
		planID      string
		teamID      string
		planIDInt   int
		teamIDInt   int
		workspaceID int
	)

	BeforeEach(func() {
		planID = "456"
		teamID = "123"
		workspaceID = 789
	})

	JustBeforeEach(func() {
		planIDInt, _ = strconv.Atoi(planID)
		teamIDInt, _ = strconv.Atoi(teamID)
		mockClient = intcs.NewMockClient(GinkgoT())
		opts = &teststeps.SmoketestCodesphereOpts{
			BaseURL: "https://test.codesphere.com/api",
			Token:   "test-token",
			TeamID:  teamID,
			PlanID:  planID,
			Verbose: false, // Suppress log output in tests
			Timeout: 10 * time.Minute,
			Profile: "ci.yml",
			Steps:   []string{},
			Client:  mockClient,
		}
		c = codesphere.SmoketestCodesphereCmd{
			Opts: opts,
		}
	})

	AfterEach(func() {
		mockClient.AssertExpectations(GinkgoT())
	})

	Context("RunSmoketest", func() {
		Context("when no teamID is provided", func() {
			BeforeEach(func() {
				teamID = ""
			})
			Context("when no teams are returned by the API", func() {
				It("returns an error indicating no teams are available", func() {
					mockClient.EXPECT().ListTeams("").Return([]api.Team{}, nil).Once()

					err := c.RunSmoketest(context.Background())
					Expect(err).To(MatchError(ContainSubstring("no teams available")))
				})
			})
			Context("when no primary team is returned by the API", func() {
				It("uses the first team", func() {
					falseVal := false
					mockClient.EXPECT().ListTeams("").Return([]api.Team{
						{Id: 99, Name: "other team", IsFirst: &falseVal},
						{Id: 21, Name: "primary team", IsFirst: &falseVal},
					}, nil).Once()

					mockFullTestRun(mockClient, 99, 456, 789)

					err := c.RunSmoketest(context.Background())
					Expect(err).To(BeNil())
				})
			})
			It("uses the primary team of the user", func() {
				falseVal := false
				trueVal := true
				mockClient.EXPECT().ListTeams("").Return([]api.Team{
					{Id: 99, Name: "other team", IsFirst: &falseVal},
					{Id: 21, Name: "primary team", IsFirst: &trueVal},
				}, nil).Once()

				mockFullTestRun(mockClient, 21, 456, 789)

				err := c.RunSmoketest(context.Background())
				Expect(err).To(BeNil())
			})
		})
		Context("when no planID is provided", func() {
			BeforeEach(func() {
				planID = ""
			})
			Context("when no plans are returned by the API", func() {
				It("returns an error indicating no workspace plans are available", func() {
					mockClient.EXPECT().ListWorkspacePlans().Return([]api.WorkspacePlan{}, nil).Once()

					err := c.RunSmoketest(context.Background())
					Expect(err).To(MatchError(ContainSubstring("no workspace plans available")))
				})
			})
			It("fetches the first available plan ID", func() {
				mockClient.EXPECT().ListWorkspacePlans().Return([]api.WorkspacePlan{
					{Id: 42, Title: "small"},
					{Id: 1000, Title: "big"},
				}, nil).Once()

				mockFullTestRun(mockClient, teamIDInt, 42, 789)

				err := c.RunSmoketest(context.Background())
				Expect(err).To(BeNil())
			})
		})
		It("completes successfully with all steps", func() {
			mockFullTestRun(mockClient, teamIDInt, planIDInt, 789)

			err := c.RunSmoketest(context.Background())
			Expect(err).To(BeNil())
		})

		It("deletes workspace even on CreateWorkspace failure", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(0, fmt.Errorf("create failed")).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to create workspace")))
		})

		It("deletes workspace on SetEnvVar failure", func() {
			workspaceID := 789

			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(fmt.Errorf("setenv failed")).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to set environment variable")))
		})

		It("deletes workspace on ExecuteCommand failure", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			// Create ci.yml fails
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(fmt.Errorf("exec failed")).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to create ci.yml")))
		})

		It("deletes workspace on SyncLandscape failure", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			// Create ci.yml
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			// Create index.html
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(fmt.Errorf("sync failed")).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to sync landscape")))
		})

		It("deletes workspace on StartPipeline failure", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			// Create ci.yml
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			// Create index.html
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(fmt.Errorf("pipeline failed")).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to start pipeline")))
		})

		It("deletes workspace when run stage reaches failure state", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(nil).Once()

			mockClient.EXPECT().GetPipelineState(
				workspaceID,
				"run",
			).Return([]api.PipelineStatus{
				{State: "failure", Server: "customer-server", Replica: "replica-0"},
			}, nil).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("unexpected state")))
		})

		It("deletes workspace when run stage reaches aborted state", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(nil).Once()

			mockClient.EXPECT().GetPipelineState(
				workspaceID,
				"run",
			).Return([]api.PipelineStatus{
				{State: "aborted", Server: "customer-server", Replica: "replica-0"},
			}, nil).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("unexpected state")))
		})

		It("retries GetPipelineState on error and times out including the last error", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(nil).Once()

			mockClient.EXPECT().GetPipelineState(
				workspaceID,
				"run",
			).Return(nil, fmt.Errorf("connection refused")).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			opts.Timeout = 100 * time.Millisecond
			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("timed out")))
			Expect(err).To(MatchError(ContainSubstring("connection refused")))
		})

		It("does not return success when only IDE server is in running state", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil),
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(nil).Once()

			// Only IDE server running — must NOT be treated as success
			mockClient.EXPECT().GetPipelineState(
				workspaceID,
				"run",
			).Return([]api.PipelineStatus{
				{State: "running", Server: "codesphere-ide", Replica: "replica-0"},
			}, nil).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(nil).Once()

			opts.Timeout = 100 * time.Millisecond
			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("timed out")))
		})

		It("returns cleanup error when DeleteWorkspace fails", func() {
			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil), // empty workspace
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			// Create ci.yml
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> ci.yml")
				}),
			).Return(nil).Once()

			// Create index.html
			mockClient.EXPECT().ExecuteCommand(
				workspaceID,
				mock.MatchedBy(func(cmd string) bool {
					return strings.Contains(cmd, "> index.html")
				}),
			).Return(nil).Once()

			mockClient.EXPECT().SyncLandscape(
				workspaceID,
				"ci.yml",
			).Return(nil).Once()

			mockClient.EXPECT().StartPipeline(
				workspaceID,
				"ci.yml",
				"run",
			).Return(nil).Once()

			mockClient.EXPECT().GetPipelineState(
				workspaceID,
				"run",
			).Return([]api.PipelineStatus{
				{State: "running", Server: "customer-server", Replica: "replica-0"},
			}, nil).Once()

			mockClient.EXPECT().DeleteWorkspace(
				workspaceID,
			).Return(fmt.Errorf("delete failed")).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(MatchError(ContainSubstring("failed to delete workspace")))
		})

		It("deletes the workspace when cancelled while waiting for it to be running", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil),
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Run(func(int) { cancel() }).Return(false, nil).Once()

			mockClient.EXPECT().DeleteWorkspace(workspaceID).Return(nil).Once()

			err := c.RunSmoketest(ctx)
			Expect(err).To(MatchError(ContainSubstring("stopped waiting for workspace 789 to be running")))
			Expect(err).To(MatchError(context.Canceled))
		})

		It("reports the last status error when cancelled while waiting for the workspace", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil),
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Run(func(int) { cancel() }).Return(false, fmt.Errorf("connection refused")).Once()

			mockClient.EXPECT().DeleteWorkspace(workspaceID).Return(nil).Once()

			err := c.RunSmoketest(ctx)
			Expect(err).To(MatchError(context.Canceled))
			Expect(err).To(MatchError(ContainSubstring("connection refused")))
		})

		It("stops retrying the workspace creation once cancelled", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil),
			).Run(func(int, int, string, *string) { cancel() }).Return(0, fmt.Errorf("error 503: unavailable")).Once()

			err := c.RunSmoketest(ctx)
			Expect(err).To(MatchError(context.Canceled))
			Expect(err).To(MatchError(ContainSubstring("error 503")))
		})

		It("runs only specified steps when steps flag is set", func() {
			opts.Steps = []string{"createWorkspace", "setEnvVar"}

			mockClient.EXPECT().CreateWorkspace(
				teamIDInt,
				planIDInt,
				mock.AnythingOfType("string"),
				(*string)(nil),
			).Return(workspaceID, nil).Once()

			mockClient.EXPECT().WorkspaceRunning(workspaceID).Return(true, nil).Once()

			mockClient.EXPECT().SetEnvVar(
				workspaceID,
				"TEST_VAR",
				"smoketest",
			).Return(nil).Once()

			err := c.RunSmoketest(context.Background())
			Expect(err).To(BeNil())
		})
	})
})

var _ = Describe("AddSmoketestCodesphereCmd", func() {
	It("adds the smoketest codesphere command to the parent", func() {
		parent := &cobra.Command{}
		opts := &util.GlobalOptions{}
		codesphere.AddSmoketestCmd(parent, opts)

		found := false

		for _, c := range parent.Commands() {
			if c.Use == "codesphere" {
				found = true
				break
			}
		}

		Expect(found).To(BeTrue())
	})
})
