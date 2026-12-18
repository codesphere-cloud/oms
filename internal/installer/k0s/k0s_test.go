// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/installer/k0s"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/codesphere-cloud/oms/internal/util"
)

var _ = Describe("SingleNodeInstallArgs", func() {
	It("passes a custom pod limit as one kubelet argument", func() {
		Expect(k0s.SingleNodeInstallArgs(200)).To(Equal([]string{
			"install", "controller", "--single", "--enable-worker", "--no-taints=true",
			"--kubelet-extra-args=--max-pods=200",
		}))
	})

	It("omits extra kubelet arguments for the default limit of 110 pods", func() {
		Expect(k0s.SingleNodeInstallArgs(110)).To(Equal([]string{
			"install", "controller", "--single", "--enable-worker", "--no-taints=true",
		}))
	})
})

var _ = Describe("K0s", func() {
	var (
		k0sManager     k0s.Manager
		k0sImpl        *k0s.K0s
		mockEnv        *env.MockEnv
		mockHTTP       *portal.MockHTTP
		mockFileWriter *util.MockFileIO
		tempDir        string
		workDir        string
		k0sPath        string
	)

	BeforeEach(func() {
		mockEnv = env.NewMockEnv(GinkgoT())
		mockHTTP = portal.NewMockHTTP(GinkgoT())
		mockFileWriter = util.NewMockFileIO(GinkgoT())

		tempDir = GinkgoT().TempDir()
		workDir = filepath.Join(tempDir, "oms-workdir")
		k0sPath = filepath.Join(workDir, "k0s-v1.29.1+k0s.0-amd64")

		k0sManager = k0s.NewK0s(context.Background(), mockHTTP, mockEnv, mockFileWriter)
		k0sImpl = k0sManager.(*k0s.K0s)
	})

	Describe("NewK0s", func() {
		It("creates a new K0s with correct parameters", func() {
			newK0s := k0s.NewK0s(context.Background(), mockHTTP, mockEnv, mockFileWriter)
			Expect(newK0s).ToNot(BeNil())

			// Type assertion to access fields
			k0sStruct := newK0s.(*k0s.K0s)
			Expect(k0sStruct.HTTP).To(Equal(mockHTTP))
			Expect(k0sStruct.Env).To(Equal(mockEnv))
			Expect(k0sStruct.FileWriter).To(Equal(mockFileWriter))
			Expect(k0sStruct.Goos).ToNot(BeEmpty())
			Expect(k0sStruct.Goarch).ToNot(BeEmpty())
		})

		It("implements Manager interface", func() {
			manager := k0s.NewK0s(context.Background(), mockHTTP, mockEnv, mockFileWriter)
			Expect(manager).ToNot(BeNil())
		})
	})

	Describe("GetLatestVersion", func() {
		Context("when version fetch succeeds", func() {
			It("returns the latest version", func() {
				mockHTTP.EXPECT().Get("https://docs.k0sproject.io/stable.txt").Return([]byte("v1.29.1+k0s.0"), nil)

				version, err := k0sManager.GetLatestVersion()
				Expect(err).ToNot(HaveOccurred())
				Expect(version).To(Equal("v1.29.1+k0s.0"))
			})
		})

		Context("when version fetch fails", func() {
			It("returns an error", func() {
				mockHTTP.EXPECT().Get("https://docs.k0sproject.io/stable.txt").Return(nil, errors.New("network error"))

				_, err := k0sManager.GetLatestVersion()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to fetch version info"))
				Expect(err.Error()).To(ContainSubstring("network error"))
			})
		})

		Context("when version is empty", func() {
			It("returns an error", func() {
				emptyVersionBytes := []byte("   \n  ")
				mockHTTP.EXPECT().Get("https://docs.k0sproject.io/stable.txt").Return(emptyVersionBytes, nil)

				_, err := k0sManager.GetLatestVersion()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("version info is empty"))
			})
		})

		Context("when version has whitespace", func() {
			It("trims whitespace correctly", func() {
				versionWithWhitespace := []byte("  v1.29.1+k0s.0  \n")
				mockHTTP.EXPECT().Get("https://docs.k0sproject.io/stable.txt").Return(versionWithWhitespace, nil)

				version, err := k0sManager.GetLatestVersion()
				Expect(err).ToNot(HaveOccurred())
				Expect(version).To(Equal("v1.29.1+k0s.0"))
			})
		})
	})

	Describe("Download", func() {
		Context("Platform support", func() {
			BeforeEach(func() {
				k0sImpl.Goos = "darwin"
				k0sImpl.Goarch = "arm64"

				mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
				mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)
			})

			It("downloads the Linux amd64 binary on other platforms", func() {
				Expect(os.MkdirAll(workDir, 0755)).To(Succeed())
				realFile, err := os.Create(filepath.Join(workDir, "download"))
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(util.CloseFileIgnoreError, realFile)

				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)
				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)
				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath}))
			})

			It("hides the download progress with NoProgress but not with Quiet", func() {
				Expect(os.MkdirAll(workDir, 0755)).To(Succeed())
				realFile, err := os.Create(filepath.Join(workDir, "download"))
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(util.CloseFileIgnoreError, realFile)

				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)
				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)
				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, true).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{NoProgress: true})
				Expect(err).ToNot(HaveOccurred())
				Expect(result.Path).To(Equal(k0sPath))
			})

			It("reuses a cached binary by its file name on platforms that cannot run it", func() {
				// The cached binary is a Linux amd64 executable, which this host cannot ask for its version.
				mockFileWriter.EXPECT().Exists(k0sPath).Return(true)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{CacheOnly: true})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath, Cached: true}))
			})
		})

		Context("Version fetching", func() {
			BeforeEach(func() {
				k0sImpl.Goos = "linux"
				k0sImpl.Goarch = "amd64"
			})

			It("should handle version parameter correctly", func() {
				mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
				mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)

				// Create the workdir first
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())

				// Create a real file for the test
				realFile, err := os.Create(k0sPath)
				Expect(err).ToNot(HaveOccurred())

				defer util.CloseFileIgnoreError(realFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result.Path).To(Equal(k0sPath))
			})
		})

		Context("File existence checks", func() {
			BeforeEach(func() {
				k0sImpl.Goos = "linux"
				k0sImpl.Goarch = "amd64"

				mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
				mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)
			})

			It("should reuse a cached k0s binary with the requested version", func() {
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(k0sPath, []byte("#!/bin/sh\nprintf 'v1.29.1+k0s.0\\n'\n"), 0755)
				Expect(err).ToNot(HaveOccurred())
				mockFileWriter.EXPECT().Exists(k0sPath).Return(true)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath, Cached: true}))
			})

			It("should replace a cached k0s binary with a different version", func() {
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(k0sPath, []byte("#!/bin/sh\nprintf 'v1.28.0+k0s.0\\n'\n"), 0755)
				Expect(err).ToNot(HaveOccurred())
				mockFileWriter.EXPECT().Exists(k0sPath).Return(true)

				realFile, err := os.Create(k0sPath)
				Expect(err).ToNot(HaveOccurred())

				defer util.CloseFileIgnoreError(realFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath}))
			})

			It("should fail instead of downloading a missing k0s binary when cache only is set", func() {
				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)

				_, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{CacheOnly: true})
				Expect(err).To(MatchError(ContainSubstring("k0s v1.29.1+k0s.0 not found in OMS cache")))
			})

			It("should proceed when k0s binary exists and force is true", func() {
				mockFileWriter.EXPECT().Exists(k0sPath).Return(true)

				// Create the workdir first
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())

				// Create a real file for the test
				realFile, err := os.Create(k0sPath)
				Expect(err).ToNot(HaveOccurred())

				defer util.CloseFileIgnoreError(realFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{Force: true})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath}))
			})
		})

		Context("File operations", func() {
			BeforeEach(func() {
				k0sImpl.Goos = "linux"
				k0sImpl.Goarch = "amd64"

				mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
				mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)
			})

			It("should fail when file creation fails", func() {
				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return("", errors.New("permission denied"))

				_, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to create"))
				Expect(err.Error()).To(ContainSubstring("permission denied"))
			})

			It("should fail when download fails", func() {
				// Create a mock file for the test
				mockFile, err := os.CreateTemp("", "k0s-test")
				Expect(err).ToNot(HaveOccurred())

				defer func() {
					_ = os.Remove(mockFile.Name())
				}()
				defer util.CloseFileIgnoreError(mockFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(mockFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", mockFile, false).Return(errors.New("download failed"))
				// The truncated destination must not stay behind as a reusable cache entry.
				mockFileWriter.EXPECT().Remove(k0sPath + ".partial").Return(nil)

				_, err = k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to download https://github.com/k0sproject/k0s/releases/download/"))
				Expect(err.Error()).To(ContainSubstring("download failed"))
			})

			It("should succeed with default options", func() {
				// Create a real file in temp directory for mock Create to return
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())

				realFile, err := os.Create(k0sPath)
				Expect(err).ToNot(HaveOccurred())

				defer util.CloseFileIgnoreError(realFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: k0sPath}))
			})
		})

		Context("URL construction", func() {
			BeforeEach(func() {
				k0sImpl.Goos = "linux"

				mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
				mockFileWriter.EXPECT().Exists(k0sPath).Return(false)
			})

			It("should construct correct download URL for amd64", func() {
				k0sImpl.Goarch = "amd64"

				mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)

				// Create the workdir first
				err := os.MkdirAll(workDir, 0755)
				Expect(err).ToNot(HaveOccurred())

				// Create a real file for the test
				realFile, err := os.Create(k0sPath)
				Expect(err).ToNot(HaveOccurred())

				defer util.CloseFileIgnoreError(realFile)

				mockFileWriter.EXPECT().CreateTemp(filepath.Dir(k0sPath), filepath.Base(k0sPath)+".*.partial").Return(k0sPath+".partial", nil)

				mockFileWriter.EXPECT().Create(k0sPath+".partial").Return(realFile, nil)
				mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/v1.29.1+k0s.0/k0s-v1.29.1+k0s.0-amd64", realFile, false).Return(nil)
				mockFileWriter.EXPECT().Chmod(k0sPath+".partial", os.FileMode(0755)).Return(nil)
				mockFileWriter.EXPECT().Rename(k0sPath+".partial", k0sPath).Return(nil)

				result, err := k0sManager.Download("v1.29.1+k0s.0", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result.Path).To(Equal(k0sPath))
			})
		})
	})

	Describe("DownloadAirgapBundle", func() {
		const (
			legacyVersion = "v1.31.14+k0s.0"
			modernVersion = "v1.36.3+k0s.2"
		)

		var (
			legacyAsset = "k0s-airgap-bundle-" + legacyVersion + "-amd64"
			modernAsset = "k0s-airgap-bundle-" + modernVersion + "-linux-amd64.tar"
		)

		// bundlePath is the fixed name under which the bundle of version is cached.
		bundlePath := func(version string) string {
			return filepath.Join(workDir, "k0s-airgap-bundle-"+version+"-linux-amd64.tar")
		}

		// expectAirgapDownload sets up the http and file mocks for downloading assetName,
		// which the release lists after otherAssets. The transfer fails with downloadErr.
		expectAirgapDownload := func(version, assetName string, downloadErr error, otherAssets ...string) {
			path := bundlePath(version)

			mockHTTP.EXPECT().Get("https://api.github.com/repos/k0sproject/k0s/releases/tags/"+version).
				Return(releaseJSON(append(otherAssets, assetName)...), nil)

			Expect(os.MkdirAll(workDir, 0755)).To(Succeed())

			realFile, err := os.Create(path)
			Expect(err).ToNot(HaveOccurred())

			// The file is closed by the code under test; this only covers early failures.
			DeferCleanup(util.CloseFileIgnoreError, realFile)

			mockFileWriter.EXPECT().CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.partial").Return(path+".partial", nil)

			mockFileWriter.EXPECT().Create(path+".partial").Return(realFile, nil)
			mockHTTP.EXPECT().Download(
				"https://github.com/k0sproject/k0s/releases/download/"+version+"/"+assetName, realFile, false,
			).Return(downloadErr)

			if downloadErr != nil {
				mockFileWriter.EXPECT().Remove(path + ".partial").Return(nil)

				return
			}

			mockFileWriter.EXPECT().Chmod(path+".partial", os.FileMode(0644)).Return(nil)
			mockFileWriter.EXPECT().Rename(path+".partial", path).Return(nil)
		}

		BeforeEach(func() {
			k0sImpl.Goos = "linux"
			k0sImpl.Goarch = "amd64"

			mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
			mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(nil)
		})

		DescribeTable("resolves the release asset of the platform",
			func(version, assetName string, otherAssets ...string) {
				mockFileWriter.EXPECT().Exists(bundlePath(version)).Return(false)
				expectAirgapDownload(version, assetName, nil, otherAssets...)

				result, err := k0sManager.DownloadAirgapBundle(version, "", k0s.DownloadOptions{})
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(k0s.DownloadResult{Path: bundlePath(version)}))
			},
			Entry("legacy name used up to k0s v1.35", legacyVersion, legacyAsset),
			Entry("current name with OS and extension used since k0s v1.36", modernVersion, modernAsset),
			Entry("legacy name with a tar extension", legacyVersion, legacyAsset+".tar"),
			Entry("ignoring assets of other platforms", modernVersion, modernAsset,
				"k0s-airgap-bundle-"+modernVersion+"-linux-arm64.tar",
				"k0s-airgap-bundle-"+modernVersion+"-windows2022-amd64.tar"),
		)

		It("reuses a cached bundle without contacting the release API", func() {
			mockFileWriter.EXPECT().Exists(bundlePath(modernVersion)).Return(true)

			result, err := k0sManager.DownloadAirgapBundle(modernVersion, "", k0s.DownloadOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(result).To(Equal(k0s.DownloadResult{Path: bundlePath(modernVersion), Cached: true}))
		})

		It("fails instead of downloading a missing bundle when cache only is set", func() {
			mockFileWriter.EXPECT().Exists(bundlePath(modernVersion)).Return(false)

			_, err := k0sManager.DownloadAirgapBundle(modernVersion, "", k0s.DownloadOptions{CacheOnly: true})
			Expect(err).To(MatchError(ContainSubstring("k0s airgap bundle " + modernVersion + " not found")))
		})

		It("re-downloads a cached bundle when force is set", func() {
			expectAirgapDownload(modernVersion, modernAsset, nil)

			result, err := k0sManager.DownloadAirgapBundle(modernVersion, "", k0s.DownloadOptions{Force: true})
			Expect(err).ToNot(HaveOccurred())
			Expect(result).To(Equal(k0s.DownloadResult{Path: bundlePath(modernVersion)}))
		})

		It("removes a partial bundle when the transfer fails", func() {
			mockFileWriter.EXPECT().Exists(bundlePath(modernVersion)).Return(false)
			expectAirgapDownload(modernVersion, modernAsset, errors.New("connection reset"))

			_, err := k0sManager.DownloadAirgapBundle(modernVersion, "", k0s.DownloadOptions{})
			Expect(err).To(MatchError(ContainSubstring("failed to download")))
		})

		It("fails when the release metadata cannot be fetched", func() {
			mockFileWriter.EXPECT().Exists(bundlePath(legacyVersion)).Return(false)
			mockHTTP.EXPECT().Get("https://api.github.com/repos/k0sproject/k0s/releases/tags/"+legacyVersion).
				Return(nil, errors.New("network error"))

			_, err := k0sManager.DownloadAirgapBundle(legacyVersion, "", k0s.DownloadOptions{})
			Expect(err).To(MatchError(ContainSubstring("failed to fetch k0s release")))
		})

		It("fails when the release has no airgap bundle for the platform", func() {
			mockFileWriter.EXPECT().Exists(bundlePath(legacyVersion)).Return(false)
			mockHTTP.EXPECT().Get("https://api.github.com/repos/k0sproject/k0s/releases/tags/"+legacyVersion).
				Return(releaseJSON("k0s-v1.31.14+k0s.0-amd64"), nil)

			_, err := k0sManager.DownloadAirgapBundle(legacyVersion, "", k0s.DownloadOptions{})
			Expect(err).To(MatchError(ContainSubstring("no airgap bundle for linux/amd64")))
		})
	})

	Describe("cache failures", func() {
		BeforeEach(func() {
			k0sImpl.Goos = "linux"
			k0sImpl.Goarch = "amd64"
		})

		It("fails when the cache directory cannot be determined", func() {
			mockEnv.EXPECT().GetOmsCacheDir().Return("", errors.New("no cache dir"))

			_, err := k0sManager.DownloadAirgapBundle("v1.31.14+k0s.0", "", k0s.DownloadOptions{})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to determine cache directory"))
		})

		It("fails when the cache directory cannot be created", func() {
			mockEnv.EXPECT().GetOmsCacheDir().Return(workDir, nil)
			mockFileWriter.EXPECT().MkdirAll(workDir, os.FileMode(0755)).Return(errors.New("permission denied"))

			_, err := k0sManager.DownloadAirgapBundle("v1.31.14+k0s.0", "", k0s.DownloadOptions{})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to create cache directory"))
		})
	})

	Describe("DownloadAirgapBundle to a given path", func() {
		const version = "v1.36.3+k0s.2"

		var (
			bundleDir  string
			bundlePath string
		)

		BeforeEach(func() {
			k0sImpl.Goos = "linux"
			k0sImpl.Goarch = "amd64"

			bundleDir = filepath.Join(workDir, "bundles")
			bundlePath = filepath.Join(bundleDir, "bundle.tar")
		})

		It("downloads the bundle to the given path instead of the OMS cache", func() {
			assetName := "k0s-airgap-bundle-" + version + "-linux-amd64.tar"

			Expect(os.MkdirAll(workDir, 0755)).To(Succeed())
			realFile, err := os.Create(filepath.Join(workDir, "download"))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(util.CloseFileIgnoreError, realFile)

			mockFileWriter.EXPECT().MkdirAll(bundleDir, os.FileMode(0755)).Return(nil)
			mockFileWriter.EXPECT().Exists(bundlePath).Return(false)
			mockHTTP.EXPECT().Get("https://api.github.com/repos/k0sproject/k0s/releases/tags/"+version).
				Return(releaseJSON(assetName), nil)
			mockFileWriter.EXPECT().CreateTemp(bundleDir, "bundle.tar.*.partial").Return(bundlePath+".partial", nil)
			mockFileWriter.EXPECT().Create(bundlePath+".partial").Return(realFile, nil)
			mockHTTP.EXPECT().Download("https://github.com/k0sproject/k0s/releases/download/"+version+"/"+assetName, realFile, false).Return(nil)
			mockFileWriter.EXPECT().Chmod(bundlePath+".partial", os.FileMode(0644)).Return(nil)
			mockFileWriter.EXPECT().Rename(bundlePath+".partial", bundlePath).Return(nil)

			result, err := k0sManager.DownloadAirgapBundle(version, bundlePath, k0s.DownloadOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(result).To(Equal(k0s.DownloadResult{Path: bundlePath}))
		})

		It("reuses a bundle that already exists at the given path", func() {
			mockFileWriter.EXPECT().MkdirAll(bundleDir, os.FileMode(0755)).Return(nil)
			mockFileWriter.EXPECT().Exists(bundlePath).Return(true)

			result, err := k0sManager.DownloadAirgapBundle(version, bundlePath, k0s.DownloadOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(result).To(Equal(k0s.DownloadResult{Path: bundlePath, Cached: true}))
		})

		It("fails when the directory of the given path cannot be created", func() {
			mockFileWriter.EXPECT().MkdirAll(bundleDir, os.FileMode(0755)).Return(errors.New("permission denied"))

			_, err := k0sManager.DownloadAirgapBundle(version, bundlePath, k0s.DownloadOptions{})
			Expect(err).To(MatchError(ContainSubstring("failed to create directory for airgap bundle")))
		})
	})
})

// releaseJSON renders a GitHub release API response listing the given assets.
func releaseJSON(names ...string) []byte {
	type asset struct {
		Name string `json:"name"`
	}

	assets := make([]asset, 0, len(names))
	for _, name := range names {
		assets = append(assets, asset{Name: name})
	}

	data, err := json.Marshal(struct {
		Assets []asset `json:"assets"`
	}{Assets: assets})
	Expect(err).ToNot(HaveOccurred())

	return data
}
