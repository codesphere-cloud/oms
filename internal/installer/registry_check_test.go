// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("RegistryErrors", func() {
	var (
		config *files.RootConfig
		vault  *files.InstallVault
	)

	BeforeEach(func() {
		config = &files.RootConfig{Registry: &files.RegistryConfig{Server: "registry.example.com"}}
		vault = &files.InstallVault{Secrets: []files.SecretEntry{
			{Name: files.SecretRegistryUsername, Fields: &files.SecretFields{Password: "user"}},
			{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{Password: "secret"}},
		}}
	})

	It("server and both credentials -> no errors", func() {
		Expect(installer.RegistryErrors(config, vault)).To(BeEmpty())
	})

	It("no registry section -> registry.server error", func() {
		config.Registry = nil
		Expect(installer.RegistryErrors(config, vault)).To(ConsistOf(ContainSubstring("registry.server is required")))
	})

	It("empty registry password -> registryPassword error", func() {
		vault.SetSecret(files.SecretEntry{Name: files.SecretRegistryPassword, Fields: &files.SecretFields{}})
		Expect(installer.RegistryErrors(config, vault)).To(ConsistOf("vault secret registryPassword for registry.server is missing or empty"))
	})

	It("no registry username -> registryUsername error", func() {
		vault = &files.InstallVault{Secrets: vault.Secrets[1:]}
		Expect(installer.RegistryErrors(config, vault)).To(ConsistOf("vault secret registryUsername for registry.server is missing or empty"))
	})
})
