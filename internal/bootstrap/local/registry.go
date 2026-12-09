// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"encoding/json"
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/google/go-containerregistry/pkg/authn"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// DefaultRegistryURL is the registry base used by local bootstrap.
const DefaultRegistryURL = installer.DefaultRegistryURL

func (e *CodesphereEnvironment) registryURL() (string, error) {
	registry, err := installer.NormalizeRegistry(e.RegistryURL)
	if err != nil {
		return "", fmt.Errorf("invalid local image registry: %w", err)
	}

	return registry, nil
}

func (e *CodesphereEnvironment) chartsRegistryURL() (string, error) {
	base, err := e.registryURL()
	if err != nil {
		return "", err
	}

	chartsRegistry, err := installer.ChartRegistryURL(base)
	if err != nil {
		return "", fmt.Errorf("resolving chart registry URL: %w", err)
	}

	return chartsRegistry, nil
}

// CloudNativePG starts before cluster-config provisions its shared pull secret.
func (b *LocalBootstrapper) ensureCNPGPullSecret() error {
	auths, err := b.Env.registryPullAuths()
	if err != nil {
		return err
	}

	data, err := json.Marshal(map[string]map[string]authn.AuthConfig{"auths": auths})
	if err != nil {
		return fmt.Errorf("encoding registry pull credentials: %w", err)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: cnpgPullSecretName, Namespace: codesphereNamespace},
	}
	if _, err := controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, secret, func() error {
		secret.Type = corev1.SecretTypeDockerConfigJson
		secret.Data = map[string][]byte{corev1.DockerConfigJsonKey: data}

		return nil
	}); err != nil {
		return fmt.Errorf("reconciling CloudNativePG pull secret: %w", err)
	}

	return nil
}

func (e *CodesphereEnvironment) registryPullAuths() (map[string]authn.AuthConfig, error) {
	registry, err := e.registryURL()
	if err != nil {
		return nil, err
	}

	auths := map[string]authn.AuthConfig{
		registry: {Username: e.RegistryUser, Password: e.RegistryPassword},
	}
	for _, additional := range e.InstallConfig.AdditionalRegistries {
		username := vaultPassword(e.Vault, files.AdditionalRegistryUsernameSecret(additional.Name))

		password := vaultPassword(e.Vault, files.AdditionalRegistryPasswordSecret(additional.Name))
		if username == "" || password == "" {
			return nil, fmt.Errorf("username and password are required for additional registry %q", additional.Name)
		}

		auths[additional.Registry] = authn.AuthConfig{Username: username, Password: password}
	}

	return auths, nil
}

func vaultPassword(vault *files.InstallVault, name string) string {
	entry := vault.GetSecret(name)
	if entry == nil || entry.Fields == nil {
		return ""
	}

	return entry.Fields.Password
}
