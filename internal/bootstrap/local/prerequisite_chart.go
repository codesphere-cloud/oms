// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
)

// installPrerequisiteChart installs operators needed before Argo CD is available.
func (b *LocalBootstrapper) installPrerequisiteChart(chart installer.ChartConfig, username, password string) error {
	helm := b.helmClient
	if helm == nil {
		return fmt.Errorf("helm client is not set")
	}

	err := installer.LoginChartRegistry(b.ctx, helm, chart.ChartName, username, password)
	if err != nil {
		return fmt.Errorf("authenticate prerequisite chart registry: %w", err)
	}

	err = installer.ReconcilePrerequisiteChart(b.ctx, helm, chart)
	if err != nil {
		return fmt.Errorf("install prerequisite chart: %w", err)
	}

	return nil
}
