// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"
	"github.com/codesphere-cloud/oms/internal/installer"
)

// installPrerequisiteChart passes local bootstrap credentials to the shared Helm installer.
func (b *LocalBootstrapper) installPrerequisiteChart(chart installer.ChartConfig) error {
	if b.helmClient == nil {
		return fmt.Errorf("helm client is not set")
	}

	username, password := "", ""
	if b.Env != nil {
		username, password = b.Env.RegistryUser, b.Env.RegistryPassword
	}

	if err := installer.InstallPrerequisiteChart(b.ctx, b.helmClient, chart, username, password); err != nil {
		return fmt.Errorf("install local bootstrap chart: %w", err)
	}
	return nil
}
