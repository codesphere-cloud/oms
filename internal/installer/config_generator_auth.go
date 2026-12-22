// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"
	"fmt"
	"log"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/codesphere-cloud/oms/internal/util"
)

const (
	emailSignInFeature = "email-signin"
	emailSignUpFeature = "email-signup"
)

func (g *InstallConfig) collectAuthenticationConfig(prompter *prompt.StdinPrompter) error {
	log.Println("\n=== Sign-in and Sign-up Configuration ===")

	config := &g.Config.Codesphere
	signIn, configured := config.Features[emailSignInFeature]
	signIn = prompter.Bool("Enable email and password sign-in", signIn || !configured)
	config.Features[emailSignInFeature] = signIn
	signUp, configured := config.Features[emailSignUpFeature]
	signUp = prompter.Bool("Enable email and password sign-up", signUp || !configured)
	config.Features[emailSignUpFeature] = signUp

	oidc := &files.OidcOAuthProvider{}
	if config.OAuth != nil && config.OAuth.Oidc != nil {
		oidc = config.OAuth.Oidc
	}

	useOIDC := prompter.Bool("Enable sign-in with an OpenID Connect identity provider", oidc.Enabled)
	if !signIn && !useOIDC {
		return fmt.Errorf("enable email sign-in or OpenID Connect sign-in")
	}

	if err := g.configureOIDCSignIn(prompter, oidc, useOIDC); err != nil {
		return err
	}

	if signUp || useOIDC {
		return collectAllowedSignUpDomains(prompter, config)
	}

	return nil
}

func (g *InstallConfig) configureOIDCSignIn(prompter *prompt.StdinPrompter, oidc *files.OidcOAuthProvider, enabled bool) error {
	if enabled {
		return g.collectOIDCConfig(prompter, oidc)
	}

	oidc.Enabled = false

	return nil
}

func collectAllowedSignUpDomains(prompter *prompt.StdinPrompter, config *files.CodesphereConfig) error {
	var existing []string
	if config.SignUp != nil && config.SignUp.Email != nil {
		existing = config.SignUp.Email.AllowedDomains
	}

	defaultAnswer := "no"
	if len(existing) > 0 {
		defaultAnswer = "yes"
	}

	restrict, err := prompt.ReadValidated(prompter, "Restrict email sign-up and new OIDC accounts to specific email domains (yes/no)", defaultAnswer, parseYesNo)
	if err != nil {
		return fmt.Errorf("read sign-up restriction choice: %w", err)
	}

	if !restrict {
		if config.SignUp != nil {
			config.SignUp.Email = nil
		}

		return nil
	}

	suffixes, err := prompt.ReadValidated(prompter, "Allowed email domains (comma-separated, e.g. example.com)", strings.Join(existing, ", "), parseAllowedDomains)
	if err != nil {
		return fmt.Errorf("read allowed email domains: %w", err)
	}

	config.SignUp = &files.SignUpConfig{Email: &files.SignUpEmailConfig{AllowedDomains: suffixes}}

	return nil
}

func parseYesNo(answer string) (bool, error) {
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return false, fmt.Errorf("enter yes or no")
	}
}

func parseAllowedDomains(answer string) ([]string, error) {
	var suffixes []string

	for entry := range strings.SplitSeq(answer, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		domain := strings.ToLower(strings.TrimPrefix(entry, "@"))
		if len(validation.IsDNS1123Subdomain(domain)) != 0 {
			return nil, fmt.Errorf("invalid allowed email domain %q", entry)
		}

		// Codesphere checks email suffixes. Include the @ to match the exact domain.
		suffixes = util.AppendUnique(suffixes, "@"+domain)
	}

	if len(suffixes) == 0 {
		return nil, fmt.Errorf("at least one email domain is required when restricting sign-up")
	}

	return suffixes, nil
}

func (g *InstallConfig) collectOIDCConfig(prompter *prompt.StdinPrompter, existing *files.OidcOAuthProvider) error {
	redirectURI := (&url.URL{Scheme: "https", Host: g.Config.Codesphere.Domain, Path: "/ide"}).String()

	log.Println("Register a confidential web application in your identity provider and enable Authorization Code flow with client secret authentication.")
	log.Printf("Register this exact redirect URI: %s", redirectURI)
	log.Println("Allow S256 PKCE if supported by your Codesphere release. Require it at the identity provider only when all clients support it.")
	log.Printf("Allow these scopes: %s. The provider must return the user's email address.", strings.Join(existing.EffectiveScopes(), ", "))

	name := prompter.String("OIDC provider display name", cmp.Or(existing.Name, files.DefaultOidcProviderName))

	issuerURL, err := prompt.ReadValidated(prompter, "OIDC issuer URL from the identity provider", existing.IssuerURL, parseOIDCIssuer)
	if err != nil {
		return fmt.Errorf("read OIDC issuer URL: %w", err)
	}

	if g.Vault == nil {
		g.Vault = &files.InstallVault{}
	}

	clientID := prompter.String("OIDC client ID", g.Vault.Password(files.SecretOidcClientID))

	clientSecret, err := prompter.Secret("OIDC client secret")
	if err != nil {
		return fmt.Errorf("read OIDC client secret: %w", err)
	}

	clientSecret = cmp.Or(clientSecret, g.Vault.Password(files.SecretOidcClientSecret))
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("OIDC client ID and client secret are required when OIDC sign-in is enabled")
	}

	ConfigureOIDC(&g.Config.Codesphere, g.Vault, name, issuerURL, clientID, clientSecret)

	return nil
}

func parseOIDCIssuer(issuerURL string) (string, error) {
	issuer, err := url.Parse(issuerURL)
	if err != nil || issuer.Hostname() == "" || issuer.Scheme != "https" ||
		issuer.User != nil || issuer.RawQuery != "" || issuer.ForceQuery || issuer.Fragment != "" {
		return "", fmt.Errorf("OIDC issuer URL must be an absolute HTTPS URL without credentials, a query or a fragment")
	}

	return issuerURL, nil
}

// ConfigureOIDC sets up the provider and stores its credentials in the install vault.
func ConfigureOIDC(config *files.CodesphereConfig, vault *files.InstallVault, name, issuerURL, clientID, clientSecret string) {
	if config.OAuth == nil {
		config.OAuth = &files.OAuthProvidersConfig{}
	}

	config.OAuth.Oidc = &files.OidcOAuthProvider{
		Type:      "oidc",
		Enabled:   true,
		Name:      cmp.Or(name, files.DefaultOidcProviderName),
		IssuerURL: issuerURL,
		Scopes:    config.OAuth.Oidc.EffectiveScopes(),
	}
	vault.SetSecret(files.SecretEntry{Name: files.SecretOidcClientID, Fields: &files.SecretFields{Password: clientID}})
	vault.SetSecret(files.SecretEntry{Name: files.SecretOidcClientSecret, Fields: &files.SecretFields{Password: clientSecret}})
}
