// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"os"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Install config authentication", func() {
	var config *InstallConfig

	BeforeEach(func() {
		config = &InstallConfig{Config: &files.RootConfig{}, Vault: &files.InstallVault{}}
		Expect(config.ApplyProfile(ProfileDev)).To(Succeed())
	})

	collect := func(answers string) error {
		reader, writer, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())

		originalStdin := os.Stdin
		os.Stdin = reader

		DeferCleanup(func() {
			os.Stdin = originalStdin

			Expect(reader.Close()).To(Succeed())
		})

		_, err = writer.WriteString(answers)
		Expect(err).NotTo(HaveOccurred())
		Expect(writer.Close()).To(Succeed())

		return config.collectAuthenticationConfig(prompt.NewPrompter(context.Background(), true))
	}

	It("allows restricting email sign-up to exact domains", func() {
		Expect(collect("yes\nyes\nno\nyes\nExample.com, @example.com, corp.example.net\n")).To(Succeed())
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signin", true))
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signup", true))
		Expect(config.Config.Codesphere.SignUp.Email.AllowedDomains).To(Equal([]string{"@example.com", "@corp.example.net"}))
	})

	It("configures OIDC-only sign-in and keeps the credentials in the vault", func() {
		Expect(collect("no\nno\nyes\nCompany SSO\nhttps://idp.example.com/issuer\nclient-id\nclient-secret\nno\n")).To(Succeed())
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signin", false))
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signup", false))
		Expect(config.Config.Codesphere.OAuth.Oidc).To(Equal(&files.OidcOAuthProvider{
			Type: "oidc", Enabled: true, Name: "Company SSO", IssuerURL: "https://idp.example.com/issuer",
			Scopes: []string{"openid", "profile", "email"},
		}))
		Expect(config.Vault.Password(files.SecretOidcClientID)).To(Equal("client-id"))
		Expect(config.Vault.Password(files.SecretOidcClientSecret)).To(Equal("client-secret"))
	})

	It("requires a sign-in method", func() {
		Expect(collect("no\nno\nno\n")).To(MatchError("enable email sign-in or OpenID Connect sign-in"))
	})

	It("requires an HTTPS OIDC issuer", func() {
		Expect(collect("no\nno\nyes\nSSO\nhttp://idp.example.com\n")).To(MatchError(ContainSubstring("absolute HTTPS URL")))
	})
})
