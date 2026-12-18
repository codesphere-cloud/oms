// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/prompt"
)

type pendingRegistryKey struct {
	ctx     context.Context
	secrets []string
}

func (g *InstallConfig) chooseInstallationKey(ctx context.Context, prompter prompt.Prompter, passwordKey string) bool {
	if g.pendingRegistryKey == nil {
		if strings.TrimSpace(os.Getenv("OMS_PORTAL_API_KEY")) == "" ||
			!prompter.Bool("Create a separate OMS Portal API key for this installation using OMS_PORTAL_API_KEY", false) {
			return false
		}

		g.pendingRegistryKey = &pendingRegistryKey{ctx: ctx}
	}

	g.pendingRegistryKey.secrets = append(g.pendingRegistryKey.secrets, passwordKey)

	return true
}

func (g *InstallConfig) willGenerateRegistryPassword(passwordKey string) bool {
	return g.pendingRegistryKey != nil && slices.Contains(g.pendingRegistryKey.secrets, passwordKey)
}

func (g *InstallConfig) writeVaultWithInstallationKey(store vault.Vault) error {
	pending := g.pendingRegistryKey

	// Issue the key at write time so abandoning the wizard does not create one.
	name := []rune("Codesphere installation: " + g.Config.Codesphere.Domain)

	const maxKeyNameLength = 100

	ctx, cancel := context.WithTimeout(pending.ctx, 30*time.Second)
	defer cancel()

	key, err := portal.NewPortalClient(ctx).RegisterInstallationAPIKey(string(name[:min(len(name), maxKeyNameLength)]))
	if err != nil {
		return fmt.Errorf("create installation API key: %w", err)
	}

	if key.KeyID == "" {
		return fmt.Errorf("OMS Portal returned an installation key without an ID")
	}

	if key.APIKey == "" {
		return removeInstallationKey(pending.ctx, key.KeyID, errors.New("OMS Portal returned an installation key without a credential"))
	}

	next := &files.InstallVault{Secrets: slices.Clone(g.Vault.Secrets)}
	for _, secret := range pending.secrets {
		next.SetSecret(files.SecretEntry{Name: secret, Fields: &files.SecretFields{Password: key.APIKey}})
	}

	if err := store.Save(next); err != nil {
		return removeInstallationKey(pending.ctx, key.KeyID, fmt.Errorf("failed to write vault: %w", err))
	}

	g.Vault = next
	g.pendingRegistryKey = nil

	log.Printf("Saved installation API key %s in the install vault. It expires on %s.", key.KeyID, key.ExpiresAt.Format(time.DateOnly))

	return nil
}

func removeInstallationKey(ctx context.Context, keyID string, cause error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	if err := portal.NewPortalClient(cleanupCtx).DeleteOwnedAPIKey(keyID); err != nil {
		return errors.Join(cause, fmt.Errorf("failed to delete unused installation API key %s: %w", keyID, err))
	}

	return cause
}
