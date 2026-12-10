// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// ConfigureOperator uses the dependency phase's shared CNPG chart unless a legacy local release owns it.
func ConfigureOperator(helm installer.HelmClient, cluster *files.ClusterConfig) error {
	legacyOperator, err := helm.FindReleaseIncludingPending(Namespace, ReleaseName)
	if err != nil {
		return fmt.Errorf("checking for the legacy local CloudNativePG release: %w", err)
	}

	if legacyOperator != nil && legacyOperator.Failed {
		return fmt.Errorf("legacy CloudNativePG Helm release %s/%s failed. Inspect it with 'helm status %s --namespace %s', repair the release in place, then rerun bootstrap",
			Namespace, ReleaseName, ReleaseName, Namespace)
	}

	if legacyOperator != nil && legacyOperator.Pending {
		return fmt.Errorf("legacy CloudNativePG Helm release %s/%s is pending. Inspect it with 'helm status %s --namespace %s'. Wait for the operation to finish or recover the interrupted release in place before rerunning bootstrap",
			Namespace, ReleaseName, ReleaseName, Namespace)
	}

	if cluster.PgOperator == nil {
		cluster.PgOperator = &files.PgOperatorConfig{}
	}

	cluster.PgOperator.Enabled = legacyOperator == nil
	cluster.PgOperator.ManagedExternally = legacyOperator != nil

	return nil
}
