// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps

import (
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

// Each name is the key of the chart under `applications` in the pc-applications values.
const (
	MsBackendS3     = "ms-backend-s3"
	Rgw             = "rgw"
	RgwLoadBalancer = "rgw-load-balancer"
)

// InstallerChartsPcAppsValues derives chart values from the install config.
// Masterdata selects the shared operator. Other charts use their packaged enablement defaults.
func InstallerChartsPcAppsValues(config *files.RootConfig) files.ChartValues {
	applications := files.ChartValues{}
	setApplication(applications, MsBackendS3, msBackendS3Installed(config), msBackendS3Values(config))
	setApplication(applications, Rgw, rgwInstalled(config), rgwValues(config))
	setApplication(applications, RgwLoadBalancer, rgwLoadBalancerInstalled(config), rgwLoadBalancerValues(config))

	if config.Postgres.Mode == files.PostgresModeInCluster {
		applications["postgres-operator"] = postgresOperatorApplication(config)
	}

	return files.ChartValues{"applications": applications}
}

// postgresOperatorApplication enables the operator for masterdata even on pc-applications
// releases where the chart defaults to disabled. The package supplies the chart version.
func postgresOperatorApplication(config *files.RootConfig) files.ChartValues {
	operator := config.Cluster.PgOperator
	if operator != nil && !operator.Enabled {
		return files.ChartValues{"enabled": false}
	}

	application := files.ChartValues{"enabled": true}
	if operator != nil && len(operator.Override) > 0 {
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
