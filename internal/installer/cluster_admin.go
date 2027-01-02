// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"strings"

	"github.com/codesphere-cloud/oms/internal/clusteradmin"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// VaultAndRESTConfig loads the selected vault implementation and builds
// a Kubernetes REST config from its kubeconfig secret.
func VaultAndRESTConfig(vaultPath, privKey, vaultType string, cfg files.RootConfig) (*files.InstallVault, *rest.Config, error) {
	data, err := LoadInstallVault(vaultPath, privKey, vaultType, cfg)
	if err != nil {
		return nil, nil, err
	}

	kubeConfigContent, err := kubeConfigContentFromVault(data)
	if err != nil {
		return nil, nil, err
	}

	restConfig, err := clientcmd.RESTConfigFromKubeConfig([]byte(kubeConfigContent))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load kubernetes config from vault: %w", err)
	}

	return data, restConfig, nil
}

func kubeConfigContentFromVault(vault *files.InstallVault) (string, error) {
	if vault == nil {
		return "", fmt.Errorf("vault is not loaded")
	}

	kubeConfig := vault.GetSecret(files.SecretKubeConfig)
	if kubeConfig == nil || kubeConfig.File == nil || strings.TrimSpace(kubeConfig.File.Content) == "" {
		return "", fmt.Errorf("kubeconfig not found in vault (secret %q)", files.SecretKubeConfig)
	}

	return kubeConfig.File.Content, nil
}

// EnsureClusterAdminSecret applies the cluster admin email configured via
// codesphere.clusterAdminEmail to the cluster-admin-email secret before the
// platform is installed, so the auth-service finds it on first start.
// It is a no-op when the config does not set an email.
func EnsureClusterAdminSecret(ctx context.Context, vaultPath, privKey, vaultType string, cfg files.RootConfig) error {
	email := cfg.Codesphere.ClusterAdminEmail
	if email == "" {
		return nil
	}

	_, restConfig, err := VaultAndRESTConfig(vaultPath, privKey, vaultType, cfg)
	if err != nil {
		return err
	}

	clientset, _, err := util.NewClientsFromRESTConfig(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	err = clusteradmin.AddClusterAdmin(ctx, clientset, clusteradmin.Opts{
		Email:           email,
		Namespace:       clusteradmin.DefaultNamespace,
		SecretName:      clusteradmin.DefaultSecretName,
		CreateNamespace: true,
	})
	if err != nil {
		return fmt.Errorf("failed to add cluster admin: %w", err)
	}

	return nil
}
