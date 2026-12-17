// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal_test

import (
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/codesphere-cloud/oms/internal/portal"
	intutil "github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("DownloadAndVerifyBuild", func() {
	const artifact = "installer-lite.tar.gz"

	var (
		ctx         context.Context
		p           *portal.MockPortal
		sleeper     *portal.MockSleeper
		build       portal.Build
		destination string
		opts        portal.DownloadOptions
	)

	BeforeEach(func() {
		ctx = context.Background()
		p = portal.NewMockPortal(GinkgoT())
		sleeper = portal.NewMockSleeper(GinkgoT())
		build = portal.Build{Version: "master", Hash: "a20b4045e7", Artifacts: []portal.Artifact{{Filename: artifact}}}
		destination = filepath.Join(GinkgoT().TempDir(), artifact)
		opts = portal.DownloadOptions{Resume: true, Quiet: true, Sleeper: sleeper}
	})

	download := func() error {
		return portal.DownloadAndVerifyBuild(ctx, p, intutil.NewFilesystemWriter(), portal.CodesphereProduct, build, artifact, destination, opts)
	}

	writeAndFail := func(contents string, err error) func(context.Context, portal.Product, portal.Build, io.Writer, int, bool) error {
		return func(_ context.Context, _ portal.Product, _ portal.Build, out io.Writer, _ int, _ bool) error {
			_, writeErr := out.Write([]byte(contents))
			Expect(writeErr).NotTo(HaveOccurred())

			return err
		}
	}

	expectVerifiedContents := func(expected string) {
		p.EXPECT().VerifyBuildArtifactDownload(mock.Anything, mock.Anything).RunAndReturn(func(in io.Reader, _ portal.Build) error {
			contents, err := io.ReadAll(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(contents)).To(Equal(expected))

			return nil
		}).Once()
	}

	It("resumes from the written bytes after the connection is reset", func() {
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			RunAndReturn(writeAndFail("partial ", fmt.Errorf("failed to copy response body to file: %w", syscall.ECONNRESET))).Once()
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, len("partial "), true).
			RunAndReturn(writeAndFail("contents", nil)).Once()
		expectVerifiedContents("partial contents")

		Expect(download()).To(Succeed())
	})

	It("gives up with exponential backoff after five retries without progress", func() {
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(io.ErrUnexpectedEOF).Times(6)
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		sleeper.EXPECT().Sleep(ctx, 4*time.Second).Return(nil).Once()
		sleeper.EXPECT().Sleep(ctx, 8*time.Second).Return(nil).Once()
		sleeper.EXPECT().Sleep(ctx, 16*time.Second).Return(nil).Once()
		sleeper.EXPECT().Sleep(ctx, 30*time.Second).Return(nil).Once()

		err := download()
		Expect(err).To(MatchError(io.ErrUnexpectedEOF))
	})

	It("keeps retrying while every interrupted attempt makes progress", func() {
		attempts := 0

		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, mock.Anything, true).
			RunAndReturn(func(_ context.Context, _ portal.Product, _ portal.Build, out io.Writer, startByte int, _ bool) error {
				Expect(startByte).To(Equal(attempts))

				attempts++
				if attempts == 8 {
					return nil
				}

				_, err := out.Write([]byte("x"))
				Expect(err).NotTo(HaveOccurred())

				return io.ErrUnexpectedEOF
			}).Times(8)
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Times(7)
		expectVerifiedContents("xxxxxxx")

		Expect(download()).To(Succeed())
	})

	It("does not retry when the command is cancelled", func() {
		cancelCtx, cancel := context.WithCancel(ctx)
		ctx = cancelCtx

		cancel()

		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("request failed: %w", context.Canceled)).Once()

		Expect(download()).To(MatchError(context.Canceled))
	})

	It("does not retry errors that are not transient", func() {
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("failed to get API Key: OMS_PORTAL_API_KEY not set")).Once()

		Expect(download()).To(MatchError(ContainSubstring("OMS_PORTAL_API_KEY not set")))
	})

	It("retries when the portal refuses connections while it restarts", func() {
		refused := &url.Error{Op: "Get", URL: "https://oms-portal", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("GET request to download build failed: %w", refused)).Once()
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			RunAndReturn(writeAndFail("contents", nil)).Once()
		expectVerifiedContents("contents")

		Expect(download()).To(Succeed())
	})

	It("does not retry when the portal host does not exist", func() {
		unknownHost := &url.Error{Op: "Get", URL: "https://oms-portal.invalid", Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "oms-portal.invalid", IsNotFound: true}}}
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("GET request to download build failed: %w", unknownHost)).Once()

		Expect(download()).To(MatchError(ContainSubstring("no such host")))
	})

	It("retries a dial timeout while the command context is still active", func() {
		// net reports dial timeouts as errors that match context.DeadlineExceeded.
		dialTimeout := &url.Error{Op: "Get", URL: "https://oms-portal", Err: &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}}
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("GET request to download build failed: %w", dialTimeout)).Once()
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			RunAndReturn(writeAndFail("contents", nil)).Once()
		expectVerifiedContents("contents")

		Expect(download()).To(Succeed())
	})

	It("does not retry when the command deadline has expired", func() {
		expiredCtx, cancel := context.WithDeadline(ctx, time.Unix(0, 0))
		DeferCleanup(cancel)

		ctx = expiredCtx

		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("request failed: %w", context.DeadlineExceeded)).Once()

		Expect(download()).To(MatchError(context.DeadlineExceeded))
	})

	It("does not retry a connection that the local system denies", func() {
		denied := &url.Error{Op: "Get", URL: "https://oms-portal", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EACCES)}}
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(fmt.Errorf("GET request to download build failed: %w", denied)).Once()

		Expect(download()).To(MatchError(syscall.EACCES))
	})

	It("stops retrying when the wait is interrupted", func() {
		p.EXPECT().DownloadBuildArtifact(mock.Anything, portal.CodesphereProduct, mock.Anything, mock.Anything, 0, true).
			Return(io.ErrUnexpectedEOF).Once()
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(context.Canceled).Once()

		err := download()
		Expect(err).To(MatchError(context.Canceled))
		Expect(err).To(MatchError(ContainSubstring("download retry aborted")))
	})

	Context("with the OMS-Portal client", func() {
		const complete = "complete package contents"

		var (
			client   *portal.Client
			requests []string
			respond  func(w http.ResponseWriter, r *http.Request, attempt int)
		)

		BeforeEach(func() {
			sum := md5.Sum([]byte(complete))
			build.Artifacts[0].Md5Sum = hex.EncodeToString(sum[:])
			requests = nil

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()

				switch r.URL.Path {
				case "/health":
					w.Header().Set("X-Service-Name", "oms-portal")
					w.WriteHeader(http.StatusOK)
				case "/packages/codesphere/download":
					requests = append(requests, r.Header.Get("Range"))
					respond(w, r, len(requests))
				default:
					Fail("unexpected portal request: " + r.URL.Path)
				}
			}))
			DeferCleanup(server.Close)

			GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
			GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

			client = portal.NewPortalClient(ctx)
		})

		downloadFromPortal := func() error {
			return portal.DownloadAndVerifyBuild(ctx, client, intutil.NewFilesystemWriter(), portal.CodesphereProduct, build, artifact, destination, opts)
		}

		// cutConnection announces the complete artifact but sends only its first n
		// bytes, like a portal pod that is terminated during the download.
		cutConnection := func(w http.ResponseWriter, n int) {
			w.Header().Set("Content-Length", strconv.Itoa(len(complete)))
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte(complete[:n]))
			Expect(err).NotTo(HaveOccurred())
		}

		expectDownloaded := func() {
			contents, err := os.ReadFile(destination)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(contents)).To(Equal(complete))
		}

		It("resumes a fresh download with a range request after the portal cuts the connection", func() {
			opts.Resume = false
			respond = func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					cutConnection(w, 8)
					return
				}

				w.WriteHeader(http.StatusPartialContent)
				_, err := w.Write([]byte(complete[8:]))
				Expect(err).NotTo(HaveOccurred())
			}

			sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()

			Expect(downloadFromPortal()).To(Succeed())
			Expect(requests).To(Equal([]string{"", "bytes=8-"}))
			expectDownloaded()
		})

		It("skips the bytes already written when the portal ignores the range request", func() {
			respond = func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					cutConnection(w, 8)
					return
				}

				_, err := w.Write([]byte(complete))
				Expect(err).NotTo(HaveOccurred())
			}

			sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()

			Expect(downloadFromPortal()).To(Succeed())
			Expect(requests).To(Equal([]string{"", "bytes=8-"}))
			expectDownloaded()
		})

		It("retries while the portal answers with a server error", func() {
			respond = func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					http.Error(w, "no healthy upstream", http.StatusServiceUnavailable)
					return
				}

				_, err := w.Write([]byte(complete))
				Expect(err).NotTo(HaveOccurred())
			}

			sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()

			Expect(downloadFromPortal()).To(Succeed())
			Expect(requests).To(HaveLen(2))
			expectDownloaded()
		})

		It("does not retry when writing the destination fails", func() {
			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				_, err := w.Write([]byte(complete))
				Expect(err).NotTo(HaveOccurred())
			}

			// A file opened read-only fails every write with EBADF, a syscall
			// error that also implements net.Error, like ENOSPC on a full disk.
			Expect(os.WriteFile(destination, nil, 0o600)).To(Succeed())
			readOnly, err := os.Open(destination)
			Expect(err).NotTo(HaveOccurred())

			fileIO := intutil.NewMockFileIO(GinkgoT())
			fileIO.EXPECT().OpenAppend(destination).Return(readOnly, nil).Once()

			err = portal.DownloadAndVerifyBuild(ctx, client, fileIO, portal.CodesphereProduct, build, artifact, destination, opts)
			Expect(err).To(MatchError(syscall.EBADF))
			Expect(err).To(MatchError(ContainSubstring("failed to write download destination")))
			Expect(requests).To(HaveLen(1))
		})

		It("accepts a complete file without a checksum when the portal reports its size", func() {
			build.Artifacts[0].Md5Sum = ""

			Expect(os.WriteFile(destination, []byte(complete), 0o600)).To(Succeed())

			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(complete)))
				http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			}

			Expect(downloadFromPortal()).To(Succeed())
			Expect(requests).To(Equal([]string{fmt.Sprintf("bytes=%d-", len(complete))}))
			expectDownloaded()
		})

		It("rejects a file without a checksum whose size differs from the artifact", func() {
			build.Artifacts[0].Md5Sum = ""

			Expect(os.WriteFile(destination, []byte(complete+" stale"), 0o600)).To(Succeed())

			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(complete)))
				http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			}

			err := downloadFromPortal()
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf("has %d bytes, but the artifact has %d bytes", len(complete)+len(" stale"), len(complete)))))
			Expect(requests).To(HaveLen(1))
		})

		It("explains that a file without a checksum may be complete when the portal reports no size", func() {
			build.Artifacts[0].Md5Sum = ""

			Expect(os.WriteFile(destination, []byte(complete), 0o600)).To(Succeed())

			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			}

			err := downloadFromPortal()
			Expect(err).To(MatchError(ContainSubstring("may already be complete")))
			Expect(requests).To(HaveLen(1))
		})

		It("does not retry when the portal ignores the range request and the local file is larger than the artifact", func() {
			Expect(os.WriteFile(destination, []byte(complete+" stale"), 0o600)).To(Succeed())

			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				_, err := w.Write([]byte(complete))
				Expect(err).NotTo(HaveOccurred())
			}

			err := downloadFromPortal()
			Expect(err).To(MatchError(ContainSubstring("local file is larger than the artifact")))
			Expect(errors.Is(err, io.EOF)).To(BeFalse())
			Expect(requests).To(HaveLen(1))
		})

		It("does not retry client errors of the portal", func() {
			respond = func(w http.ResponseWriter, _ *http.Request, _ int) {
				http.Error(w, "package not found", http.StatusNotFound)
			}

			err := downloadFromPortal()
			Expect(err).To(MatchError(ContainSubstring("OMS-Portal returned status 404: package not found")))
			Expect(requests).To(HaveLen(1))
		})
	})
})

var _ = Describe("DownloadAndVerifyBuild over HTTP/2", func() {
	It("resumes after the portal's ingress resets the stream", func() {
		const complete = "complete package contents"

		var (
			requests []string
			protos   []int
		)

		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Header.Get("Range"))
			protos = append(protos, r.ProtoMajor)

			if len(requests) == 1 {
				w.Header().Set("Content-Length", strconv.Itoa(len(complete)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(complete[:8]))
				w.(http.Flusher).Flush()
				// Aborting the handler makes the HTTP/2 server reset the stream
				// with INTERNAL_ERROR, like an ingress whose upstream pod died.
				panic(http.ErrAbortHandler)
			}

			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte(complete[8:]))
		}))
		server.EnableHTTP2 = true
		server.StartTLS()
		DeferCleanup(server.Close)

		GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

		ctx := context.Background()
		client := portal.NewPortalClient(ctx)
		client.HTTPClient = server.Client()
		sum := md5.Sum([]byte(complete))
		build := portal.Build{Version: "master", Hash: "a20b4045e7", Artifacts: []portal.Artifact{{Filename: "installer.tar.gz", Md5Sum: hex.EncodeToString(sum[:])}}}
		destination := filepath.Join(GinkgoT().TempDir(), "installer.tar.gz")
		sleeper := portal.NewMockSleeper(GinkgoT())
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		opts := portal.DownloadOptions{Quiet: true, Sleeper: sleeper}

		err := portal.DownloadAndVerifyBuild(ctx, client, intutil.NewFilesystemWriter(), portal.CodesphereProduct, build, "installer.tar.gz", destination, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(protos).To(Equal([]int{2, 2}))
		Expect(requests).To(Equal([]string{"", "bytes=8-"}))

		contents, err := os.ReadFile(destination)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(contents)).To(Equal(complete))
	})
})

var _ = Describe("DownloadAndVerifyBuild over HTTP/2 before the response", func() {
	It("retries after the portal's ingress resets the stream before sending headers", func() {
		const complete = "complete package contents"

		requests := 0
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			if requests == 1 {
				// Aborting before the headers resets the stream with INTERNAL_ERROR,
				// which net/http returns from Do instead of retrying it itself.
				panic(http.ErrAbortHandler)
			}

			_, _ = w.Write([]byte(complete))
		}))
		server.EnableHTTP2 = true
		server.StartTLS()
		DeferCleanup(server.Close)

		GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

		ctx := context.Background()
		client := portal.NewPortalClient(ctx)
		client.HTTPClient = server.Client()
		build := portal.Build{Version: "master", Hash: "a20b4045e7", Artifacts: []portal.Artifact{{Filename: "installer.tar.gz"}}}
		destination := filepath.Join(GinkgoT().TempDir(), "installer.tar.gz")
		sleeper := portal.NewMockSleeper(GinkgoT())
		sleeper.EXPECT().Sleep(ctx, 2*time.Second).Return(nil).Once()
		opts := portal.DownloadOptions{Quiet: true, Sleeper: sleeper}

		err := portal.DownloadAndVerifyBuild(ctx, client, intutil.NewFilesystemWriter(), portal.CodesphereProduct, build, "installer.tar.gz", destination, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(requests).To(Equal(2))

		contents, err := os.ReadFile(destination)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(contents)).To(Equal(complete))
	})
})

var _ = Describe("DownloadAndVerifyBuild with an untrusted portal certificate", func() {
	It("does not retry the download", func() {
		requests := 0
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests++

			w.WriteHeader(http.StatusOK)
		}))
		DeferCleanup(server.Close)
		// Silence the server's log line about the rejected handshake.
		server.Config.ErrorLog = nil

		GinkgoT().Setenv("OMS_PORTAL_API", server.URL)
		GinkgoT().Setenv("OMS_PORTAL_API_KEY", "test-key")

		ctx := context.Background()
		client := portal.NewPortalClient(ctx)
		client.HTTPClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
		build := portal.Build{Version: "master", Hash: "a20b4045e7", Artifacts: []portal.Artifact{{Filename: "installer.tar.gz"}}}
		destination := filepath.Join(GinkgoT().TempDir(), "installer.tar.gz")
		opts := portal.DownloadOptions{Quiet: true, Sleeper: portal.NewMockSleeper(GinkgoT())}

		err := portal.DownloadAndVerifyBuild(ctx, client, intutil.NewFilesystemWriter(), portal.CodesphereProduct, build, "installer.tar.gz", destination, opts)

		var certErr *tls.CertificateVerificationError
		Expect(errors.As(err, &certErr)).To(BeTrue(), "expected a certificate error, got %v", err)
		Expect(requests).To(BeZero())
	})
})

var _ = Describe("ContextSleeper", func() {
	It("returns the context error when the context is done", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		Expect(portal.ContextSleeper{}.Sleep(ctx, time.Hour)).To(MatchError(context.Canceled))
	})

	It("returns without error after the duration", func() {
		Expect(portal.ContextSleeper{}.Sleep(context.Background(), 0)).To(Succeed())
	})
})
