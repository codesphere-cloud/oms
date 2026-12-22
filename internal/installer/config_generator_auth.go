// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/prompt"
)

const (
	emailSignInFeature = "email-signin"
	emailSignUpFeature = "email-signup"
)

func (g *InstallConfig) collectAuthenticationConfig(prompter *prompt.StdinPrompter) error {
	log.Println("\n=== Sign-in and Sign-up Configuration ===")

	config := &g.Config.Codesphere
	signIn, configured := config.Features[emailSignInFeature]
	config.Features[emailSignInFeature] = prompter.Bool("Enable email and password sign-in", signIn || !configured)
	signUp, configured := config.Features[emailSignUpFeature]
	signUp = prompter.Bool("Enable email and password sign-up", signUp || !configured)
	config.Features[emailSignUpFeature] = signUp

	oidc := &files.OidcOAuthProvider{}
	if config.OAuth != nil && config.OAuth.Oidc != nil {
		oidc = config.OAuth.Oidc
	}

	useOIDC := prompter.Bool("Enable sign-in with an OpenID Connect identity provider", oidc.Enabled)
	if !config.Features[emailSignInFeature] && !useOIDC {
		return fmt.Errorf("enable email sign-in or OpenID Connect sign-in")
	}

	if useOIDC {
		if err := g.collectOIDCConfig(prompter, oidc); err != nil {
			return err
		}
	} else if config.OAuth != nil && config.OAuth.Oidc != nil {
		config.OAuth.Oidc.Enabled = false
	}

	if signUp || useOIDC {
		return collectAllowedSignUpDomains(prompter, config)
	}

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

	answer, err := prompter.ValidatedString("Restrict email sign-up and new OIDC accounts to specific email domains (yes/no)", defaultAnswer, validateYesNo)
	if err != nil {
		return fmt.Errorf("read sign-up restriction choice: %w", err)
	}

	restrict := strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
	if !restrict {
		if config.SignUp != nil {
			config.SignUp.Email = nil
		}

		return nil
	}

	var suffixes []string

	_, err = prompter.ValidatedString("Allowed email domains (comma-separated, e.g. example.com)", strings.Join(existing, ", "), func(answer string) error {
		var err error

		suffixes, err = parseAllowedDomains(answer)

		return err
	})
	if err != nil {
		return fmt.Errorf("read allowed email domains: %w", err)
	}

	config.SignUp = &files.SignUpConfig{Email: &files.SignUpEmailConfig{AllowedDomains: suffixes}}

	return nil
}

func validateYesNo(answer string) error {
	switch strings.ToLower(answer) {
	case "y", "yes", "n", "no":
		return nil
	default:
		return fmt.Errorf("enter yes or no")
	}
}

func parseAllowedDomains(answer string) ([]string, error) {
	domains := strings.Split(answer, ",")

	suffixes := make([]string, 0, len(domains))
	for _, entry := range domains {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		domain := strings.ToLower(strings.TrimPrefix(entry, "@"))
		if len(validation.IsDNS1123Subdomain(domain)) != 0 {
			return nil, fmt.Errorf("invalid allowed email domain %q", entry)
		}

		// Codesphere checks email suffixes. Include the @ to match the exact domain.
		suffix := "@" + domain
		if !slices.Contains(suffixes, suffix) {
			suffixes = append(suffixes, suffix)
		}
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
	log.Printf("Allow PKCE with S256 and these scopes: %s. The provider must return the user's email address.", strings.Join(oidcScopes(existing), ", "))

	name := prompter.String("OIDC provider display name", cmp.Or(existing.Name, files.DefaultOidcProviderName))

	issuerURL, err := prompter.ValidatedString("OIDC issuer URL from the identity provider", existing.IssuerURL, validateOIDCIssuer)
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

func validateOIDCIssuer(issuerURL string) error {
	issuer, err := url.Parse(issuerURL)
	if err != nil || issuer.Hostname() == "" || issuer.Scheme != "https" ||
		issuer.User != nil || issuer.RawQuery != "" || issuer.ForceQuery || issuer.Fragment != "" {
		return fmt.Errorf("OIDC issuer URL must be an absolute HTTPS URL without credentials, a query or a fragment")
	}

	return nil
}

func oidcScopes(provider *files.OidcOAuthProvider) []string {
	if provider != nil && len(provider.Scopes) > 0 {
		return provider.Scopes
	}

	return []string{"openid", "profile", "email"}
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
		Scopes:    oidcScopes(config.OAuth.Oidc),
	}
	vault.SetSecret(files.SecretEntry{Name: files.SecretOidcClientID, Fields: &files.SecretFields{Password: clientID}})
	vault.SetSecret(files.SecretEntry{Name: files.SecretOidcClientSecret, Fields: &files.SecretFields{Password: clientSecret}})
}
