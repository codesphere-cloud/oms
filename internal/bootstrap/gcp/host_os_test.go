// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package gcp_test

import (
	"encoding/json"

	"github.com/codesphere-cloud/oms/internal/bootstrap/gcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("HostOS", func() {
	It("lists the supported host operating systems", func() {
		Expect(gcp.SupportedHostOSes()).To(Equal([]string{"rhel-9", "ubuntu", "ubuntu-24.04"}))
	})

	It("boots Ubuntu 22.04 for the Ubuntu host OS", func() {
		image, err := gcp.HostOSUbuntu.SourceImage()
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts"))
	})

	It("boots Ubuntu 22.04 when no host OS is set, as infra files written before the selection did", func() {
		image, err := gcp.HostOS("").SourceImage()
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts"))
	})

	It("boots Ubuntu 24.04 for the Ubuntu 24.04 host OS", func() {
		image, err := gcp.HostOSUbuntu2404.SourceImage()
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("projects/ubuntu-os-cloud/global/images/family/ubuntu-2404-lts-amd64"))
	})

	It("boots RHEL 9.6 with Extended Update Support for the RHEL 9 host OS", func() {
		image, err := gcp.HostOSRHEL9.SourceImage()
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("projects/rhel-cloud/global/images/family/rhel-9-6-eus"))
	})

	It("rejects an unsupported host OS and names the supported ones", func() {
		_, err := gcp.HostOS("debian-12").SourceImage()
		Expect(err).To(MatchError(ContainSubstring(`unsupported host OS "debian-12" (supported: rhel-9, ubuntu, ubuntu-24.04)`)))
	})
})

var _ = Describe("HostOSFor", func() {
	It("defaults the Ceph VMs to Ubuntu 22.04 and every other VM to Ubuntu 24.04", func() {
		env := &gcp.CodesphereEnvironment{}
		Expect(env.HostOSFor(gcp.VMRoleCeph)).To(Equal(gcp.HostOSUbuntu))
		Expect(env.HostOSFor(gcp.VMRoleK0s)).To(Equal(gcp.HostOSUbuntu2404))
	})

	It("applies --os to every role", func() {
		env := &gcp.CodesphereEnvironment{HostOS: gcp.HostOSRHEL9}
		Expect(env.HostOSFor(gcp.VMRoleCeph)).To(Equal(gcp.HostOSRHEL9))
		Expect(env.HostOSFor(gcp.VMRoleK0s)).To(Equal(gcp.HostOSRHEL9))
	})

	It("prefers the role's own selection over --os", func() {
		env := &gcp.CodesphereEnvironment{HostOS: gcp.HostOSRHEL9, CephHostOS: gcp.HostOSUbuntu, K0sHostOS: gcp.HostOSUbuntu2404}
		Expect(env.HostOSFor(gcp.VMRoleCeph)).To(Equal(gcp.HostOSUbuntu))
		Expect(env.HostOSFor(gcp.VMRoleK0s)).To(Equal(gcp.HostOSUbuntu2404))
	})

	It("resolves every role to host_os for an infra file that records only it", func() {
		var env gcp.CodesphereEnvironment
		Expect(json.Unmarshal([]byte(`{"host_os": "ubuntu"}`), &env)).To(Succeed())
		Expect(env.HostOSFor(gcp.VMRoleCeph)).To(Equal(gcp.HostOSUbuntu))
		Expect(env.HostOSFor(gcp.VMRoleK0s)).To(Equal(gcp.HostOSUbuntu))
	})

	It("writes the resolved host OS of every role to the infra file", func() {
		env := &gcp.CodesphereEnvironment{CephHostOS: gcp.HostOSRHEL9}
		Expect(env.ResolveHostOSes()).To(Succeed())
		out, err := json.Marshal(env)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(ContainSubstring(`"ceph_host_os":"rhel-9"`))
		Expect(string(out)).To(ContainSubstring(`"k0s_host_os":"ubuntu-24.04"`))
	})
})
