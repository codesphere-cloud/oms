// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("K0sctl", func() {
	var (
		mockEnv        *env.MockEnv
		mockHTTP       *portal.MockHTTP
		mockFileWriter *util.MockFileIO
		versionCommand *k0s.MockVersionCommand
		cacheDir       string
		cachedPath     string
		k0sctl         *k0s.K0sctl
	)

	BeforeEach(func() {
		mockEnv = env.NewMockEnv(GinkgoT())
		mockHTTP = portal.NewMockHTTP(GinkgoT())
		mockFileWriter = util.NewMockFileIO(GinkgoT())
		cacheDir = "oms-cache"
		cachedPath = filepath.Join(cacheDir, "k0sctl-v0.32.1")

		mockEnv.EXPECT().GetOmsCacheDir().Return(cacheDir, nil)
		mockFileWriter.EXPECT().MkdirAll(cacheDir, os.FileMode(0755)).Return(nil)

		k0sctl = k0s.NewK0sctl(context.Background(), mockHTTP, mockEnv, mockFileWriter)
		versionCommand = k0s.NewMockVersionCommand(GinkgoT())
		k0sctl.VersionCommand = versionCommand
		k0sctl.Goos = "linux"
		k0sctl.Goarch = "amd64"
	})

	expectCachedVersion := func(version string) {
		versionCommand.EXPECT().Output(context.Background(), cachedPath).
			Return("version: "+version+"\ncommit: test\n", nil).Once()
	}

	expectDownload := func(version string) {
		url := "https://github.com/k0sproject/k0sctl/releases/download/" + version + "/k0sctl-linux-amd64"
		downloadFile := downloadSink()

		mockFileWriter.EXPECT().CreateTemp(filepath.Dir(cachedPath), filepath.Base(cachedPath)+".*.partial").Return(cachedPath+".partial", nil)
		mockFileWriter.EXPECT().Create(cachedPath+".partial").Return(downloadFile, nil)
		mockHTTP.EXPECT().Download(url, downloadFile, false).Return(nil)
		mockFileWriter.EXPECT().Chmod(cachedPath+".partial", os.FileMode(0755)).Return(nil)
		mockFileWriter.EXPECT().Rename(cachedPath+".partial", cachedPath).Return(nil)
	}

	It("reuses a cached binary with the requested version", func() {
		expectCachedVersion("v0.32.1")
		mockFileWriter.EXPECT().Exists(cachedPath).Return(true)

		result, err := k0sctl.Download("v0.32.1", k0s.DownloadOptions{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(k0s.DownloadResult{Path: cachedPath, Cached: true}))
	})

	It("replaces a cached binary with a different version without force", func() {
		expectCachedVersion("v0.31.0")
		mockFileWriter.EXPECT().Exists(cachedPath).Return(true)
		expectDownload("v0.32.1")

		result, err := k0sctl.Download("v0.32.1", k0s.DownloadOptions{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(k0s.DownloadResult{Path: cachedPath}))
	})

	It("resolves an unpinned version and reuses the matching binary", func() {
		expectCachedVersion("v0.32.1")
		mockHTTP.EXPECT().Get("https://api.github.com/repos/k0sproject/k0sctl/releases/latest").
			Return([]byte(`{"tag_name":"v0.32.1"}`), nil)
		mockFileWriter.EXPECT().Exists(cachedPath).Return(true)

		result, err := k0sctl.Download("", k0s.DownloadOptions{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(k0s.DownloadResult{Path: cachedPath, Cached: true}))
	})

	It("downloads the Linux amd64 binary on other platforms", func() {
		k0sctl.Goos = "darwin"
		k0sctl.Goarch = "arm64"

		mockFileWriter.EXPECT().Exists(cachedPath).Return(false)
		expectDownload("v0.32.1")

		result, err := k0sctl.Download("v0.32.1", k0s.DownloadOptions{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(k0s.DownloadResult{Path: cachedPath}))
	})

	It("reuses a cached binary by its file name on platforms that cannot run it", func() {
		k0sctl.Goos = "windows"
		k0sctl.Goarch = "amd64"

		mockFileWriter.EXPECT().Exists(cachedPath).Return(true)

		result, err := k0sctl.Download("v0.32.1", k0s.DownloadOptions{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(k0s.DownloadResult{Path: cachedPath, Cached: true}))
	})
})
