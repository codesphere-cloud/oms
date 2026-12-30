// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s_test

import (
	"io"
	"io/fs"
	"os"

	"github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ConfigureSingleNodeMask", func() {
	const (
		path  = "/etc/k0s/k0s.yaml"
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	)

	var files *util.MockFileIO

	BeforeEach(func() {
		files = util.NewMockFileIO(GinkgoT())
	})

	It("leaves the default installation untouched", func() {
		Expect(k0s.ConfigureSingleNodeMask(files, 24)).To(Succeed())
	})

	It("rejects masks without usable pod addresses before writing", func() {
		Expect(k0s.ConfigureSingleNodeMask(files, 31)).To(MatchError(ContainSubstring("maximum /30")))
	})

	It("writes only the controller override to the default k0s config path", func() {
		reader, writer, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(reader.Close)
		files.EXPECT().MkdirAll("/etc/k0s", os.FileMode(0755)).Return(nil)
		files.EXPECT().OpenFile(path, flags, os.FileMode(0600)).Return(writer, nil)

		Expect(k0s.ConfigureSingleNodeMask(files, 23)).To(Succeed())

		data, err := io.ReadAll(reader)
		Expect(err).NotTo(HaveOccurred())
		Expect(data).To(MatchYAML(`apiVersion: k0s.k0sproject.io/v1beta1
kind: ClusterConfig
metadata:
  name: k0s
spec:
  controllerManager:
    extraArgs:
      node-cidr-mask-size: "23"`))
	})

	It("reuses the same generated config when retrying installation", func() {
		config := k0s.Config{
			APIVersion: "k0s.k0sproject.io/v1beta1",
			Kind:       "ClusterConfig",
			Metadata:   k0s.Metadata{Name: "k0s"},
			Spec:       k0s.Spec{ControllerManager: &k0s.ControllerManager{ExtraArgs: map[string]string{"node-cidr-mask-size": "23"}}},
		}
		data, err := config.Marshal()
		Expect(err).NotTo(HaveOccurred())
		files.EXPECT().MkdirAll("/etc/k0s", os.FileMode(0755)).Return(nil)
		files.EXPECT().OpenFile(path, flags, os.FileMode(0600)).Return(nil, fs.ErrExist)
		files.EXPECT().ReadFile(path).Return(data, nil)
		Expect(k0s.ConfigureSingleNodeMask(files, 23)).To(Succeed())
	})

	It("refuses to overwrite a pre-existing k0s configuration", func() {
		files.EXPECT().MkdirAll("/etc/k0s", os.FileMode(0755)).Return(nil)
		files.EXPECT().OpenFile(path, flags, os.FileMode(0600)).Return(nil, fs.ErrExist)
		files.EXPECT().ReadFile(path).Return([]byte("spec: {}"), nil)
		Expect(k0s.ConfigureSingleNodeMask(files, 23)).To(MatchError(ContainSubstring("refusing to overwrite")))
	})
})
