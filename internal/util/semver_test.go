// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util_test

import (
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("InstallVersionAtLeast", func() {
	const minimum = "v1.106.0"

	It("rejects lower tagged releases", func() {
		Expect(util.InstallVersionAtLeast("codesphere-v1.105.0", minimum)).To(BeFalse())
	})

	It("accepts exact tagged releases", func() {
		Expect(util.InstallVersionAtLeast("codesphere-v1.106.0", minimum)).To(BeTrue())
	})

	It("compares numbered versions without a prefix", func() {
		Expect(util.InstallVersionAtLeast("1.105.0", minimum)).To(BeFalse())
	})

	It("compares dash-separated release branch names", func() {
		Expect(util.InstallVersionAtLeast("codesphere-1-105-0", minimum)).To(BeFalse())
		Expect(util.InstallVersionAtLeast("codesphere-1-114-0", minimum)).To(BeTrue())
	})

	It("accepts the master build", func() {
		Expect(util.InstallVersionAtLeast("master", minimum)).To(BeTrue())
	})

	It("accepts feature branch builds", func() {
		Expect(util.InstallVersionAtLeast("feature-installer-config", minimum)).To(BeTrue())
	})

	It("rejects an empty version", func() {
		Expect(util.InstallVersionAtLeast("", minimum)).To(BeFalse())
	})
})
