// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
)

// HTTP performs plain HTTP requests and file downloads.
//
//mockery:generate: true
type HTTP interface {
	Request(url string, method string, body io.Reader) (responseBody []byte, err error)
	Get(url string) (responseBody []byte, err error)
	Download(url string, file io.Writer, quiet bool) error
}

// HTTPWrapper is the production HTTP implementation based on an HttpClient.
type HTTPWrapper struct {
	HTTPClient HttpClient
	// ctx is the command context. Requests are cancelled with it.
	ctx context.Context
}

// NewHTTPWrapper returns an HTTP wrapper whose requests are cancelled with ctx.
func NewHTTPWrapper(ctx context.Context) *HTTPWrapper {
	return &HTTPWrapper{
		HTTPClient: http.DefaultClient,
		ctx:        ctx,
	}
}

// context returns the wrapper's context, or a background context for a wrapper built without one.
func (c *HTTPWrapper) context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}

	return c.ctx
}

// Request sends a request with the given method and body to url and returns the response body.
func (c *HTTPWrapper) Request(url string, method string, body io.Reader) (responseBody []byte, err error) {
	req, err := http.NewRequestWithContext(c.context(), method, url, body)
	if err != nil {
		log.Fatalf("Error creating request: %v", err)
		return
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return []byte{}, fmt.Errorf("failed to send request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return []byte{}, fmt.Errorf("failed request with status: %d", resp.StatusCode)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return []byte{}, fmt.Errorf("failed to read response body: %w", err)
	}

	return respBody, nil
}

// Get sends a GET request to url and returns the response body.
func (c *HTTPWrapper) Get(url string) (responseBody []byte, err error) {
	return c.Request(url, http.MethodGet, nil)
}

// Download writes the response body of a GET request to url to file. Unless quiet, it
// shows the download progress, as a progress bar when the server sends the content length.
func (c *HTTPWrapper) Download(url string, file io.Writer, quiet bool) error {
	req, err := http.NewRequestWithContext(c.context(), http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("failed to get body: %d", resp.StatusCode)
	}

	if err := copyWithProgress(file, resp.Body, resp.ContentLength, quiet); err != nil {
		return err
	}

	log.Println("Download finished successfully.")

	return nil
}

// copyWithProgress copies body to file and, unless quiet, renders the download progress
// of the expected size bytes. A size of zero or less shows the transferred bytes only.
func copyWithProgress(file io.Writer, body io.Reader, size int64, quiet bool) error {
	if quiet {
		if _, err := io.Copy(file, body); err != nil {
			return fmt.Errorf("failed to copy response body to file: %w", err)
		}

		return nil
	}

	counter := NewProgressWriteCounter(file, size)

	_, err := io.Copy(counter, body)
	counter.Finish()

	if err != nil {
		return fmt.Errorf("failed to copy response body to file: %w", err)
	}

	return nil
}
