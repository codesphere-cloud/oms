// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/argocd"
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/util"
	"go.yaml.in/yaml/v3"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func prepareInClusterDependencies(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig, packageBOM *bom.Config, kube client.Client, restConfig *rest.Config, installVault *files.InstallVault) error {
	if !postgres.HasDatabaseSetupChart(packageBOM) {
		return fmt.Errorf("in-cluster deployment requires an installer package with the database setup Job chart")
	}

	if _, ok := packageBOM.GetChart(pcapps.PostgresOperator); !ok {
		return fmt.Errorf("in-cluster deployment requires an installer package with the CloudNativePG chart in pc-applications")
	}

	err := postgres.ConfigureOperator(restConfig, &cfg.Cluster)
	if err != nil {
		return fmt.Errorf("configure CloudNativePG operator: %w", err)
	}

	err = prepareInClusterStorage(ctx, cfg, restConfig, installVault)
	if err != nil {
		return err
	}

	return configureInClusterDependencyStorage(ctx, opts, cfg, kube)
}

func configureInClusterDependencyStorage(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig, kube client.Client) error {
	if cfg.UsesInClusterRook() {
		// pc-apps needs the class names before its Rook Application creates them.
		storage := installer.DeploymentStorageClasses(cfg.Deployment.Storage)

		return configureInClusterComponentConfig(opts, cfg, storage)
	}

	storage, err := waitForInClusterStorage(ctx, kube, *cfg.Deployment)
	if err != nil {
		return err
	}

	err = configureInClusterComponentConfig(opts, cfg, storage)
	if err != nil {
		return err
	}

	cfg.Deployment.Storage = storage

	return nil
}

func prepareInClusterStorage(ctx context.Context, cfg *files.RootConfig, restConfig *rest.Config, installVault *files.InstallVault) error {
	if cfg.Deployment.Storage.StorageEngine(files.StorageExistingCSI) != files.StorageLocal {
		return nil
	}

	helm, err := installer.NewHelmClientWithRESTConfig(installer.LocalCSINamespace, restConfig)
	if err != nil {
		return fmt.Errorf("initialize local CSI Helm client: %w", err)
	}

	err = installer.InstallLocalCSIStorage(ctx, helm, *cfg, installVault)
	if err != nil {
		return fmt.Errorf("provision local CSI storage: %w", err)
	}

	return nil
}

func waitForInClusterStorage(ctx context.Context, kube client.Client, deployment files.DeploymentConfig) (files.DeploymentStorageConfig, error) {
	if deployment.Storage.StorageEngine(files.StorageExistingCSI) == files.StorageRookCeph {
		err := argocd.WaitForAppFreshlySyncedAndHealthy(ctx, kube, argocd.PCAppsApplicationName)
		if err != nil {
			return files.DeploymentStorageConfig{}, fmt.Errorf("wait for pc-applications before Rook storage: %w", err)
		}

		err = argocd.WaitForAppFreshlySyncedAndHealthy(ctx, kube, pcapps.RookCephCluster)
		if err != nil {
			return files.DeploymentStorageConfig{}, fmt.Errorf("wait for Rook cluster Application: %w", err)
		}

		err = installer.WaitForRookCluster(ctx, kube)
		if err != nil {
			return files.DeploymentStorageConfig{}, fmt.Errorf("wait for in-cluster Rook storage: %w", err)
		}
	}

	storage, err := installer.ResolveDeploymentStorage(ctx, kube, deployment)
	if err != nil {
		return files.DeploymentStorageConfig{}, fmt.Errorf("resolve deployment storage: %w", err)
	}

	return storage, nil
}

func prepareInClusterPlatform(ctx context.Context, opts *InstallCodesphereOpts, cfg *files.RootConfig, kube client.Client) error {
	storage, err := waitForInClusterStorage(ctx, kube, *cfg.Deployment)
	if err != nil {
		return err
	}

	if cfg.Postgres.Mode == "external" {
		err = configureInClusterComponentConfig(opts, cfg, storage)
		if err != nil {
			return err
		}

		return syncPlatformVault(ctx, opts, *cfg)
	}

	db := postgres.Database{Context: ctx, KubeClient: kube}

	err = db.WaitForReady()
	if err != nil {
		return fmt.Errorf("wait for masterdata before platform migrations: %w", err)
	}

	err = configureInClusterComponentConfig(opts, cfg, storage)
	if err != nil {
		return err
	}

	cfg.Postgres.MigrationMode = files.MigrationModeInCluster

	return syncPlatformVault(ctx, opts, *cfg)
}

// The packaged installer reads prod.vault.yaml from secrets.baseDir. Stage the
// encrypted vault under that name for the local component commands.
func configureInClusterComponentConfig(opts *InstallCodesphereOpts, cfg *files.RootConfig, storage files.DeploymentStorageConfig) error {
	secretsDir := filepath.Join(filepath.Dir(opts.ConfigPath), "component-secrets")

	err := os.MkdirAll(secretsDir, 0700)
	if err != nil {
		return fmt.Errorf("create component secrets directory: %w", err)
	}

	data, err := os.ReadFile(opts.Vault)
	if err != nil {
		return fmt.Errorf("read encrypted installer vault: %w", err)
	}

	err = os.WriteFile(filepath.Join(secretsDir, "prod.vault.yaml"), data, 0600)
	if err != nil {
		return fmt.Errorf("stage encrypted component vault: %w", err)
	}

	cfg.Secrets.BaseDir = secretsDir

	return configureInClusterConfig(opts.ConfigPath, cfg, storage)
}

// Configure only the shared install settings needed by the bundled component installer.
func configureInClusterConfig(path string, cfg *files.RootConfig, storage files.DeploymentStorageConfig) error {
	flags := util.AppendUnique(slices.Clone(cfg.Codesphere.Internal), files.WorkspacePVCStorageFlag)
	services := slices.DeleteFunc(slices.Clone(cfg.Codesphere.ManagedServices), func(s files.ManagedServiceConfig) bool { return s.Name == "s3" })

	err := validateInClusterStorage(cfg, storage)
	if err != nil {
		return err
	}

	rwoClass := cmp.Or(storage.RWOStorageClass, storage.PostgresStorageClass)

	applications := map[string]any{
		pcapps.Rgw:             map[string]any{"enabled": false},
		pcapps.RgwLoadBalancer: map[string]any{"enabled": false},
		pcapps.MsBackendS3:     map[string]any{"enabled": false},
		"openfga": map[string]any{
			"valuesObject": map[string]any{"postgres": map[string]any{
				"storage": map[string]any{"storageClass": storage.PostgresStorageClass},
			}},
		},
	}
	if !cfg.UsesInClusterRook() {
		applications[pcapps.RookCeph] = map[string]any{"enabled": false}
	}

	overlay := map[string]any{
		"secrets": map[string]any{"baseDir": cfg.Secrets.BaseDir},
		"codesphere": map[string]any{
			"internal":        flags,
			"managedServices": services,
			"override": map[string]any{"global": map[string]any{
				"ceph": map[string]any{"storageClass": storage.WorkspaceStorageClass},
				"workspaceObservability": map[string]any{
					"openSearchStorageClass": rwoClass,
				},
			}},
		},
		"cluster": map[string]any{
			"rookExternalCluster": map[string]any{"enabled": false},
			"rgwLoadBalancer":     map[string]any{"enabled": false},
			// pc-applications or the existing operator owns CNPG. Skip the bundled Helm release.
			"pgOperator": map[string]any{"enabled": false, "managedExternally": true},
			"monitoring": map[string]any{"prometheus": map[string]any{"override": map[string]any{
				"global": map[string]any{"storageClass": storage.PrometheusStorageClass},
				"kube-prometheus-stack": map[string]any{"prometheus": map[string]any{"prometheusSpec": map[string]any{
					"storageSpec": map[string]any{"volumeClaimTemplate": map[string]any{
						"spec": map[string]any{"storageClassName": storage.PrometheusStorageClass},
					}},
				}}},
			}}},
		},
		"pcApps":                 map[string]any{"applications": applications},
		"managedServiceBackends": map[string]any{"s3": map[string]any{"enabled": false}},
	}

	managedPostgres := cfg.Postgres.Mode != "external"
	if managedPostgres {
		overlay["postgres"] = files.PostgresConfig{
			Mode: "external", ServerAddress: postgres.ServiceAddress, Database: postgres.DatabaseName,
			Port: files.PostgresPort, CACertPem: cfg.Postgres.CACertPem, UseSSL: ptr.To(true),
			RolesPrefix: cfg.Postgres.RolesPrefix, K8sManagedConfig: cfg.Postgres.K8sManagedConfig,
		}
	}

	// Merge storage defaults first so explicit pc-applications settings win.
	defaults := managedBackendStorageDefaults(rwoClass, storage.PostgresStorageClass)

	data, err := util.EditYAMLMapping(path, func(raw map[string]any) map[string]any {
		delete(raw, "ceph")

		if managedPostgres {
			codesphere, _ := raw["codesphere"].(map[string]any)
			delete(codesphere, "migration")
		}

		return util.DeepMergeMaps(util.DeepMergeMaps(defaults, raw), overlay)
	})
	if err != nil {
		return fmt.Errorf("update in-cluster configuration: %w", err)
	}

	var configured files.RootConfig

	err = yaml.Unmarshal(data, &configured)
	if err != nil {
		return fmt.Errorf("load in-cluster install configuration: %w", err)
	}

	// Keep OMS's database mode and operator selection when translating the file for the bundled installer.
	configured.Postgres.Mode = cfg.Postgres.Mode
	configured.Cluster.PgOperator = cfg.Cluster.PgOperator
	*cfg = configured

	return nil
}

func managedBackendStorageDefaults(rwoClass, postgresClass string) map[string]any {
	apps := map[string]any{}
	if postgresClass != "" {
		apps[pcapps.MsBackendPostgres] = map[string]any{
			"valuesObject": map[string]any{"storageClass": postgresClass},
		}
	}

	if rwoClass != "" {
		// Valkey v0 and RabbitMQ v0 share the Kubernetes backend.
		apps[pcapps.MsBackendK8s] = map[string]any{
			"valuesObject": map[string]any{"storageClass": rwoClass},
		}
		apps[pcapps.MsBackendClickHouse] = map[string]any{
			"valuesObject": map[string]any{"workload": map[string]any{"storageClass": rwoClass}},
		}
	}

	if len(apps) == 0 {
		return nil
	}

	return map[string]any{"pcApps": map[string]any{"applications": apps}}
}

func validateInClusterStorage(cfg *files.RootConfig, storage files.DeploymentStorageConfig) error {
	pg := cfg.Postgres.K8sManagedConfig
	if cfg.Postgres.Mode != "external" && pg != nil && pg.StorageClass != "" && pg.StorageClass != storage.PostgresStorageClass {
		return fmt.Errorf("postgres.k8sManagedConfig.storageClass %q conflicts with the deployment PostgreSQL StorageClass %q", pg.StorageClass, storage.PostgresStorageClass)
	}

	legacyClass := nestedConfigValue(cfg.Codesphere.Override, "global", "ceph", "storageClass")
	if class, ok := legacyClass.(string); ok && class != "" && class != storage.WorkspaceStorageClass {
		return fmt.Errorf("workspace StorageClass in the Codesphere Helm override %q conflicts with deployment StorageClass %q", class, storage.WorkspaceStorageClass)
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
