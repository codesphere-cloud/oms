// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"encoding/json"
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/google/go-containerregistry/pkg/authn"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

// Prerequisite charts need docker-regcred before cluster-config is installed.
// Only create it if absent so cluster-config can reconcile and rotate it.
func (b *LocalBootstrapper) ensureRegistryPullSecret() error {
	key := client.ObjectKey{Namespace: codesphereNamespace, Name: pcapps.RegistryPullSecretName}

	err := b.kubeClient.Get(b.ctx, key, &corev1.Secret{})
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("looking up pull secret %s: %w", key, err)
	}

	auths, err := b.Env.registryPullAuths()
	if err != nil {
		return err
	}

	data, err := json.Marshal(map[string]map[string]authn.AuthConfig{"auths": auths})
	if err != nil {
		return fmt.Errorf("encoding registry pull credentials: %w", err)
	}

	// Match the Helm ownership checks for the legacy cluster-config Secret.
	// Leave owner references empty so External Secrets can adopt it as well.
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    map[string]string{"app.kubernetes.io/managed-by": "Helm"},
			Annotations: map[string]string{
				"meta.helm.sh/release-name":      "cluster-config",
				"meta.helm.sh/release-namespace": key.Namespace,
			},
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: data},
	}
	if err := b.kubeClient.Create(b.ctx, secret); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("creating pull secret %s: %w", key, err)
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
