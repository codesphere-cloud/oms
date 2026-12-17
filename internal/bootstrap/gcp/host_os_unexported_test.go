// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Air-gapped host OS check", func() {
	resolved := func(env *CodesphereEnvironment) *Bootstrapper {
		Expect(env.ResolveHostOSes()).To(Succeed())

		return &Bootstrapper{Env: env}
	}

	It("refuses Ceph VMs on another distribution than the jumpbox", func() {
		b := resolved(&CodesphereEnvironment{Airgapped: true, CephHostOS: HostOSRHEL9})

		Expect(b.validateAirgappedHostOSes()).To(MatchError(ContainSubstring(
			"--airgapped needs every VM on the jumpbox's distribution, but ceph-1 boots rhel-9 and the jumpbox ubuntu-24.04")))
	})

	It("accepts the Ceph VMs on Ubuntu 22.04 and the others on 24.04", func() {
		b := resolved(&CodesphereEnvironment{Airgapped: true})

		Expect(b.validateAirgappedHostOSes()).To(Succeed())
	})

	It("ignores the Ceph selection when the in-cluster mode creates no Ceph VMs", func() {
		b := resolved(&CodesphereEnvironment{Airgapped: true, DeploymentMode: files.DeploymentInCluster, K0sHostOS: HostOSRHEL9})

		Expect(b.validateAirgappedHostOSes()).To(Succeed())
	})

	It("checks nothing for a connected bootstrap", func() {
		b := resolved(&CodesphereEnvironment{CephHostOS: HostOSRHEL9})

		Expect(b.validateAirgappedHostOSes()).To(Succeed())
	})
})
