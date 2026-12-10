// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RegistryPullSecret builds the namespace-local Docker config Secret used by pod image pulls.
func RegistryPullSecret(namespace, name, host, username, password string) (*corev1.Secret, error) {
	config, err := json.Marshal(map[string]any{
		"auths": map[string]any{
			host: map[string]string{
				"username": username, "password": password,
				"auth": base64.StdEncoding.EncodeToString([]byte(username + ":" + password)),
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode image pull credentials: %w", err)
	}

	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: config},
	}, nil
}
