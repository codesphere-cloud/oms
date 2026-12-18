// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/codesphere-cloud/oms/cli/cmd/k0s"
	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	k0sinstaller "github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/installer/node"
)

var _ = Describe("UninstallK0sCmd", func() {
	var (
		c              k0s.UninstallK0sCmd
		mockNodeClient *node.MockNodeClient
		nodes          []*node.Node
	)

	newNode := func(ip string) *node.Node {
		return &node.Node{Name: ip, ExternalIP: ip, NodeClient: mockNodeClient}
	}

	BeforeEach(func() {
		mockNodeClient = node.NewMockNodeClient(GinkgoT())
		nodes = []*node.Node{newNode("10.0.0.1"), newNode("10.0.0.2")}
		c = k0s.UninstallK0sCmd{
			Opts:          k0s.UninstallK0sOpts{GlobalOptions: &util.GlobalOptions{}, Force: true},
			ConfirmReader: strings.NewReader(""),
		}
	})

	Context("RunE method", func() {
		var tempDir string

		BeforeEach(func() {
			var err error

			tempDir, err = os.MkdirTemp("", "uninstall-k0s-test-*")
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			_ = os.RemoveAll(tempDir)
		})

		It("fails for an install-config with external Kubernetes", func() {
			configData, err := yaml.Marshal(&files.RootConfig{
				Kubernetes: files.KubernetesConfig{ManagedByCodesphere: false},
			})
			Expect(err).NotTo(HaveOccurred())

			c.Opts.InstallConfig = filepath.Join(tempDir, "install-config.yaml")
			Expect(os.WriteFile(c.Opts.InstallConfig, configData, 0644)).To(Succeed())

			err = c.RunE(nil, nil)
			Expect(err).To(MatchError(ContainSubstring("only supported for Codesphere-managed Kubernetes")))
		})

		It("fails when the install-config does not exist", func() {
			c.Opts.InstallConfig = filepath.Join(tempDir, "missing.yaml")

			err := c.RunE(nil, nil)
			Expect(err).To(MatchError(ContainSubstring("failed to load install-config")))
		})
	})

	Context("UninstallK0s method", func() {
		It("uninstalls k0s and reboots every node", func() {
			for _, n := range nodes {
				mockNodeClient.EXPECT().RunCommand(n, "root", k0sinstaller.UninstallScript()).Return(nil).Once()
				mockNodeClient.EXPECT().RunCommand(n, "root", k0sinstaller.K0sRebootCommand).Return(nil).Once()
			}

			Expect(c.UninstallK0s(context.Background(), nodes)).To(Succeed())
		})

		It("does not reboot with --skip-reboot", func() {
			c.Opts.SkipReboot = true

			for _, n := range nodes {
				mockNodeClient.EXPECT().RunCommand(n, "root", k0sinstaller.UninstallScript()).Return(nil).Once()
			}

			Expect(c.UninstallK0s(context.Background(), nodes)).To(Succeed())
		})

		It("continues with the remaining nodes and skips the reboot of failed ones", func() {
			mockNodeClient.EXPECT().RunCommand(nodes[0], "root", k0sinstaller.UninstallScript()).Return(errors.New("connection refused")).Once()
			mockNodeClient.EXPECT().RunCommand(nodes[1], "root", k0sinstaller.UninstallScript()).Return(nil).Once()
			mockNodeClient.EXPECT().RunCommand(nodes[1], "root", k0sinstaller.K0sRebootCommand).Return(nil).Once()

			err := c.UninstallK0s(context.Background(), nodes)
			Expect(err).To(MatchError(ContainSubstring("failed to uninstall k0s from 10.0.0.1")))
			Expect(err).To(MatchError(ContainSubstring("connection refused")))
		})

		It("reports reboot failures", func() {
			c.Opts.SkipReboot = false

			mockNodeClient.EXPECT().RunCommand(nodes[0], "root", k0sinstaller.UninstallScript()).Return(nil).Once()
			mockNodeClient.EXPECT().RunCommand(nodes[0], "root", k0sinstaller.K0sRebootCommand).Return(errors.New("boom")).Once()

			err := c.UninstallK0s(context.Background(), nodes[:1])
			Expect(err).To(MatchError(ContainSubstring("failed to reboot 10.0.0.1")))
		})

		It("fails without nodes", func() {
			err := c.UninstallK0s(context.Background(), nil)
			Expect(err).To(MatchError(ContainSubstring("does not contain any Kubernetes nodes")))
		})

		It("runs after the uninstall is confirmed", func() {
			c.Opts.Force = false
			c.Opts.SkipReboot = true
			c.ConfirmReader = strings.NewReader("yes\n")

			for _, n := range nodes {
				mockNodeClient.EXPECT().RunCommand(n, "root", k0sinstaller.UninstallScript()).Return(nil).Once()
			}

			Expect(c.UninstallK0s(context.Background(), nodes)).To(Succeed())
		})

		It("aborts without touching any node when the uninstall is not confirmed", func() {
			c.Opts.Force = false
			c.ConfirmReader = strings.NewReader("no\n")

			err := c.UninstallK0s(context.Background(), nodes)
			Expect(err).To(MatchError("uninstall not confirmed, aborting"))
		})

		It("stops uninstalling from further nodes once cancelled", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mockNodeClient.EXPECT().RunCommand(nodes[0], "root", k0sinstaller.UninstallScript()).
				Run(func(*node.Node, string, string) { cancel() }).Return(nil).Once()

			err := c.UninstallK0s(ctx, nodes)
			Expect(err).To(MatchError(ContainSubstring("k0s uninstall cancelled, remaining nodes were not touched")))
			Expect(err).To(MatchError(context.Canceled))
		})

		It("does not reboot any node once cancelled", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mockNodeClient.EXPECT().RunCommand(nodes[0], "root", k0sinstaller.UninstallScript()).Return(nil).Once()
			mockNodeClient.EXPECT().RunCommand(nodes[1], "root", k0sinstaller.UninstallScript()).
				Run(func(*node.Node, string, string) { cancel() }).Return(errors.New("connection refused")).Once()

			err := c.UninstallK0s(ctx, nodes)
			Expect(err).To(MatchError(context.Canceled))
			Expect(err).To(MatchError(ContainSubstring("failed to uninstall k0s from 10.0.0.2")))
		})

		It("aborts without touching any node when cancelled at the confirmation", func() {
			c.Opts.Force = false
			confirmation, writer := io.Pipe()

			DeferCleanup(func() { Expect(writer.Close()).To(Succeed()) })

			c.ConfirmReader = confirmation

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := c.UninstallK0s(ctx, nodes)
			Expect(err).To(MatchError(ContainSubstring("failed to read confirmation")))
			Expect(err).To(MatchError(context.Canceled))
		})
	})
})
