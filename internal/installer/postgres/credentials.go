// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PrepareVaultPassword supplies the superuser credential before the installer
// publishes the vault and deploys PostgreSQL.
func (b *Database) PrepareVaultPassword(installVault *files.InstallVault, vaultPath, key, vaultType string) error {
	configured := installVault.Password(files.SecretPostgresPassword)

	password, err := b.prepareSuperuserSecret(configured)
	if err != nil {
		return err
	}

	if configured == password {
		return nil
	}

	return savePassword(vaultPath, key, password, vaultType)
}

func (b *Database) prepareSuperuserSecret(configured string) (string, error) {
	cluster := &cnpgv1.Cluster{}

	err := b.KubeClient.Get(b.Context, client.ObjectKey{Name: ClusterName, Namespace: Namespace}, cluster)
	if err == nil {
		// Preserve the credential and Secret used by an existing installation.
		return b.existingSuperuserPassword(cluster.GetSuperuserSecretName(), configured)
	}

	if !apierrors.IsNotFound(err) && !apimeta.IsNoMatchError(err) {
		return "", fmt.Errorf("look up masterdata cluster: %w", err)
	}

	password := configured
	if password == "" {
		password, err = secrets.GeneratePassword(32)
		if err != nil {
			return "", fmt.Errorf("generate masterdata password: %w", err)
		}
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: vaultSuperuserSecret, Namespace: Namespace},
		Type:       corev1.SecretTypeBasicAuth,
		Data: map[string][]byte{
			corev1.BasicAuthUsernameKey: []byte("postgres"),
			cnpgSecretPasswordKey:       []byte(password),
		},
	}

	err = b.KubeClient.Create(b.Context, secret)
	if apierrors.IsAlreadyExists(err) {
		// On a retry, an earlier run may have created the Secret before
		// saving the vault or creating the Cluster.
		password, err = b.existingSuperuserPassword(secret.Name, configured)
		if err != nil {
			return "", err
		}

		b.superuserSecretName = secret.Name

		return password, nil
	}

	if err != nil {
		return "", fmt.Errorf("create masterdata superuser Secret: %w", err)
	}

	b.superuserSecretName = secret.Name

	return password, nil
}

func (b *Database) existingSuperuserPassword(secretName, configured string) (string, error) {
	password, err := b.readSecret(secretName, cnpgSecretPasswordKey)
	if err != nil {
		return "", err
	}

	if configured != "" && configured != password {
		return "", fmt.Errorf("vault postgresPassword differs from masterdata Secret %q", secretName)
	}

	return password, nil
}

// SyncPassword updates the vault used by OMS and the vault consumed by the
// packaged installer when an explicit --vault points at a different file.
func (b *Database) SyncPassword(vaultPath, key, secretsDir, vaultType string) error {
	password, err := b.waitForSuperuserPassword()
	if err != nil {
		return err
	}

	err = savePassword(vaultPath, key, password, vaultType)
	if err != nil {
		return err
	}

	if secretsDir == "" {
		return nil
	}

	componentVault := filepath.Join(secretsDir, "prod.vault.yaml")
	if filepath.Clean(vaultPath) == componentVault {
		return nil
	}

	return savePassword(componentVault, key, password, vaultType)
}

func (b *Database) waitForSuperuserPassword() (string, error) {
	var (
		password string
		lastErr  error
	)

	err := wait.PollUntilContextTimeout(b.Context, cnpgReadyPollInterval, cnpgReadyTimeout, true, func(ctx context.Context) (bool, error) {
		database := *b
		database.Context = ctx

		password, lastErr = database.ReadSuperuserPassword()
		if apierrors.IsForbidden(lastErr) || apierrors.IsUnauthorized(lastErr) {
			return false, lastErr
		}

		return lastErr == nil, nil
	})
	if err != nil {
		return "", fmt.Errorf("wait for masterdata superuser credentials: %w", errors.Join(err, lastErr))
	}

	return password, nil
}

func savePassword(path, key, password, vaultType string) error {
	store, err := vault.NewFromString(vaultType, vault.Options{Path: path, AgeKey: key})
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
