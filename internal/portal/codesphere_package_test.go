// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal_test

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/codesphere-cloud/oms/internal/portal"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("EnsureCodespherePackage", func() {
	const (
		version  = "codesphere-v1.95.0"
		artifact = "installer-lite.tar.gz"
	)

	var (
		p       *portal.MockPortal
		workdir string
		build   portal.Build
	)

	BeforeEach(func() {
		p = portal.NewMockPortal(GinkgoT())
		workdir = filepath.Join(GinkgoT().TempDir(), "oms-workdir")
		build = portal.Build{Version: version, Hash: "abc123", Artifacts: []portal.Artifact{{Filename: artifact}}}
	})
	It("delegates an existing archive to the shared downloader and verifies only afterwards", func() {
		p.EXPECT().GetBuild(portal.CodesphereProduct, version, "").Return(build, nil)
		Expect(os.MkdirAll(workdir, 0755)).To(Succeed())
		cached := filepath.Join(workdir, build.BuildPackageFilename(artifact))

		const contents = "existing package"
		Expect(os.WriteFile(cached, []byte(contents), 0644)).To(Succeed())

		downloadFinished := false

		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, build, mock.Anything, len(contents), false).Run(func(_ context.Context, _ portal.Product, _ portal.Build, _ io.Writer, _ int, _ bool) {
			downloadFinished = true
		}).Return(nil).Once()
		p.EXPECT().VerifyBuildArtifactDownload(mock.Anything, build).Run(func(_ io.Reader, _ portal.Build) {
			Expect(downloadFinished).To(BeTrue())
		}).Return(nil).Once()
		result, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "", artifact, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(cached))
	})
	Context("with a completed cached archive and the HTTP downloader", func() {
		const complete = "package contents"

		var (
			cached           string
			downloadRequests int
			status           int
		)

		withChecksum := func() {
			sum := md5.Sum([]byte(complete))
			build.Artifacts[0].Md5Sum = hex.EncodeToString(sum[:])
		}

		// ensureCached writes contents as the cached archive and runs
		// EnsureCodespherePackage against a portal that answers the resumed
		// download with status.
		ensureCached := func(contents string) (string, error) {
			Expect(os.MkdirAll(workdir, 0755)).To(Succeed())
			cached = filepath.Join(workdir, build.BuildPackageFilename(artifact))
			Expect(os.WriteFile(cached, []byte(contents), 0600)).To(Succeed())

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()

				switch r.URL.Path {
				case "/health":
					w.Header().Set("X-Service-Name", "oms-portal")
					w.WriteHeader(http.StatusOK)
				case "/packages/codesphere":
					Expect(json.NewEncoder(w).Encode(portal.Builds{Builds: []portal.Build{build}})).To(Succeed())
				case "/packages/codesphere/download":
					downloadRequests++

					Expect(r.Header.Get("Range")).To(Equal(fmt.Sprintf("bytes=%d-", len(contents))))

					if status == http.StatusRequestedRangeNotSatisfiable {
						w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(complete)))
						http.Error(w, "range not satisfiable", status)

						return
					}

					w.WriteHeader(status)
				default:
					Fail("unexpected portal request: " + r.URL.Path)
				}
			}))
			DeferCleanup(server.Close)

			GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
			GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

			client := portal.NewPortalClient(context.Background())

			return portal.EnsureCodespherePackage(context.Background(), client, workdir, version, "", artifact, true)
		}

		expectCachedUnchanged := func(contents string) {
			Expect(downloadRequests).To(Equal(1))

			remaining, err := os.ReadFile(cached)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(remaining)).To(Equal(contents))
		}

		BeforeEach(func() {
			downloadRequests = 0
			status = http.StatusRequestedRangeNotSatisfiable
		})

		It("verifies the complete file after an empty 206 response", func() {
			withChecksum()

			status = http.StatusPartialContent

			result, err := ensureCached(complete)
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(cached))
			expectCachedUnchanged(complete)
		})

		It("verifies the complete file after a 416 response", func() {
			withChecksum()

			result, err := ensureCached(complete)
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(cached))
			expectCachedUnchanged(complete)
		})

		It("rejects a corrupt file after a 416 response", func() {
			withChecksum()

			result, err := ensureCached("corrupt contents")
			Expect(err).To(MatchError(ContainSubstring("invalid md5Sum")))
			Expect(result).To(BeEmpty())
			expectCachedUnchanged("corrupt contents")
		})

		It("accepts a file without a checksum whose size matches the 416 response", func() {
			result, err := ensureCached(complete)
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(cached))
			expectCachedUnchanged(complete)
		})

		It("rejects a file without a checksum whose size differs from the 416 response", func() {
			result, err := ensureCached("package")
			Expect(err).To(MatchError(ContainSubstring("but the artifact has %d bytes", len(complete))))
			Expect(result).To(BeEmpty())
			expectCachedUnchanged("package")
		})
	})

	It("downloads and verifies a missing package", func() {
		p.EXPECT().GetBuild(portal.CodesphereProduct, version, "").Return(build, nil).Once()
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, build, mock.Anything, 0, true).Run(func(_ context.Context, _ portal.Product, _ portal.Build, out io.Writer, _ int, _ bool) {
			_, err := out.Write([]byte("package contents"))
			Expect(err).NotTo(HaveOccurred())
		}).Return(nil)
		p.EXPECT().VerifyBuildArtifactDownload(mock.Anything, build).Return(nil).Once()
		result, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "", artifact, true)
		Expect(err).NotTo(HaveOccurred())
		contents, err := os.ReadFile(result)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(contents)).To(Equal("package contents"))
	})
	It("resumes an interrupted download from its existing byte offset", func() {
		const prefix = "partial "

		p.EXPECT().GetBuild(portal.CodesphereProduct, version, "").Return(build, nil).Twice()
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, build, mock.Anything, 0, false).Run(func(_ context.Context, _ portal.Product, _ portal.Build, out io.Writer, _ int, _ bool) {
			_, err := out.Write([]byte(prefix))
			Expect(err).NotTo(HaveOccurred())
		}).Return(fmt.Errorf("interrupted")).Once()
		_, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "", artifact, false)
		Expect(err).To(MatchError(ContainSubstring("interrupted")))
		interrupted, err := os.ReadFile(filepath.Join(workdir, build.BuildPackageFilename(artifact)))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(interrupted)).To(Equal(prefix))

		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, build, mock.Anything, len(prefix), false).Run(func(_ context.Context, _ portal.Product, _ portal.Build, out io.Writer, _ int, _ bool) {
			_, err := out.Write([]byte("contents"))
			Expect(err).NotTo(HaveOccurred())
		}).Return(nil).Once()
		p.EXPECT().VerifyBuildArtifactDownload(mock.Anything, build).Run(func(in io.Reader, _ portal.Build) {
			contents, err := io.ReadAll(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(contents)).To(Equal("partial contents"))
		}).Return(nil).Once()
		result, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "", artifact, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(filepath.Join(workdir, build.BuildPackageFilename(artifact))))
	})

	It("returns no usable package when verification fails", func() {
		p.EXPECT().GetBuild(portal.CodesphereProduct, version, "").Return(build, nil)
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, build, mock.Anything, 0, false).Return(nil)
		p.EXPECT().VerifyBuildArtifactDownload(mock.Anything, build).Return(fmt.Errorf("checksum mismatch"))
		result, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "", artifact, false)
		Expect(err).To(MatchError(ContainSubstring("checksum mismatch")))
		Expect(result).To(BeEmpty())
	})
	It("propagates lookup errors without creating a cached package", func() {
		p.EXPECT().GetBuild(portal.CodesphereProduct, version, "abc").Return(portal.Build{}, fmt.Errorf("unavailable"))
		_, err := portal.EnsureCodespherePackage(context.Background(), p, workdir, version, "abc", artifact, false)
		Expect(err).To(MatchError(ContainSubstring("unavailable")))
		Expect(workdir).NotTo(BeADirectory())
	})
})
