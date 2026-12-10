// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"fmt"
	"os"
	"runtime"
	"slices"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
)

const rookOSDDeviceName = "codesphere-rook-osd"

func (b *GCPBootstrapper) configureDeploymentMode(cfg *files.RootConfig) error {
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
		if err := cfg.Deployment.Validate(); err != nil {
			return fmt.Errorf("validate GCP deployment config: %w", err)
		}

		return nil
	}

	if b.Env.MultiDC {
		return fmt.Errorf("deployment.mode in-cluster cannot be combined with --multi-dc: it provisions a database for one Kubernetes cluster")
	}

	if b.Env.Airgapped {
		return fmt.Errorf("deployment.mode in-cluster needs access to the Rook Helm repository and container images; --airgapped cannot provide those artifacts")
	}

	if b.Env.CustomPgIP != "" || b.Env.CreateTestUser {
		return fmt.Errorf("deployment.mode in-cluster does not expose a PostgreSQL VM for --custom-pg-ip or --create-test-user")
	}

	if !b.Env.WriteConfig {
		return fmt.Errorf("deployment.mode in-cluster requires --write-config to pass the generated storage configuration to OMS")
	}

	if slices.Contains(b.Env.InstallSkipSteps, "argocd") || (cfg.Operations != nil && slices.Contains(cfg.Operations.Skip, "argocd")) {
		return fmt.Errorf("deployment.mode in-cluster requires the argocd step")
	}

	if len(cfg.Ceph.Hosts) != 0 && cfg.Ceph.Hosts[0].IPAddress != "127.0.0.1" {
		return fmt.Errorf("deployment.mode in-cluster requires a fresh deployment; migrate existing Ceph data separately")
	}

	if provider := cfg.Deployment.Storage.Provider; provider != "" && provider != files.StorageRookCeph {
		return fmt.Errorf("GCP bootstrap requires deployment.storage.provider rook-ceph in in-cluster mode")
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
	cfg.Deployment.Storage.Provider = files.StorageRookCeph
	cfg.Deployment.Storage.RookDevicePathFilter = "^/dev/disk/by-id/google-" + rookOSDDeviceName + "$"
	cfg.Deployment.Storage.KubeletDir = "/var/lib/k0s/kubelet"
	cfg.Ceph = files.CephConfig{}

	pg := cfg.Postgres.K8sManagedConfig
	if pg == nil {
		pg = &files.K8sManagedPostgresConfig{}
	}

	if pg.Version == "" {
		pg.Version = files.DefaultInClusterPostgresVersion
	}

	cfg.Postgres = files.PostgresConfig{
		Mode: "external", ServerAddress: postgres.ServiceAddress, Database: postgres.DatabaseName,
		K8sManagedConfig: pg,
	}

	return nil
}
