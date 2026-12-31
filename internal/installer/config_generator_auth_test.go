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

	answersFrom := func(answers string) *prompt.StdinPrompter {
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

		return prompt.NewPrompter(context.Background(), true)
	}

	collect := func(answers string) error {
		return config.collectAuthenticationConfig(answersFrom(answers))
	}

	It("keeps saved vault secrets on blank input and accepts a replacement", func() {
		const key = files.SecretOpenBaoPassword
		config.setVaultPassword(key, "saved-password")

		prompter := answersFrom("\nreplacement-password\n")

		Expect(config.collectVaultSecret(prompter, "OpenBao password", key)).To(Succeed())
		Expect(config.Vault.Password(key)).To(Equal("saved-password"))
		Expect(config.collectVaultSecret(prompter, "OpenBao password", key)).To(Succeed())
		Expect(config.Vault.Password(key)).To(Equal("replacement-password"))
	})

	It("allows restricting email sign-up to exact domains", func() {
		Expect(collect("yes\nyes\nno\nyes\nExample.com, @example.com, corp.example.net\n")).To(Succeed())
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signin", true))
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signup", true))
		Expect(config.Config.Codesphere.SignUp.Email.AllowedDomains).To(Equal([]string{"@example.com", "@corp.example.net"}))
	})

	It("retries a mistyped restriction answer and invalid email domain", func() {
		config.Config.Codesphere.SignUp = &files.SignUpConfig{Email: &files.SignUpEmailConfig{AllowedDomains: []string{"@existing.example.com"}}}

		Expect(collect("ye\nyes\nyes\nno\nye\nyes\nbad domain\nnew.example.com\n")).To(Succeed())
		Expect(config.Config.Codesphere.SignUp.Email.AllowedDomains).To(Equal([]string{"@new.example.com"}))
	})

	It("requires an answer after a restriction prompt typo", func() {
		Expect(collect("yes\nyes\nno\nye\n")).To(MatchError(ContainSubstring("enter yes or no")))
	})

	It("configures OIDC-only sign-in and keeps the credentials in the vault", func() {
		config.Vault = nil

		Expect(collect("no\nno\nyes\nCompany SSO\nhttps://idp.example.com/issuer\nclient-id\nclient-secret\nno\n")).To(Succeed())
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signin", false))
		Expect(config.Config.Codesphere.Features).To(HaveKeyWithValue("email-signup", false))
		Expect(config.Config.Codesphere.OAuth.Oidc).To(Equal(&files.OidcOAuthProvider{
			Type: "oidc", Enabled: true, Name: "Company SSO", IssuerURL: "https://idp.example.com/issuer",
			Scopes: []string{"openid", "email", "profile"},
		}))
		Expect(config.Vault.Password(files.SecretOidcClientID)).To(Equal("client-id"))
		Expect(config.Vault.Password(files.SecretOidcClientSecret)).To(Equal("client-secret"))
	})

	It("retries the OIDC issuer and preserves existing custom scopes", func() {
		config.Config.Codesphere.OAuth = &files.OAuthProvidersConfig{Oidc: &files.OidcOAuthProvider{
			Enabled: true, Scopes: []string{"openid", "company-profile", "email"},
		}}

		Expect(collect("yes\nno\nyes\nSSO\nhttp://idp.example.com\nhttps://idp.example.com\nclient-id\nclient-secret\nno\n")).To(Succeed())
		Expect(config.Config.Codesphere.OAuth.Oidc.IssuerURL).To(Equal("https://idp.example.com"))
		Expect(config.Config.Codesphere.OAuth.Oidc.Scopes).To(HaveExactElements("openid", "company-profile", "email"))
	})

	It("requires a sign-in method", func() {
		Expect(collect("no\nno\nno\n")).To(MatchError("enable email sign-in or OpenID Connect sign-in"))
	})

	It("requires an HTTPS OIDC issuer", func() {
		Expect(collect("no\nno\nyes\nSSO\nhttp://idp.example.com\n")).To(MatchError(ContainSubstring("absolute HTTPS URL")))
	})
})
