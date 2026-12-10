// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/codesphere-cloud/oms/internal/portal"
	"github.com/stretchr/testify/mock"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("HTTPWrapper", func() {
	var (
		httpWrapper    *portal.HTTPWrapper
		mockHTTPClient *portal.MockHttpClient
		testURL        string
		testMethod     string
		testBody       io.Reader
		response       *http.Response
		responseBody   []byte
		responseError  error
	)

	BeforeEach(func() {
		mockHTTPClient = portal.NewMockHttpClient(GinkgoT())
		httpWrapper = &portal.HTTPWrapper{
			HTTPClient: mockHTTPClient,
		}
		testURL = "https://test.example.com/api/endpoint"
		testMethod = "GET"
		testBody = nil
		responseBody = []byte("test response body")
		responseError = nil
	})

	AfterEach(func() {
		mockHTTPClient.AssertExpectations(GinkgoT())
	})

	Describe("NewHTTPWrapper", func() {
		It("creates a new HTTPWrapper with default client", func() {
			wrapper := portal.NewHTTPWrapper(context.Background())
			Expect(wrapper).ToNot(BeNil())
			Expect(wrapper.HTTPClient).ToNot(BeNil())
		})
	})

	Describe("Request", func() {
		Context("when making a successful GET request", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == testMethod
				})).Return(response, responseError)
			})

			It("returns the response body", func() {
				result, err := httpWrapper.Request(testURL, testMethod, testBody)
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(responseBody))
			})
		})

		Context("when making a POST request with body", func() {
			BeforeEach(func() {
				testMethod = "POST"
				testBody = strings.NewReader("test post data")
			})

			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == testMethod
				})).Return(response, responseError)
			})

			It("returns the response body", func() {
				result, err := httpWrapper.Request(testURL, testMethod, testBody)
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(responseBody))
			})
		})

		Context("when the HTTP client returns an error", func() {
			BeforeEach(func() {
				responseError = errors.New("network connection failed")
			})

			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == testMethod
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				result, err := httpWrapper.Request(testURL, testMethod, testBody)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to send request"))
				Expect(err.Error()).To(ContainSubstring("network connection failed"))
				Expect(result).To(Equal([]byte{}))
			})
		})

		Context("when the response status code indicates an error", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == testMethod
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				result, err := httpWrapper.Request(testURL, testMethod, testBody)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed request with status: 400"))
				Expect(result).To(Equal([]byte{}))
			})
		})

		Context("when reading the response body fails", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       &FailingReader{},
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == testMethod
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				result, err := httpWrapper.Request(testURL, testMethod, testBody)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to read response body"))
				Expect(result).To(Equal([]byte{}))
			})
		})
	})

	Describe("Get", func() {
		Context("when making a successful request", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("returns the response body", func() {
				result, err := httpWrapper.Get(testURL)
				Expect(err).ToNot(HaveOccurred())
				Expect(result).To(Equal(responseBody))
			})
		})

		Context("when the request fails", func() {
			BeforeEach(func() {
				responseError = errors.New("DNS resolution failed")
			})

			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(responseBody)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				result, err := httpWrapper.Get(testURL)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to send request"))
				Expect(err.Error()).To(ContainSubstring("DNS resolution failed"))
				Expect(result).To(Equal([]byte{}))
			})
		})
	})

	Describe("Download", func() {
		var (
			testWriter      *TestWriter
			downloadContent string
			quiet           bool
		)

		BeforeEach(func() {
			testWriter = NewTestWriter()
			downloadContent = "file content to download"
			quiet = false
		})

		Context("when downloading successfully", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(downloadContent)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("downloads content and shows progress", func() {
				// Capture log output to verify progress is shown
				var logBuf bytes.Buffer

				prev := log.Writer()

				log.SetOutput(&logBuf)
				defer log.SetOutput(prev)

				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).ToNot(HaveOccurred())
				Expect(testWriter.String()).To(Equal(downloadContent))
				Expect(logBuf.String()).To(ContainSubstring("Downloading..."))
				Expect(logBuf.String()).To(ContainSubstring("Download finished successfully"))
			})

			It("shows a progress bar when the content length is known", func() {
				response.ContentLength = int64(len(downloadContent))

				var logBuf bytes.Buffer

				prev := log.Writer()

				log.SetOutput(&logBuf)
				defer log.SetOutput(prev)

				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).ToNot(HaveOccurred())
				Expect(testWriter.String()).To(Equal(downloadContent))
				Expect(logBuf.String()).To(MatchRegexp(`100% 24 B / 24 B \x1b\[K\n.*Download finished successfully`))
			})

			It("downloads content without showing progress", func() {
				quiet = true // Set quiet to true to suppress progress output

				var logBuf bytes.Buffer

				prev := log.Writer()

				log.SetOutput(&logBuf)
				defer log.SetOutput(prev)

				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).ToNot(HaveOccurred())
				Expect(testWriter.String()).To(Equal(downloadContent))
				Expect(logBuf.String()).To(Not(ContainSubstring("Downloading...")))
				Expect(logBuf.String()).To(ContainSubstring("Download finished successfully"))
			})
		})

		Context("when the HTTP client returns an error", func() {
			BeforeEach(func() {
				responseError = errors.New("connection timeout")
			})

			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(downloadContent)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to send request"))
				Expect(err.Error()).To(ContainSubstring("connection timeout"))
				Expect(testWriter.String()).To(BeEmpty())
			})
		})

		Context("when the server returns an error status", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusForbidden,
					Body:       io.NopCloser(strings.NewReader("Access denied")),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to get body: 403"))
				Expect(testWriter.String()).To(BeEmpty())
			})
		})

		Context("when copying the response body fails", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       &FailingReader{},
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("returns an error", func() {
				err := httpWrapper.Download(testURL, testWriter, quiet)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy response body to file"))
				Expect(err.Error()).To(ContainSubstring("simulated read error"))
			})
		})

		Context("when the writer fails", func() {
			JustBeforeEach(func() {
				response = &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(downloadContent)),
				}

				mockHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
					return req.URL.String() == testURL && req.Method == "GET"
				})).Return(response, responseError)
			})

			It("handles write errors gracefully", func() {
				// Use a failing writer
				failingWriter := &FailingWriter{}

				err := httpWrapper.Download(testURL, failingWriter, quiet)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to copy response body to file"))
			})
		})
	})
})

// Helper types for testing
type TestWriter struct {
	bytes.Buffer
}

var _ io.Writer = (*TestWriter)(nil)

func NewTestWriter() *TestWriter {
	return &TestWriter{}
}

type FailingReader struct{}

func (fr *FailingReader) Read(_ []byte) (n int, err error) {
	return 0, errors.New("simulated read error")
}

func (fr *FailingReader) Close() error {
	return nil
}

type FailingWriter struct{}

func (fw *FailingWriter) Write(_ []byte) (n int, err error) {
	return 0, errors.New("simulated write error")
}
