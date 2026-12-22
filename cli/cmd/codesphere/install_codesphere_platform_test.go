// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"os"
	"path/filepath"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("requireAgentSessionRenewSecret", func() {
	optsWithVault := func(entries ...files.SecretEntry) *InstallCodesphereOpts {
		vaultYAML, err := (&files.InstallVault{Secrets: entries}).Marshal()
		Expect(err).ToNot(HaveOccurred())

		vaultPath := filepath.Join(GinkgoT().TempDir(), "prod.vault.yaml")
		Expect(os.WriteFile(vaultPath, vaultYAML, 0600)).To(Succeed())

		return &InstallCodesphereOpts{Vault: vaultPath, VaultType: string(vault.TypePlain)}
	}

	It("given a vault with the secret, when checked, then the install may continue", func() {
		opts := optsWithVault(files.SecretEntry{
			Name:   files.SecretWsProxyAgentSessionRenewSecret,
			Fields: &files.SecretFields{Password: "codesphere-test-renew-secret"},
		})

		Expect(requireAgentSessionRenewSecret(opts, files.RootConfig{})).To(Succeed())
	})

	It("given a vault written before the secret existed, when checked, then the error names the command that adds it", func() {
		opts := optsWithVault()

		Expect(requireAgentSessionRenewSecret(opts, files.RootConfig{})).To(MatchError(And(
			ContainSubstring(files.SecretWsProxyAgentSessionRenewSecret),
			ContainSubstring("oms update install-config"),
		)))
	})

	It("given a secret without a password, when checked, then it counts as missing", func() {
		opts := optsWithVault(files.SecretEntry{Name: files.SecretWsProxyAgentSessionRenewSecret})

		Expect(requireAgentSessionRenewSecret(opts, files.RootConfig{})).To(MatchError(ContainSubstring("oms update install-config")))
	})

	It("given a skipped codesphere step, when checked, then the vault is not needed", func() {
		opts := &InstallCodesphereOpts{SkipSteps: []string{installer.CodesphereStep}}

		Expect(requireAgentSessionRenewSecret(opts, files.RootConfig{})).To(Succeed())
	})
})
