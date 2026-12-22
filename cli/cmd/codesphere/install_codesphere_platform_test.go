// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("requireAgentGrantIDSecret", func() {
	const vaultPath = "prod.vault.yaml"

	var (
		fileIO *intutil.MockFileIO
		opts   *InstallCodesphereOpts
	)

	BeforeEach(func() {
		fileIO = intutil.NewMockFileIO(GinkgoT())
		opts = &InstallCodesphereOpts{Vault: vaultPath, VaultType: string(vault.TypePlain)}
	})

	vaultHolds := func(entries ...files.SecretEntry) {
		vaultYAML, err := (&files.InstallVault{Secrets: entries}).Marshal()
		Expect(err).ToNot(HaveOccurred())

		fileIO.EXPECT().ReadFile(vaultPath).Return(vaultYAML, nil)
	}

	It("given a vault with the secret, when checked, then the install may continue", func() {
		vaultHolds(files.SecretEntry{
			Name:   files.SecretWsProxyAgentGrantIDSecret,
			Fields: &files.SecretFields{Password: "codesphere-test-grant-id-secret"},
		})

		Expect(requireAgentGrantIDSecret(opts, files.RootConfig{}, fileIO)).To(Succeed())
	})

	It("given a vault written before the secret existed, when checked, then the error names the command that adds it", func() {
		vaultHolds()

		Expect(requireAgentGrantIDSecret(opts, files.RootConfig{}, fileIO)).To(MatchError(And(
			ContainSubstring(files.SecretWsProxyAgentGrantIDSecret),
			ContainSubstring("oms update install-config"),
		)))
	})

	It("given a secret without a password, when checked, then it counts as missing", func() {
		vaultHolds(files.SecretEntry{Name: files.SecretWsProxyAgentGrantIDSecret})

		Expect(requireAgentGrantIDSecret(opts, files.RootConfig{}, fileIO)).To(MatchError(ContainSubstring("oms update install-config")))
	})

	It("given a skipped codesphere step, when checked, then the vault is not read", func() {
		opts.SkipSteps = []string{installer.CodesphereStep}

		Expect(requireAgentGrantIDSecret(opts, files.RootConfig{}, fileIO)).To(Succeed())
	})
})
