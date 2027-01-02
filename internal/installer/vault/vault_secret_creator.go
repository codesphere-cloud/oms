// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package vault

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
	"github.com/codesphere-cloud/oms/internal/util"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// VaultSecretNamespace and VaultSecretName identify the Kubernetes secret that holds the vault contents.
const (
	VaultSecretNamespace = "codesphere"
	VaultSecretName      = "cs-vault"
)

// PasswordKey is the key of the secret holding the password of a vault entry with fields, and so
// the property a consumer such as an ExternalSecret reads it by.
func PasswordKey(entry string) string {
	return entry + ".password"
}

// UsernameKey is the key of the secret holding the username of a vault entry with fields.
func UsernameKey(entry string) string {
	return entry + ".username"
}

// SecretCreator creates the Kubernetes secret that holds the vault contents.
type SecretCreator struct {
	client client.Client
}

// NewVaultSecretCreator returns a SecretCreator that uses the given Kubernetes client.
func NewVaultSecretCreator(c client.Client) *SecretCreator {
	return &SecretCreator{client: c}
}

// CreateSecretFromFile decrypts a SOPS-encrypted vault file and creates or
// updates a Kubernetes secret with its contents in the target cluster.
//
// Each vault entry is mapped to one or more secret keys:
//   - File entries produce a single key equal to the entry name.
//   - Field entries produce "entryName.password" and, when present, "entryName.username".
func (v *SecretCreator) CreateSecretFromFile(ctx context.Context, vaultFile, ageKeyPath, namespace, secretName string) error {
	backend, err := New(TypeSOPS, Options{Path: vaultFile, AgeKey: ageKeyPath})
	if err != nil {
		return err
	}

	return v.CreateSecretFromStore(ctx, backend, namespace, secretName)
}

// CreateSecretFromStore loads secrets through the abstract vault and syncs them
// to a Kubernetes secret.
func (v *SecretCreator) CreateSecretFromStore(ctx context.Context, store Vault, namespace, secretName string) error {
	data, err := store.Load()
	if err != nil {
		return fmt.Errorf("failed to load vault: %w", err)
	}

	return v.CreateSecretFromVault(ctx, data, namespace, secretName)
}

// CreateSecretFromVault signs fresh service account tokens into vault and creates or updates a
// Kubernetes secret with its contents in the target cluster.
//
// Each vault entry is mapped to one or more secret keys:
//   - File entries produce a single key equal to the entry name.
//   - Field entries produce "entryName.password" and, when present, "entryName.username".
func (v *SecretCreator) CreateSecretFromVault(ctx context.Context, vault *files.InstallVault, namespace, secretName string) error {
	// Always create new service accounts tokens during creation to ensure they are always valid and updated.
	if err := secrets.EnsureServiceAccountTokens(vault); err != nil {
		return fmt.Errorf("failed to ensure service account tokens: %w", err)
	}

	secretData, err := vaultToSecretData(vault)
	if err != nil {
		return err
	}

	if err := v.ensureNamespace(ctx, namespace); err != nil {
		return err
	}

	secret := &corev1.Secret{
		Name:      secretName,
		Namespace: namespace,
	}

	_, err = controllerutil.CreateOrUpdate(ctx, v.client, secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = secretData

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to apply secret to cluster: %w", err)
	}

	log.Printf("Successfully created secret '%s' in namespace '%s' with %d entries", secretName, namespace, len(secretData))

	return nil
}

func (v *SecretCreator) ensureNamespace(ctx context.Context, namespace string) error {
	ns := &corev1.Namespace{
		Name: namespace,
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, v.client, ns, func() error { return nil }); err != nil {
		return fmt.Errorf("failed to ensure namespace %q: %w", namespace, err)
	}

	return nil
}

// vaultToSecretData converts the entries of an InstallVault into Kubernetes secret data.
// File entries produce a single key equal to the entry name containing the file content.
// Field entries produce "entryName.password" and, when a username is present, "entryName.username".
func vaultToSecretData(vault *files.InstallVault) (map[string][]byte, error) {
	data := make(map[string][]byte)

	for _, entry := range vault.Secrets {
		if entry.File != nil {
			data[entry.Name] = []byte(entry.File.Content)
		} else if entry.Fields != nil {
			data[PasswordKey(entry.Name)] = []byte(entry.Fields.Password)
			if entry.Fields.Username != "" {
				data[UsernameKey(entry.Name)] = []byte(entry.Fields.Username)
			}
		}
	}

	if len(data) == 0 {
		return nil, fmt.Errorf("no secrets found in vault file")
	}

	return data, nil
}

// ValidateSecretName rejects names Kubernetes would refuse for a Secret.
func ValidateSecretName(name string) error {
	if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
		return fmt.Errorf("invalid secret name %q: %s", name, strings.Join(problems, "; "))
	}

	return nil
}

// WriteVaultValuesToConfig tells the chart which vault Secret to read and sets a new sync
// trigger, both under codesphere.override.global in the merged config file OMS hands to the TS
// installer. The chart puts the trigger on its ExternalSecrets, which ESO only re-syncs when they
// change, so a changed vault reaches the release in the same deploy.
// TODO(CU-869fkgjbv): remove once OMS deploys through the cs-applications app of apps and sets
// these in the values it builds.
func WriteVaultValuesToConfig(configPath, secretName, syncTrigger, tokenAlgorithm string) error {
	_, err := util.EditYAMLMapping(configPath, func(config map[string]any) map[string]any {
		return util.DeepMergeMaps(config, map[string]any{
			"codesphere": map[string]any{"override": map[string]any{"global": map[string]any{
				"externalSecretsVaultSecret": secretName,
				"externalSecretsSyncTrigger": syncTrigger,
				"authentication":             map[string]any{"tokenAlgorithm": tokenAlgorithm},
			}}},
		})
	})
	if err != nil {
		return fmt.Errorf("update vault values in installer config: %w", err)
	}

	return nil
}
