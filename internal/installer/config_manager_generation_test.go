// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.yaml.in/yaml/v3"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
)

var _ = Describe("Generated install config round-trip", func() {
	DescribeTable("profiles generate a valid, reloadable install config",
		func(profile string) {
			manager := newPlainInstallConfigManager()

			err := manager.ApplyProfile(profile)
			Expect(err).NotTo(HaveOccurred())

			// A freshly generated config must already pass validation without warnings.
			validationWarnings := manager.ValidateInstallConfig()
			Expect(validationWarnings).To(BeEmpty(),
				"profile %s produced an invalid config: %v", profile, validationWarnings)

			// Secrets generation must succeed (pure Go crypto, no external tools).
			Expect(manager.GenerateSecrets(secrets.DefaultSSHKeyType)).To(Succeed())

			// Structural invariant: MetalLB lives under cluster, not at the root.
			config := manager.GetInstallConfig()
			Expect(config.Cluster.MetalLB).NotTo(BeNil(),
				"profile %s must configure cluster.metallb", profile)

			// Write both files to a temp dir. init install-config produces a
			// plaintext vault that is SOPS-encrypted later, so use the
			// unencrypted write path.
			dir := GinkgoT().TempDir()
			configPath := filepath.Join(dir, "config.yaml")
			vaultPath := filepath.Join(dir, "prod.vault.yaml")

			Expect(manager.WriteInstallConfig(configPath, false)).To(Succeed())
			Expect(manager.WriteVault(vaultPath, false)).To(Succeed())

			// The written config must be valid YAML with cluster.metallb (not root metallb).
			raw, err := os.ReadFile(configPath)
			Expect(err).NotTo(HaveOccurred())

			var doc map[string]interface{}
			Expect(yaml.Unmarshal(raw, &doc)).To(Succeed())
			Expect(doc).NotTo(HaveKey("metallb"),
				"profile %s must not emit metallb at the root of config.yaml", profile)
			cluster, ok := doc["cluster"].(map[string]interface{})
			Expect(ok).To(BeTrue(), "profile %s must emit a cluster mapping", profile)
			Expect(cluster).To(HaveKey("metallb"))

			// Reload the config from disk through the full render+unmarshal path
			// and re-validate: round-trip must be lossless and valid.
			reloaded := newPlainInstallConfigManager()
			Expect(reloaded.LoadInstallConfigFromFile(configPath)).To(Succeed())
			reloadedWarnings := reloaded.ValidateInstallConfig()
			Expect(reloadedWarnings).To(BeEmpty(),
				"reloaded config for profile %s is invalid: %v", profile, reloadedWarnings)

			// Reload the (unencrypted) vault and validate all required secrets exist.
			Expect(reloaded.LoadVaultFromFileOrCreate(vaultPath)).To(Succeed())
			Expect(reloaded.ValidateVault()).To(BeEmpty(),
				"vault for profile %s is invalid: %v", profile, reloaded.ValidateVault())
		},
		Entry("dev profile", installer.PROFILE_DEV),
		Entry("minimal profile", installer.PROFILE_MINIMAL),
		Entry("production profile", installer.PROFILE_PROD),
	)
})
