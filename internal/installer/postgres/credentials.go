// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"
	"path/filepath"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
)

// SyncPassword updates the vault used by OMS and the vault consumed by the
// packaged installer when an explicit --vault points at a different file.
func (b *Database) SyncPassword(vaultPath, key, secretsDir string) error {
	password, err := b.ReadSuperuserPassword()
	if err != nil {
		return err
	}

	if err := savePassword(vaultPath, key, password); err != nil {
		return err
	}

	if secretsDir == "" {
		return nil
	}

	componentVault := filepath.Join(secretsDir, "prod.vault.yaml")
	if filepath.Clean(vaultPath) == componentVault {
		return nil
	}

	return savePassword(componentVault, key, password)
}

func savePassword(path, key, password string) error {
	store, err := vault.New(vault.TypeSOPS, vault.Options{Path: path, AgeKey: key})
	if err != nil {
		return fmt.Errorf("open installer vault %s: %w", path, err)
	}

	state, err := store.Load()
	if err != nil {
		return fmt.Errorf("read installer vault %s: %w", path, err)
	}

	entry := state.GetSecret(files.SecretPostgresPassword)
	if entry != nil && entry.Fields != nil && entry.Fields.Password == password {
		return nil
	}

	state.SetSecret(files.SecretEntry{Name: files.SecretPostgresPassword, Fields: &files.SecretFields{Password: password}})

	if err := store.Save(state); err != nil {
		return fmt.Errorf("save masterdata password to %s: %w", path, err)
	}

	return nil
}
