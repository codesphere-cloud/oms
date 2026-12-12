// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps

import "github.com/codesphere-cloud/oms/internal/installer/files"

// Each name is the key of the chart under `applications` in the pc-applications values.
const (
	MsBackendS3      = "ms-backend-s3"
	PostgresOperator = "postgres-operator"
	Rgw              = "rgw"
	RgwLoadBalancer  = "rgw-load-balancer"
)

// InstallerChartsPcAppsValues derives chart values from the install config.
// Charts requested by the config use the pc-applications enablement default.
func InstallerChartsPcAppsValues(config *files.RootConfig) files.ChartValues {
	applications := files.ChartValues{}
	setApplication(applications, MsBackendS3, msBackendS3Installed(config), msBackendS3Values(config))
	setApplication(applications, Rgw, rgwInstalled(config), rgwValues(config))
	setApplication(applications, RgwLoadBalancer, rgwLoadBalancerInstalled(config), rgwLoadBalancerValues(config))

	if config.Postgres.Mode == files.PostgresModeInCluster {
		applications[PostgresOperator] = postgresOperatorApplication(config.Cluster.PgOperator)
	}

	return files.ChartValues{"applications": applications}
}

// The package enables the application when it drops the Helm install.
func postgresOperatorApplication(operator *files.PgOperatorConfig) files.ChartValues {
	application := files.ChartValues{"valuesObject": files.ChartValues{}}
	if operator == nil {
		return application
	}

	if !operator.Enabled {
		application["enabled"] = false
	}
	if len(operator.Override) > 0 {
		application["valuesObject"] = operator.Override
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
