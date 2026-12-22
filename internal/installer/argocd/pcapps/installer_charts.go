// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps

import "github.com/codesphere-cloud/oms/internal/installer/files"

// Each name is the key of the chart under `applications` in the pc-applications values.
const (
	MsBackendClickHouse = "ms-backend-clickhouse"
	MsBackendK8s        = "ms-backend-k8s"
	MsBackendOpenSearch = "ms-backend-opensearch"
	MsBackendPostgres   = "ms-backend-postgres"
	MsBackendS3         = "ms-backend-s3"
	PostgresOperator    = "postgres-operator"
	Rgw                 = "rgw"
	RgwLoadBalancer     = "rgw-load-balancer"
)

// InstallerChartsPcAppsValues derives chart values from the install config.
// Charts requested by the config use the pc-applications enablement default.
func InstallerChartsPcAppsValues(config *files.RootConfig) files.ChartValues {
	applications := files.ChartValues{}
	setApplication(applications, MsBackendS3, msBackendS3Installed(config), msBackendS3Values(config))
	setApplication(applications, Rgw, rgwInstalled(config), rgwValues(config))
	setApplication(applications, RgwLoadBalancer, rgwLoadBalancerInstalled(config), rgwLoadBalancerValues(config))

	if config.InCluster() || config.Postgres.Mode == files.PostgresModeInCluster {
		applications[PostgresOperator] = postgresOperatorApplication(config.Cluster.PgOperator, config.InCluster())
	}

	return files.ChartValues{"applications": applications}
}

// Kubernetes-only installs opt into the chart. Other installs follow the package's default.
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

// setApplication sets the entry of a chart: `enabled: false` when the config does not request it,
// otherwise its values, and no entry when it has none.
func setApplication(applications files.ChartValues, name string, installed bool, values files.ChartValues) {
	switch {
	case !installed:
		applications[name] = files.ChartValues{"enabled": false}
	case len(values) > 0:
		applications[name] = files.ChartValues{"valuesObject": values}
	}
}

// enabled mirrors the installer's isComponentEnabled: a component without `enabled` is enabled.
func enabled(flag *bool) bool {
	return flag == nil || *flag
}

// hasCeph reports whether the config has a ceph cluster to serve rgw.
func hasCeph(config *files.RootConfig) bool {
	return len(config.Ceph.Hosts) > 0
}

// ManagedBackendStorageDefaults selects block storage without changing provider enablement.
func ManagedBackendStorageDefaults(rwoClass, postgresClass string) map[string]any {
	apps := map[string]any{}
	if postgresClass != "" {
		apps[MsBackendPostgres] = map[string]any{
			"valuesObject": map[string]any{"storageClass": postgresClass},
		}
	}

	if rwoClass != "" {
		apps[MsBackendOpenSearch] = map[string]any{"valuesObject": map[string]any{"storageClass": rwoClass}}
		// Valkey v0 and RabbitMQ v0 share the Kubernetes backend.
		apps[MsBackendK8s] = map[string]any{
			"valuesObject": map[string]any{"storageClass": rwoClass},
		}
		apps[MsBackendClickHouse] = map[string]any{
			"valuesObject": map[string]any{"workload": map[string]any{"storageClass": rwoClass}},
		}
	}

	if len(apps) == 0 {
		return nil
	}

	return map[string]any{"applications": apps}
}
