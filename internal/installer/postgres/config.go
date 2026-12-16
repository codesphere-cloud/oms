// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"fmt"
	"os"

	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
	"go.yaml.in/yaml/v3"
)

// PrepareConfig keeps the provisioning mode in OMS and gives the packaged installer
// an external PostgreSQL connection. All edits target the per-run merged config.
func PrepareConfig(path string, raw map[string]any, cfg *files.RootConfig) error {
	pg := &cfg.Postgres
	if cfg.InCluster() {
		// Earlier GCP bootstraps wrote the managed database's Service as an external connection.
		if pg.Mode == "" || (pg.Mode == "external" && pg.ServerAddress == ServiceAddress) {
			pg.Mode = files.PostgresModeInCluster
		}

		err := pg.ValidateForInClusterDeployment()
		if err != nil {
			return fmt.Errorf("validate in-cluster PostgreSQL config: %w", err)
		}
	}

	if err := pg.ValidateMigrationMode(); err != nil {
		return fmt.Errorf("invalid migration configuration: %w", err)
	}

	if pg.Mode != files.PostgresModeInCluster {
		return nil
	}

	cfg.Codesphere.Migration = nil
	pg.Primary, pg.Replica = nil, nil
	pg.UseSSL = new(true)
	pg.ServerAddress, pg.AltName, pg.Port, pg.Database = ServiceAddress, ServiceAddress, files.PostgresPort, DatabaseName

	// Previous local bootstraps may have persisted a temporary migration endpoint.
	codesphere, _ := raw["codesphere"].(map[string]any)
	delete(codesphere, "migration")

	connection, _ := raw["postgres"].(map[string]any)
	for _, key := range []string{"primary", "replica", "k8sManagedConfig", "migrationMode"} {
		delete(connection, key)
	}

	return writePackageConfig(path, raw, map[string]any{
		"postgres": map[string]any{
			"mode": "external", "serverAddress": pg.ServerAddress, "altName": pg.AltName,
			"port": pg.Port, "database": pg.Database, "useSsl": *pg.UseSSL,
		},
	})
}

// PreparePlatform configures the migration endpoint. Applications always
// connect to the cluster Service and verify the certificate issued by CNPG.
func (b *Database) PreparePlatform(path string, cfg *files.RootConfig, pm packageReader, force, verbose bool) (func() error, error) {
	ca, err := b.ReadCA()
	if err != nil {
		return nil, fmt.Errorf("read masterdata CA (run the dependencies phase first): %w", err)
	}

	var (
		migration *files.MigrationPostgresConfig
		cleanup   func() error
	)

	if !cfg.Codesphere.SkipDatabaseSetup {
		expose, err := useExposedEndpoint(cfg.Postgres.MigrationMode, pm, force, verbose)
		if err != nil {
			return nil, err
		}

		if expose {
			migration, cleanup, err = b.expose()
			if err != nil {
				return nil, err
			}
		}
	}

	cfg.Postgres.Mode, cfg.Postgres.CACertPem = "external", ca

	err = writeMigrationConfig(path, ca, migration)
	if err != nil {
		if cleanup != nil {
			err = errors.Join(err, cleanup())
		}

		return nil, fmt.Errorf("write masterdata migration configuration: %w", err)
	}

	return cleanup, nil
}

func writeMigrationConfig(path, ca string, migration *files.MigrationPostgresConfig) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read package config: %w", err)
	}

	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parse package config: %w", err)
	}

	values := map[string]any{"postgres": map[string]any{"caCertPem": ca}}
	if migration != nil {
		values["codesphere"] = map[string]any{"migration": map[string]any{"postgres": migration}}
	}

	return writePackageConfig(path, raw, values)
}

func writePackageConfig(path string, raw, values map[string]any) error {
	data, err := yaml.Marshal(util.DeepMergeMaps(raw, values))
	if err != nil {
		return fmt.Errorf("marshal package config: %w", err)
	}

	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write package config: %w", err)
	}

	return nil
}

type packageReader interface {
	ExtractDependency(file string, force, verbose bool) error
	GetDependencyPath(string) string
}

func useExposedEndpoint(mode string, pm packageReader, force, verbose bool) (bool, error) {
	if mode == files.MigrationModeExposed {
		return true, nil
	}

	if err := pm.ExtractDependency(bom.Filename, force, verbose); err != nil {
		return false, fmt.Errorf("extract BOM for PostgreSQL migration: %w", err)
	}

	manifest, err := bom.Parse(pm.GetDependencyPath(bom.Filename))
	if err != nil {
		return false, fmt.Errorf("read BOM for PostgreSQL migration: %w", err)
	}

	return requiresExposure(mode, manifest)
}

// HasDatabaseSetupChart reports whether the package includes the migration Job.
func HasDatabaseSetupChart(manifest *bom.Config) bool {
	// The release packages the chart as a directory glob. Other BOMs use an OCI reference.
	_, exists := manifest.Components["database-setup"].Files["chart"]

	return exists
}

func requiresExposure(mode string, manifest *bom.Config) (bool, error) {
	hasJob := HasDatabaseSetupChart(manifest)
	if !hasJob && mode == files.MigrationModeInCluster {
		return false, fmt.Errorf("postgres.migrationMode in-cluster requires a package with the database-setup chart")
	}

	return !hasJob, nil
}
