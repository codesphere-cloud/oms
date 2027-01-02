// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps

import "github.com/codesphere-cloud/oms/internal/installer/files"

// PostgresOperator is the key of the postgres-operator chart under `applications` in the pc-applications values.
const PostgresOperator = "postgres-operator"

// PostgresOperatorPcAppsValues derives the pc-applications values for the CloudNativePG operator of
// installs with PostgreSQL in the cluster. Kubernetes-only installs opt into the chart. Other
// installs follow the package's default.
func PostgresOperatorPcAppsValues(config *files.RootConfig) files.ChartValues {
	if !config.InCluster() && config.Postgres.Mode != files.PostgresModeInCluster {
		return files.ChartValues{}
	}

	return files.ChartValues{"applications": files.ChartValues{
		PostgresOperator: postgresOperatorApplication(config.Cluster.PgOperator, config.InCluster()),
	}}
}

func postgresOperatorApplication(operator *files.PgOperatorConfig, inCluster bool) files.ChartValues {
	application := files.ChartValues{"valuesObject": files.ChartValues{}}
	if operator != nil && len(operator.Override) > 0 {
		application["valuesObject"] = operator.Override
	}

	if operator != nil && !operator.Enabled {
		application["enabled"] = false

		return application
	}

	if inCluster {
		application["enabled"] = true
		// Adopt the Application created by earlier in-cluster installations.
		application["applicationName"] = PostgresOperator
	}

	return application
}
