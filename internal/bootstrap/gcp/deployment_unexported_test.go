// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("GCP in-cluster bootstrap", func() {
	It("keeps the package PostgreSQL default and configures Argo CD to pull charts from the mirror", func() {
		bootstrapper := &Bootstrapper{Env: &CodesphereEnvironment{
			DeploymentMode:       files.DeploymentInCluster,
			Airgapped:            true,
			WriteConfig:          true,
			RemoteOmsBinaryPath:  "/tmp/oms",
			RegistryType:         RegistryTypeLocalContainer,
			ContainerRegistryURL: "10.10.0.5:5000",
		}}
		cfg := &files.RootConfig{}

		Expect(bootstrapper.configureDeploymentMode(cfg)).To(Succeed())
		Expect(cfg.Postgres.Mode).To(Equal(files.PostgresModeInCluster))
		Expect(cfg.Postgres.K8sManagedConfig).NotTo(BeNil())
		Expect(cfg.Postgres.K8sManagedConfig.Version).To(BeEmpty())
		Expect(bootstrapper.generateRegistryTrustArg()).To(ContainSubstring("--argo-registry-url 10.10.0.5:5000/codesphere-cloud/charts"))
	})

	It("passes the jumpbox chart registry and its CA for connected in-cluster deployments", func() {
		bootstrapper := &Bootstrapper{Env: &CodesphereEnvironment{
			DeploymentMode:       files.DeploymentInCluster,
			RegistryType:         RegistryTypeLocalContainer,
			ContainerRegistryURL: "10.10.0.5:5000",
		}}

		Expect(bootstrapper.generateRegistryTrustArg()).To(Equal(
			" --argo-registry-ca " + jumpboxRegistryCertFile +
				" --argo-registry-url 10.10.0.5:5000/codesphere-cloud/charts",
		))
	})
})
