// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/distribution/reference"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const operatorImageSecret = "oms-cnpg-regcred"

func (b *Installer) configureOperatorRegistry(repoURL string, values map[string]any) error {
	host := installer.RegistryHost(repoURL)
	auth := base64.StdEncoding.EncodeToString([]byte(b.RegistryUser + ":" + b.RegistryPassword))

	data, err := json.Marshal(map[string]any{"auths": map[string]any{host: map[string]string{"auth": auth}}})
	if err != nil {
		return fmt.Errorf("encode CNPG image pull credentials: %w", err)
	}

	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: operatorImageSecret, Namespace: b.namespace()}}
	if _, err := controllerutil.CreateOrUpdate(b.Context, b.KubeClient, secret, func() error {
		secret.Type = corev1.SecretTypeDockerConfigJson
		secret.Data = map[string][]byte{corev1.DockerConfigJsonKey: data}

		return nil
	}); err != nil {
		return fmt.Errorf("configure CNPG image pull credentials: %w", err)
	}

	operator, _ := values["cloudnative-pg"].(map[string]any)
	if operator == nil {
		operator = map[string]any{}
		values["cloudnative-pg"] = operator
	}

	operator["imagePullSecrets"] = []map[string]string{{"name": operatorImageSecret}}

	image := b.BOM.Components[cnpgBOMComponent].ContainerImages["cloudnativePg"]
	if image == "" {
		return nil
	}

	// The package's Codesphere image mirror and OCI charts use the same registry.
	if original, suffix, ok := strings.Cut(image, "/codesphere-cloud/"); ok &&
		(original == "ghcr.io" || original == "registry.codesphere.com") {
		registry := strings.TrimSuffix(repoURL, "/codesphere-cloud/charts")
		image = registry + "/codesphere-cloud/" + suffix
	}

	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return fmt.Errorf("parse CNPG operator image from BOM: %w", err)
	}

	tagged, ok := named.(reference.Tagged)
	if !ok {
		return fmt.Errorf("CNPG operator image %q requires a tag", image)
	}

	tag := tagged.Tag()
	if digest, ok := named.(reference.Digested); ok {
		tag += "@" + digest.Digest().String()
	}

	operator["image"] = map[string]any{"repository": named.Name(), "tag": tag}

	return nil
}
