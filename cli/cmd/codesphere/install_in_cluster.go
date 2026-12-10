// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/util"
	"go.yaml.in/yaml/v3"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func installInClusterDependencies(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig, pm installer.PackageManager, kube client.Client, restConfig *rest.Config) error {
	packageBOM, err := bom.Parse(pm.GetDependencyPath("bom.json"))
	if err != nil {
		return fmt.Errorf("read CNPG chart from BOM: %w", err)
	}

	if _, ok := packageBOM.GetChart("database-setup"); !ok {
		return fmt.Errorf("in-cluster deployment requires an installer package with the database setup Job chart")
	}

	if _, ok := packageBOM.GetChart("postgres-operator"); !ok {
		return fmt.Errorf("in-cluster deployment requires an installer package with the CloudNativePG chart")
	}

	storage, err := installer.ResolveDeploymentStorage(ctx, kube, *cfg.Deployment, cfg.Deployment.StorageProvider() == files.StorageExistingCSI)
	if err != nil {
		return fmt.Errorf("resolve deployment storage: %w", err)
	}

	if err := configureInClusterConfig(opts.ConfigPath, cfg, storage, ""); err != nil {
		return err
	}

	helm, err := installer.NewHelmClientWithRESTConfig(postgres.Namespace, restConfig)
	if err != nil {
		return fmt.Errorf("initialize storage and CNPG Helm client: %w", err)
	}

	if cfg.Deployment.StorageProvider() == files.StorageRookCeph {
		if err := installer.InstallRookStorage(ctx, helm, storage); err != nil {
			return fmt.Errorf("provision Rook storage: %w", err)
		}

		if _, err := installer.ResolveDeploymentStorage(ctx, kube, *cfg.Deployment, true); err != nil {
			return fmt.Errorf("verify Rook storage classes: %w", err)
		}
	}

	state, _, err := installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, *cfg)
	if err != nil {
		return fmt.Errorf("load installer vault: %w", err)
	}

	registry := ""
	if cfg.Registry != nil {
		registry = cfg.Registry.Server
	}

	chartRegistry, err := installer.ChartRegistryURL(registry)
	if err != nil {
		return fmt.Errorf("resolve CNPG chart registry: %w", err)
	}

	databaseConfig := cfg.Postgres.K8sManagedConfig
	if databaseConfig == nil {
		databaseConfig = &files.K8sManagedPostgresConfig{}
	}

	pg := postgres.Installer{
		Context: ctx, KubeClient: kube, HelmClient: helm, BOM: packageBOM,
		RegistryURL: chartRegistry, RegistryUser: vaultPassword(state, files.SecretRegistryUsername),
		RegistryPassword: vaultPassword(state, files.SecretRegistryPassword),
		StorageClass:     storage.PostgresStorageClass, DeploymentConfig: databaseConfig,
		Version: files.DefaultInClusterPostgresVersion,
	}
	if err := pg.InstallOperator(); err != nil {
		return fmt.Errorf("install CloudNativePG: %w", err)
	}

	if err := pg.DeployDatabase(); err != nil {
		return fmt.Errorf("deploy masterdata database: %w", err)
	}

	password, err := pg.ReadSuperuserPassword()
	if err != nil {
		return fmt.Errorf("read masterdata superuser password: %w", err)
	}

	ca, err := pg.ReadCA()
	if err != nil {
		return fmt.Errorf("read masterdata CA: %w", err)
	}

	vaultPath, err := installer.ResolveVaultPath(opts.Vault, *cfg)
	if err != nil {
		return fmt.Errorf("resolve installer vault path: %w", err)
	}

	store, err := vault.NewFromString(opts.VaultType, vault.Options{Path: vaultPath, AgeKey: opts.PrivKey})
	if err != nil {
		return fmt.Errorf("open installer vault: %w", err)
	}

	state.SetSecret(files.SecretEntry{Name: files.SecretPostgresPassword, Fields: &files.SecretFields{Password: password}})

	if err := store.Save(state); err != nil {
		return fmt.Errorf("save CNPG credentials in the installer vault: %w", err)
	}

	return configureInClusterComponentConfig(opts, cfg, storage, ca)
}

func vaultPassword(state *files.InstallVault, name string) string {
	if secret := state.GetSecret(name); secret != nil && secret.Fields != nil {
		return secret.Fields.Password
	}

	return ""
}

func configureInClusterPlatform(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig) error {
	_, restConfig, err := installer.VaultAndRESTConfig(opts.Vault, opts.PrivKey, opts.VaultType, *cfg)
	if err != nil {
		return fmt.Errorf("load platform vault and kubeconfig: %w", err)
	}

	kube, err := installer.NewKubeClient(restConfig)
	if err != nil {
		return fmt.Errorf("connect to Kubernetes for the platform install: %w", err)
	}

	storage, err := installer.ResolveDeploymentStorage(ctx, kube, *cfg.Deployment, true)
	if err != nil {
		return fmt.Errorf("resolve platform storage classes: %w", err)
	}

	pg := postgres.Installer{Context: ctx, KubeClient: kube}

	ca, err := pg.ReadCA()
	if err != nil {
		return fmt.Errorf("read masterdata CA; run the dependencies phase first: %w", err)
	}

	return configureInClusterComponentConfig(opts, cfg, storage, ca)
}

// The packaged installer reads prod.vault.yaml from secrets.baseDir. Stage the
// encrypted vault under that name for the local component commands.
func configureInClusterComponentConfig(opts *InstallCodesphereOpts, cfg *files.RootConfig, storage files.DeploymentStorageConfig, ca string) error {
	secretsDir := filepath.Join(filepath.Dir(opts.ConfigPath), "component-secrets")
	if err := os.MkdirAll(secretsDir, 0700); err != nil {
		return fmt.Errorf("create component secrets directory: %w", err)
	}

	data, err := os.ReadFile(opts.Vault)
	if err != nil {
		return fmt.Errorf("read encrypted installer vault: %w", err)
	}

	if err := os.WriteFile(filepath.Join(secretsDir, "prod.vault.yaml"), data, 0600); err != nil {
		return fmt.Errorf("stage encrypted component vault: %w", err)
	}

	cfg.Secrets.BaseDir = secretsDir

	return configureInClusterConfig(opts.ConfigPath, cfg, storage, ca)
}

// Configure only the shared install settings needed by the bundled component installer.
func configureInClusterConfig(path string, cfg *files.RootConfig, storage files.DeploymentStorageConfig, ca string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read install configuration: %w", err)
	}

	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parse install configuration: %w", err)
	}

	flags := util.AppendUnique(slices.Clone(cfg.Codesphere.Internal), files.WorkspacePVCStorageFlag)
	services := slices.DeleteFunc(slices.Clone(cfg.Codesphere.ManagedServices), func(s files.ManagedServiceConfig) bool { return s.Name == "s3" })

	pg := cfg.Postgres.K8sManagedConfig
	if pg != nil && pg.StorageClass != "" && pg.StorageClass != storage.PostgresStorageClass {
		return fmt.Errorf("postgres.k8sManagedConfig.storageClass %q conflicts with the deployment PostgreSQL StorageClass %q", pg.StorageClass, storage.PostgresStorageClass)
	}

	legacyClass := nestedConfigValue(cfg.Codesphere.Override, "global", "ceph", "storageClass")
	if class, ok := legacyClass.(string); ok && class != "" && class != storage.WorkspaceStorageClass {
		return fmt.Errorf("workspace StorageClass in the Codesphere Helm override %q conflicts with deployment StorageClass %q", class, storage.WorkspaceStorageClass)
	}

	raw = util.DeepMergeMaps(raw, map[string]any{
		"secrets": map[string]any{"baseDir": cfg.Secrets.BaseDir},
		"codesphere": map[string]any{
			"internal": flags, "managedServices": services, "skipDatabaseSetup": true,
			"override": map[string]any{"global": map[string]any{
				"ceph":                   map[string]any{"storageClass": storage.WorkspaceStorageClass},
				"workspaceObservability": map[string]any{"openSearchStorageClass": storage.PostgresStorageClass},
			}},
		},
		"cluster": map[string]any{
			"rookExternalCluster": map[string]any{"enabled": false},
			"rgwLoadBalancer":     map[string]any{"enabled": false},
			"pgOperator":          map[string]any{"enabled": false, "managedExternally": true},
			"monitoring": map[string]any{"prometheus": map[string]any{"override": map[string]any{
				"global": map[string]any{"storageClass": storage.PrometheusStorageClass},
				"kube-prometheus-stack": map[string]any{"prometheus": map[string]any{"prometheusSpec": map[string]any{"storageSpec": map[string]any{
					"volumeClaimTemplate": map[string]any{"spec": map[string]any{"storageClassName": storage.PrometheusStorageClass}},
				}}}},
			}}},
		},
		"pcApps": map[string]any{"applications": map[string]any{
			"rook-ceph":         map[string]any{"enabled": false},
			"rgw":               map[string]any{"enabled": false},
			"rgw-load-balancer": map[string]any{"enabled": false},
			"ms-backend-s3":     map[string]any{"enabled": false},
			"openfga": map[string]any{"valuesObject": map[string]any{"postgres": map[string]any{
				"storage": map[string]any{"storageClass": storage.PostgresStorageClass},
			}}},
		}},
		"managedServiceBackends": map[string]any{"s3": map[string]any{"enabled": false}},
	})
	delete(raw, "ceph")
	raw["postgres"] = files.PostgresConfig{
		Mode: "external", ServerAddress: postgres.ServiceAddress, Database: postgres.DatabaseName,
		Port: files.PostgresPort, CACertPem: ca, UseSSL: ptr.To(true), K8sManagedConfig: pg,
	}

	data, err = yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("encode in-cluster install configuration: %w", err)
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("load in-cluster install configuration: %w", err)
	}

	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write in-cluster install configuration: %w", err)
	}

	return nil
}

func nestedConfigValue(node map[string]any, keys ...string) any {
	var value any = node
	for _, key := range keys {
		m, ok := value.(map[string]any)
		if !ok {
			return nil
		}

		value = m[key]
	}

	return value
}
