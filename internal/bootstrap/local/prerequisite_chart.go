// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
)

type prerequisiteChartConfig struct {
	Name, Chart, RepoURL, TargetRevision, Namespace string
	Values                                          map[string]interface{}
}

// installPrerequisiteChart installs operators needed before Argo CD is available.
func (b *LocalBootstrapper) installPrerequisiteChart(cfg prerequisiteChartConfig) error {
	if b.helmClient == nil {
		return fmt.Errorf("helm client is not set")
	}

	username, password := "", ""
	if b.Env != nil {
		username, password = b.Env.RegistryUser, b.Env.RegistryPassword
	}

	if err := installer.InstallPrerequisiteChart(b.ctx, b.helmClient, installer.ChartConfig{
		ReleaseName: cfg.Name, ChartName: cfg.Chart, RepoURL: cfg.RepoURL,
		Namespace: cfg.Namespace, Version: cfg.TargetRevision, Values: cfg.Values,
	}, username, password); err != nil {
		return fmt.Errorf("install local prerequisite chart: %w", err)
	}

	return nil
}
