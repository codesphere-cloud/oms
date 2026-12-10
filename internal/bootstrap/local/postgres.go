// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
)

func (b *LocalBootstrapper) fetchPostgresCredentials() error {
	db := b.postgresDatabase()

	caCert, err := db.ReadCA()
	if err != nil {
		return fmt.Errorf("failed to read PostgreSQL CA: %w", err)
	}

	password, err := db.ReadSuperuserPassword()
	if err != nil {
		return fmt.Errorf("failed to read PostgreSQL superuser password: %w", err)
	}

	b.Env.InstallConfig.Postgres.CACertPem = caCert
	b.Env.Vault.SetSecret(files.SecretEntry{
		Name:   files.SecretPostgresPassword,
		Fields: &files.SecretFields{Password: password},
	})

	return nil
}

func (b *LocalBootstrapper) postgresDatabase() postgres.Database {
	return postgres.Database{Context: b.ctx, KubeClient: b.kubeClient, StorageClass: b.storageClassName()}
}

// DeployPostgresDatabase reconciles the local masterdata cluster.
func (b *LocalBootstrapper) DeployPostgresDatabase() error {
	db := b.postgresDatabase()

	if err := db.DeployDatabase(); err != nil {
		return fmt.Errorf("deploy the local masterdata cluster: %w", err)
	}

	return nil
}
