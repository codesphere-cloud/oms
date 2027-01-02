// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

var _ = Describe("ResolveVaultPath", func() {
	It("returns the explicit vault path when set", func() {
		path, err := installer.ResolveVaultPath("/some/vault.yaml", files.RootConfig{
			Secrets: files.SecretsConfig{BaseDir: "/ignored"},
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal("/some/vault.yaml"))
	})

	It("falls back to prod.vault.yaml in the config secrets baseDir", func() {
		path, err := installer.ResolveVaultPath("", files.RootConfig{
			Secrets: files.SecretsConfig{BaseDir: "/base"},
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal(filepath.Join("/base", "prod.vault.yaml")))
	})

	It("treats a whitespace-only vault path as unset", func() {
		path, err := installer.ResolveVaultPath("   ", files.RootConfig{
			Secrets: files.SecretsConfig{BaseDir: "/base"},
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal(filepath.Join("/base", "prod.vault.yaml")))
	})

	It("fails when neither vault path nor secrets baseDir is set", func() {
		_, err := installer.ResolveVaultPath("", files.RootConfig{})
		Expect(err).To(MatchError(ContainSubstring("vault path is not set")))
	})
})
