// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"fmt"
	"os"
	"runtime"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
)

const rookOSDDeviceName = "codesphere-rook-osd"

func (b *Bootstrapper) configureDeploymentMode(cfg *files.RootConfig) error {
	if cfg == nil {
		return nil
	}

	if b.Env.DeploymentMode != "" {
		if cfg.Deployment == nil {
			cfg.Deployment = &files.DeploymentConfig{}
		}

		if cfg.Deployment.Mode != "" && cfg.Deployment.Mode != b.Env.DeploymentMode {
			return fmt.Errorf("--deployment-mode %q conflicts with install config mode %q", b.Env.DeploymentMode, cfg.Deployment.Mode)
		}

		cfg.Deployment.Mode = b.Env.DeploymentMode
	}

	if !cfg.InCluster() {
		err := cfg.Deployment.Validate()
		if err != nil {
			return fmt.Errorf("validate GCP deployment config: %w", err)
		}

		return nil
	}

	if b.Env.SingleVM {
		return fmt.Errorf("deployment.mode in-cluster requires GCP multi-node bootstrap")
	}

	if b.Env.MultiDC {
		return fmt.Errorf("deployment.mode in-cluster cannot be combined with --multi-dc: it provisions a database for one Kubernetes cluster")
	}

	if b.Env.CustomPgIP != "" || b.Env.CreateTestUser {
		return fmt.Errorf("deployment.mode in-cluster does not expose a PostgreSQL VM for --custom-pg-ip or --create-test-user")
	}

	if !b.Env.WriteConfig {
		return fmt.Errorf("deployment.mode in-cluster requires --write-config to pass the generated storage configuration to OMS")
	}

	if installer.IsStepSkipped(*cfg, b.Env.InstallSkipSteps, installer.ArgoCDStep) {
		return fmt.Errorf("deployment.mode in-cluster requires the argocd step")
	}

	if len(cfg.Ceph.Hosts) != 0 && cfg.Ceph.Hosts[0].IPAddress != "127.0.0.1" {
		return fmt.Errorf("deployment.mode in-cluster requires a fresh deployment; migrate existing Ceph data separately")
	}

	engine := cfg.Deployment.Storage.StorageEngine(files.StorageRookCeph)
	if engine != files.StorageRookCeph {
		return fmt.Errorf("GCP multi-node bootstrap requires deployment.storage.engine rook-ceph in in-cluster mode")
	}

	if b.Env.RemoteOmsBinaryPath == "" {
		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			return fmt.Errorf("in-cluster GCP bootstrap requires --remote-oms-binary pointing to a Linux amd64 build of OMS")
		}

		binary, err := os.Executable()
		if err != nil {
			return fmt.Errorf("locate OMS binary for the GCP jumpbox: %w", err)
		}

		b.Env.RemoteOmsBinaryPath = binary
	}

	b.Env.DeploymentMode = files.DeploymentInCluster

	if cfg.Deployment.Storage.Provider == "" {
		cfg.Deployment.Storage.Engine = engine
	}

	cfg.Deployment.Storage.RookDevicePathFilter = "^/dev/disk/by-id/google-" + rookOSDDeviceName + "$"
	cfg.Deployment.Storage.KubeletDir = "/var/lib/k0s/kubelet"
	cfg.Ceph = files.CephConfig{}

	switch {
	case cfg.Postgres.Mode == "", cfg.Postgres.Mode == "install", cfg.Postgres.Mode == files.PostgresModeInCluster,
		cfg.Postgres.Mode == "external" && cfg.Postgres.ServerAddress == postgres.ServiceAddress:
		pg := cfg.Postgres.K8sManagedConfig
		if pg == nil {
			pg = &files.K8sManagedPostgresConfig{}
		}

		cfg.Postgres = files.PostgresConfig{
			Mode: files.PostgresModeInCluster, K8sManagedConfig: pg, RolesPrefix: cfg.Postgres.RolesPrefix,
		}
	}

	err := cfg.Postgres.ValidateForInClusterDeployment()
	if err != nil {
		return fmt.Errorf("validate GCP PostgreSQL config: %w", err)
	}

	err = cfg.Deployment.Validate()
	if err != nil {
		return fmt.Errorf("validate GCP deployment config: %w", err)
	}

	return nil
}
