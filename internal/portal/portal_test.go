// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codesphere-cloud/oms/internal/env"
	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/stretchr/testify/mock"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type FakeWriter struct {
	bytes.Buffer
}

var _ io.Writer = (*FakeWriter)(nil)

func NewFakeWriter() *FakeWriter {
	return &FakeWriter{}
}

var _ = Describe("Client", func() {
	var (
		client         portal.Client
		mockEnv        *env.MockEnv
		mockHTTPClient *portal.MockHTTPClient
		apiURL         string
		getURL         url.URL
		headers        http.Header
		product        portal.Product
		apiKey         string
		apiKeyErr      error
	)

	BeforeEach(func() {
		apiKey = "fake-api-key"
		apiKeyErr = nil

		product = portal.CodesphereProduct
		mockEnv = env.NewMockEnv(GinkgoT())
		mockHTTPClient = portal.NewMockHTTPClient(GinkgoT())

		client = portal.Client{
			Env:        mockEnv,
			HTTPClient: mockHTTPClient,
		}
		apiURL = "fake-portal.com"
	})

	AfterEach(func() {
		mockEnv.AssertExpectations(GinkgoT())
		mockHTTPClient.AssertExpectations(GinkgoT())
	})

	Describe("AuthorizedHTTPRequest", func() {
		JustBeforeEach(func() {
			mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
		})

		Context("HTTP Request has Status: OK", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(_ *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
						}, nil
					})
			})

			It("returns a response and no error", func() {
				testRequest, err := http.NewRequest("GET", "fake", nil)
				Expect(err).ToNot(HaveOccurred())

				resp, err := client.AuthorizedHTTPRequest(testRequest)
				Expect(err).ToNot(HaveOccurred())
				Expect(resp.StatusCode).To(Equal(http.StatusOK))
			})
		})

		Context("HTTP Request has Status: Unauthorized", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(_ *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusUnauthorized,
						}, nil
					})
			})

			It("returns no response and an unauthorized error", func() {
				testRequest, err := http.NewRequest("GET", "fake", nil)
				Expect(err).ToNot(HaveOccurred())

				resp, err := client.AuthorizedHTTPRequest(testRequest)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("unauthorized: invalid API key"))
				Expect(resp).To(BeNil())
			})
		})

		Context("HTTP Request has Non-OK Status", func() {
			BeforeEach(func() {
				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
			})

			Context("OMS-Portal Health Check is OK", func() {
				It("returns no response and an error containing the response body", func() {
					mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
						func(req *http.Request) (*http.Response, error) {
							if strings.Contains(req.URL.Path, "health") {
								headers := http.Header{}
								headers.Add("X-Service-Name", "oms-portal")

								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     headers,
								}, nil
							}

							return &http.Response{
								StatusCode: http.StatusNotFound,
								Body:       io.NopCloser(strings.NewReader("owner must be a valid email address")),
							}, nil
						})

					testRequest, err := http.NewRequest("GET", "fake", nil)
					Expect(err).ToNot(HaveOccurred())

					resp, err := client.AuthorizedHTTPRequest(testRequest)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("OMS-Portal returned status 404"))
					Expect(err.Error()).To(ContainSubstring("owner must be a valid email address"))
					Expect(resp).To(BeNil())
				})
			})

			Context("OMS-Portal Health Check is not OK", func() {
				It("still returns the response body from the original request", func() {
					mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
						func(_ *http.Request) (*http.Response, error) {
							return &http.Response{
								StatusCode: http.StatusNotFound,
								Body:       io.NopCloser(strings.NewReader("owner must be a valid email address")),
							}, nil
						})

					testRequest, err := http.NewRequest("GET", "fake", nil)
					Expect(err).ToNot(HaveOccurred())

					resp, err := client.AuthorizedHTTPRequest(testRequest)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("OMS-Portal returned status 404"))
					Expect(err.Error()).To(ContainSubstring("owner must be a valid email address"))
					Expect(resp).To(BeNil())
				})
			})
		})
	})

	Describe("GetBody", func() {
		JustBeforeEach(func() {
			mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
			mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
		})

		Context("when path starts with a /", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(req *http.Request) (*http.Response, error) {
						getURL = *req.URL

						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(bytes.NewReader([]byte{})),
						}, nil
					})
			})

			It("executes a request against the right URL", func() {
				_, _, err := client.GetBody("/api/fake")
				Expect(err).NotTo(HaveOccurred())
				Expect(getURL.String()).To(Equal("fake-portal.com/api/fake"))
			})
		})

		Context("when path does not start with a /", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(req *http.Request) (*http.Response, error) {
						getURL = *req.URL

						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(bytes.NewReader([]byte{})),
						}, nil
					})
			})

			It("executes a request against the right URL", func() {
				_, _, err := client.GetBody("api/fake")
				Expect(err).NotTo(HaveOccurred())
				Expect(getURL.String()).To(Equal("fake-portal.com/api/fake"))
			})
		})

		Context("when OMS_PORTAL_API_KEY is unset", func() {
			BeforeEach(func() {
				apiKey = ""
				apiKeyErr = errors.New("fake-error")
			})

			It("returns an error", func() {
				_, _, err := client.GetBody("/api/fake")
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("fake-error"))
			})
		})
	})

	Describe("ListCodespherePackages", func() {
		Context("when the request succeeds", func() {
			BeforeEach(func() {
				firstBuild, _ := time.Parse("2006-01-02", "2025-04-02")
				lastBuild, _ := time.Parse("2006-01-02", "2025-05-01")

				response := portal.Builds{
					Builds: []portal.Build{
						{Hash: "lastBuild", Date: lastBuild},
						{Hash: "firstBuild", Date: firstBuild},
					},
				}
				responseBody, _ := json.Marshal(response)

				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(req *http.Request) (*http.Response, error) {
						getURL = *req.URL

						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(bytes.NewReader(responseBody)),
						}, nil
					})

				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
				mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
			})

			It("returns the builds", func() {
				packages, err := client.ListBuilds(portal.CodesphereProduct, portal.SortSemver)
				Expect(err).NotTo(HaveOccurred())
				Expect(packages.Builds).To(HaveLen(2))
				Expect(getURL.String()).To(Equal("fake-portal.com/packages/codesphere?sort=semver"))
			})

			It("appends sort query parameter when provided", func() {
				packages, err := client.ListBuilds(portal.CodesphereProduct, portal.SortDate)
				Expect(err).NotTo(HaveOccurred())
				Expect(packages.Builds).To(HaveLen(2))
				Expect(getURL.String()).To(Equal("fake-portal.com/packages/codesphere?sort=date"))
			})
		})
	})

	Describe("DownloadBuildArtifact", func() {
		var (
			build  portal.Build
			reqCtx context.Context
		)

		BeforeEach(func() {
			buildDate, _ := time.Parse("2006-01-02", "2025-05-01")
			build = portal.Build{Date: buildDate}

			mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
				func(req *http.Request) (*http.Response, error) {
					getURL = *req.URL
					headers = req.Header
					reqCtx = req.Context()

					status := http.StatusOK
					if req.Header.Get("Range") != "" {
						status = http.StatusPartialContent
					}

					return &http.Response{
						StatusCode: status,
						Body:       io.NopCloser(bytes.NewReader([]byte("fake-file-contents"))),
					}, nil
				})

			mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
			mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
		})

		It("downloads the build", func() {
			fakeWriter := NewFakeWriter()
			err := client.DownloadBuildArtifact(context.Background(), product, build, fakeWriter, 0, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(fakeWriter.String()).To(Equal("fake-file-contents"))
			Expect(getURL.String()).To(Equal("fake-portal.com/packages/codesphere/download"))
		})

		It("resumes the build", func() {
			fakeWriter := NewFakeWriter()
			err := client.DownloadBuildArtifact(context.Background(), product, build, fakeWriter, 42, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(headers.Get("Range")).To(Equal("bytes=42-"))
		})

		It("binds the request to the caller's context so cancellation aborts the download", func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := client.DownloadBuildArtifact(ctx, product, build, NewFakeWriter(), 0, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(reqCtx.Err()).NotTo(HaveOccurred())

			cancel()
			Expect(reqCtx.Err()).To(MatchError(context.Canceled))
		})
	})

	Describe("VerifyBuildArtifactDownload", func() {
		var (
			testfilePath   string
			testfile       *os.File
			testfileMd5Sum string
		)

		BeforeEach(func() {
			var err error

			tempDir := GinkgoT().TempDir()
			testfilePath = filepath.Join(tempDir, "VerifyBuildArtifactDownload-installer.tar.gz")
			testfile, err = os.Create(testfilePath)
			Expect(err).ToNot(HaveOccurred())

			hash := md5.New()
			_, err = io.Copy(hash, testfile)
			Expect(err).ToNot(HaveOccurred())

			testfileMd5Sum = hex.EncodeToString(hash.Sum(nil))
		})

		It("verifies the build successfully", func() {
			build := portal.Build{
				Artifacts: []portal.Artifact{
					{
						Filename: "installer.tar.gz",
						Md5Sum:   testfileMd5Sum,
					},
				},
			}

			err := client.VerifyBuildArtifactDownload(testfile, build)
			Expect(err).ToNot(HaveOccurred())
		})

		It("failed verification on wrong checksum", func() {
			build := portal.Build{
				Artifacts: []portal.Artifact{
					{
						Filename: "bad-installer.tar.gz",
						Md5Sum:   "anotherchecksum",
					},
				},
			}

			err := client.VerifyBuildArtifactDownload(testfile, build)
			Expect(err).To(HaveOccurred())

			expectedErr := fmt.Sprintf("invalid md5Sum: expected anotherchecksum, but got %s", testfileMd5Sum)
			Expect(err.Error()).To(ContainSubstring(expectedErr))
		})

		It("skipped verification on empty checksum", func() {
			build := portal.Build{
				Artifacts: []portal.Artifact{
					{
						Filename: "installer.tar.gz",
						Md5Sum:   "",
					},
				},
			}

			err := client.VerifyBuildArtifactDownload(testfile, build)
			Expect(err).ToNot(HaveOccurred())
		})

		It("failed verification if file is closed", func() {
			build := portal.Build{
				Artifacts: []portal.Artifact{
					{
						Filename: "installer.tar.gz",
						Md5Sum:   testfileMd5Sum,
					},
				},
			}

			log.Printf("%s", testfile.Name())

			// Close the file before using it for verification
			err := testfile.Close()
			Expect(err).ToNot(HaveOccurred())

			err = client.VerifyBuildArtifactDownload(testfile, build)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("failed to compute checksum"))
		})
	})

	Describe("GetLatestOmsBuild", func() {
		BeforeEach(func() {
			mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
			mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
		})

		Context("when builds are available", func() {
			BeforeEach(func() {
				firstBuild, _ := time.Parse("2006-01-02", "2025-04-02")
				lastBuild, _ := time.Parse("2006-01-02", "2025-05-01")

				response := portal.Builds{
					Builds: []portal.Build{
						{Hash: "firstBuild", Date: firstBuild, Version: "1.42.0"},
						{Hash: "lastBuild", Date: lastBuild, Version: "1.42.1"},
					},
				}
				responseBody, _ := json.Marshal(response)

				mockHTTPClient.EXPECT().Do(mock.Anything).RunAndReturn(
					func(req *http.Request) (*http.Response, error) {
						getURL = *req.URL

						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(bytes.NewReader(responseBody)),
						}, nil
					})
			})

			It("returns the latest build", func() {
				lastBuild, _ := time.Parse("2006-01-02", "2025-05-01")
				build, err := client.GetBuild(portal.OmsProduct, "", "")
				Expect(err).NotTo(HaveOccurred())
				Expect(build.Hash).To(Equal("lastBuild"))
				Expect(build.Date).To(Equal(lastBuild))
				Expect(build.Version).To(Equal("1.42.1"))
			})

			It("returns the build matching version", func() {
				lastBuild, _ := time.Parse("2006-01-02", "2025-05-01")
				build, err := client.GetBuild(portal.OmsProduct, "1.42.1", "")
				Expect(err).NotTo(HaveOccurred())
				Expect(build.Hash).To(Equal("lastBuild"))
				Expect(build.Date).To(Equal(lastBuild))
				Expect(build.Version).To(Equal("1.42.1"))
			})

			DescribeTable("rejects hashes that do not contain the stored hash as a prefix", func(hash string) {
				_, err := client.GetBuild(portal.OmsProduct, "1.42.1", hash)
				Expect(err).To(MatchError(ContainSubstring("not found")))
			},
				Entry("prefix", "last"),
				Entry("different hash", "otherBuild"),
			)

			It("accepts a full hash when the portal stores an abbreviated hash", func() {
				build, err := client.GetBuild(portal.OmsProduct, "1.42.1", "lastBuildExtra")
				Expect(err).NotTo(HaveOccurred())
				Expect(build.Hash).To(Equal("lastBuild"))
			})

			It("returns the build matching version and hash", func() {
				lastBuild, _ := time.Parse("2006-01-02", "2025-05-01")
				build, err := client.GetBuild(portal.OmsProduct, "1.42.1", "lastBuild")
				Expect(err).NotTo(HaveOccurred())
				Expect(build.Hash).To(Equal("lastBuild"))
				Expect(build.Date).To(Equal(lastBuild))
				Expect(build.Version).To(Equal("1.42.1"))
			})
		})

		Context("when no builds are returned", func() {
			BeforeEach(func() {
				response := portal.Builds{Builds: []portal.Build{}}
				responseBody, _ := json.Marshal(response)

				mockHTTPClient.EXPECT().Do(mock.Anything).Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}, nil)
			})

			It("returns an error", func() {
				_, err := client.GetBuild(portal.OmsProduct, "", "")
				Expect(err).To(MatchError("no builds returned"))
			})
		})
	})

	It("registers an installation key under the authenticated owner with the external role", func() {
		mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
		mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, nil)
		mockHTTPClient.EXPECT().Do(mock.Anything).Run(func(req *http.Request) {
			Expect(req.Method).To(Equal(http.MethodPost))
			Expect(req.URL.String()).To(Equal(apiURL + "/key/register"))
			Expect(req.Header.Get("X-API-Key")).To(Equal(apiKey))

			var body map[string]any
			Expect(json.NewDecoder(req.Body).Decode(&body)).To(Succeed())
			Expect(body).To(HaveKeyWithValue("name", "Codesphere installation: platform.example.net"))
			Expect(body).To(HaveKeyWithValue("role", "Ext"))
			Expect(body).NotTo(HaveKey("owner"))
			Expect(body).To(HaveKeyWithValue("expiresAt", "0001-01-01T00:00:00Z"))
		}).Return(&http.Response{
			StatusCode: http.StatusCreated,
			Body:       io.NopCloser(strings.NewReader(`{"keyId":"installation-key","apiKey":"test-credential"}`)),
		}, nil)

		key, err := client.RegisterInstallationAPIKey("Codesphere installation: platform.example.net")
		Expect(err).NotTo(HaveOccurred())
		Expect(key.KeyID).To(Equal("installation-key"))
		Expect(key.APIKey).To(Equal("test-credential"))
	})

	Describe("RegisterAPIKey", func() {
		var (
			owner, organization, role string
			expiresAt                 time.Time
			responseBody              []byte
		)

		BeforeEach(func() {
			owner = "test-owner"
			organization = "test-org"
			role = "admin"
			expiresAt, _ = time.Parse("2006-01-02", "2026-01-01")

			responseKey := portal.APIKey{
				KeyID:        "key-123",
				Owner:        owner,
				Organization: organization,
				Role:         role,
				ExpiresAt:    expiresAt,
				APIKey:       "secret-key-data",
			}
			responseBody, _ = json.Marshal(responseKey)

			mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
			mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
		})

		Context("when registration succeeds", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).Run(func(req *http.Request) {
					Expect(req.Method).To(Equal(http.MethodPost))
					Expect(req.URL.String()).To(Equal(apiURL + "/key/register"))
					// Decode using the portal's camelCase API contract so an ignored
					// expiration cannot silently fall back to the one-year default.
					var input struct {
						Owner        string    `json:"owner"`
						Organization string    `json:"organization"`
						Role         string    `json:"role"`
						ExpiresAt    time.Time `json:"expiresAt"`
					}

					decoder := json.NewDecoder(req.Body)
					decoder.DisallowUnknownFields()
					Expect(decoder.Decode(&input)).To(Succeed())
					Expect(input.Owner).To(Equal(owner))
					Expect(input.Organization).To(Equal(organization))
					Expect(input.Role).To(Equal(role))
					Expect(input.ExpiresAt).To(Equal(expiresAt))
				}).Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}, nil)
			})

			It("returns the new API key", func() {
				key, err := client.RegisterAPIKey(owner, organization, role, expiresAt)
				Expect(err).NotTo(HaveOccurred())
				Expect(key.KeyID).To(Equal("key-123"))
				Expect(key.APIKey).To(Equal("secret-key-data"))
			})

			It("preserves a two-day expiration in the registration request", func() {
				expiresAt = time.Date(2026, 10, 18, 15, 12, 46, 273866000, time.UTC).Add(48 * time.Hour)
				_, err := client.RegisterAPIKey(owner, organization, role, expiresAt)
				Expect(err).NotTo(HaveOccurred())
			})

			It("passes zero expiration for the portal's default validity", func() {
				expiresAt = time.Time{}
				_, err := client.RegisterAPIKey(owner, organization, role, expiresAt)
				Expect(err).NotTo(HaveOccurred())
			})
		})
	})

	Describe("RevokeAPIKey", func() {
		Context("when revocation succeeds", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).Run(func(req *http.Request) {
					// Decode into a map: struct decoding is case-insensitive and would hide a keyID tag.
					var input map[string]any
					Expect(json.NewDecoder(req.Body).Decode(&input)).To(Succeed())
					Expect(input).To(HaveKeyWithValue("keyId", "key-to-revoke"))
				}).Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader([]byte("{}"))),
				}, nil)

				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
				mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
			})

			It("sends the key ID in the portal's camelCase contract", func() {
				err := client.RevokeAPIKey("key-to-revoke")
				Expect(err).NotTo(HaveOccurred())
			})
		})
	})

	Describe("UpdateAPIKey", func() {
		Context("when update succeeds", func() {
			BeforeEach(func() {
				mockHTTPClient.EXPECT().Do(mock.Anything).Run(func(req *http.Request) {
					var input map[string]any
					Expect(json.NewDecoder(req.Body).Decode(&input)).To(Succeed())
					Expect(input).To(HaveKeyWithValue("keyId", "key-to-update"))
				}).Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader([]byte("{}"))),
				}, nil)

				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
				mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
			})

			It("sends the key ID in the portal's camelCase contract", func() {
				expiresAt, _ := time.Parse("2006-01-02", "2027-01-01")
				err := client.UpdateAPIKey("key-to-update", expiresAt)
				Expect(err).NotTo(HaveOccurred())
			})
		})
	})

	Describe("ListAPIKeys", func() {
		Context("when listing succeeds", func() {
			BeforeEach(func() {
				expiresAt, _ := time.Parse("2006-01-02", "2026-01-01")
				keys := []portal.APIKey{
					{KeyID: "key-1", Owner: "owner-1", Organization: "org-1", Role: "admin", ExpiresAt: expiresAt},
					{KeyID: "key-2", Owner: "owner-2", Organization: "org-2", Role: "viewer", ExpiresAt: expiresAt},
				}
				responseBody, _ := json.Marshal(keys)

				mockHTTPClient.EXPECT().Do(mock.Anything).Return(&http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}, nil)

				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)
				mockEnv.EXPECT().GetOmsPortalAPIKey().Return(apiKey, apiKeyErr)
			})

			It("returns the list of API keys", func() {
				keys, err := client.ListAPIKeys()
				Expect(err).NotTo(HaveOccurred())
				Expect(keys).To(HaveLen(2))
				Expect(keys[0].KeyID).To(Equal("key-1"))
				Expect(keys[1].KeyID).To(Equal("key-2"))
			})
		})
	})

	Describe("GetHealth", func() {
		Context("portal reports healthy status", func() {
			BeforeEach(func() {
				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)

				headers := http.Header{}
				headers.Add("X-Service-Name", "oms-portal")
				mockHTTPClient.EXPECT().Do(mock.Anything).Return(&http.Response{
					StatusCode: http.StatusOK,
					Header:     headers,
				}, nil)
			})

			It("returns healthy status", func() {
				err := client.GetHealth()
				Expect(err).NotTo(HaveOccurred())
			})
		})

		Context("portal reports unhealthy status", func() {
			BeforeEach(func() {
				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)

				headers := http.Header{}
				headers.Add("X-Service-Name", "oms-portal")
				mockHTTPClient.EXPECT().Do(mock.Anything).Return(&http.Response{
					StatusCode: http.StatusNotFound,
					Header:     headers,
				}, nil)
			})

			It("returns unhealthy status", func() {
				err := client.GetHealth()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("healthcheck returned non-OK status"))
			})
		})

		// When proxy answers or URL is wrong, but the status is OK
		Context("portal does not respond itself", func() {
			BeforeEach(func() {
				mockEnv.EXPECT().GetOmsPortalAPI().Return(apiURL)

				mockHTTPClient.EXPECT().Do(mock.Anything).Return(&http.Response{
					StatusCode: http.StatusOK,
				}, nil)
			})

			It("returns a healthy status without headers", func() {
				err := client.GetHealth()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("unexpected service name in healthcheck response"))
			})
		})
	})
})
