// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	intutil "github.com/codesphere-cloud/oms/internal/util"
)

const (
	// maxDownloadRetries is the number of retries after consecutive download
	// failures that made no progress.
	maxDownloadRetries = 5
	// initialDownloadRetryDelay is doubled after every failed retry.
	initialDownloadRetryDelay = 2 * time.Second
	maxDownloadRetryDelay     = 30 * time.Second
)

// Sleeper waits between download retries.
//
//mockery:generate: true
type Sleeper interface {
	// Sleep waits for d and returns early with the context's error when ctx is done.
	Sleep(ctx context.Context, d time.Duration) error
}

// ContextSleeper is the production Sleeper based on a timer.
type ContextSleeper struct{}

// Sleep waits for d or until ctx is done.
func (ContextSleeper) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("wait interrupted: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// DownloadOptions configures DownloadAndVerifyBuild.
type DownloadOptions struct {
	// Resume appends to an existing partial download at destination instead
	// of always starting over.
	Resume bool
	// Quiet suppresses download progress output.
	Quiet bool
	// Sleeper waits between retries of an interrupted download. Defaults to ContextSleeper.
	Sleeper Sleeper
}

// DownloadAndVerifyBuild downloads the named artifact from build to destination
// and verifies its checksum. It is shared by the download and copy package
// commands so their download and verify behavior stays in sync.
// A download interrupted by a transient failure, such as a portal restart, is
// retried from the bytes already written.
func DownloadAndVerifyBuild(ctx context.Context, p Portal, fileWriter intutil.FileIO, product Product, build Build, filename, destination string, opts DownloadOptions) error {
	download, err := build.GetBuildForDownload(filename)
	if err != nil {
		return fmt.Errorf("failed to find artifact in package: %w", err)
	}

	out, err := openDestination(fileWriter, destination, opts.Resume)
	if err != nil {
		return fmt.Errorf("failed to open pckage destination file: %w", err)
	}
	defer intutil.CloseFileIgnoreError(out)

	if err := downloadWithRetry(ctx, p, out, product, download, opts); err != nil {
		return err
	}

	verifyFile, err := fileWriter.Open(destination)
	if err != nil {
		return fmt.Errorf("failed to open %q: %w", destination, err)
	}
	defer intutil.CloseFileIgnoreError(verifyFile)

	if err := p.VerifyBuildArtifactDownload(verifyFile, download); err != nil {
		return fmt.Errorf("failed to verify artifact: %w", err)
	}

	return nil
}

// downloadWithRetry downloads the artifact into out, resuming from the current
// file size after a retryable failure. The retry budget is reset whenever an
// attempt wrote new bytes, so long downloads survive several interruptions.
func downloadWithRetry(ctx context.Context, p Portal, out *os.File, product Product, download Build, opts DownloadOptions) error {
	sleeper := opts.Sleeper
	if sleeper == nil {
		sleeper = ContextSleeper{}
	}

	fileSize, err := sizeOf(out)
	if err != nil {
		return err
	}

	failures := 0
	dst := destinationWriter{file: out}

	for {
		err := p.DownloadBuildArtifact(ctx, product, download, dst, fileSize, opts.Quiet)
		if err == nil || acceptsExistingFile(err, fileSize, download) {
			return nil
		}

		var rangeErr *rangeNotSatisfiableError
		if errors.As(err, &rangeErr) {
			return unacceptedRangeError(rangeErr, out.Name(), fileSize)
		}

		newSize, sizeErr := sizeOf(out)
		if sizeErr != nil {
			return fmt.Errorf("failed to download build: %w", errors.Join(err, sizeErr))
		}

		if newSize > fileSize {
			failures = 0
		}

		failures++

		if failures > maxDownloadRetries || !isRetryableDownloadError(ctx, err) {
			return fmt.Errorf("failed to download build: %w", err)
		}

		delay := downloadRetryDelay(failures)
		log.Printf("Download interrupted: %v. Retrying from byte %d in %s (retry %d/%d)\n", err, newSize, delay, failures, maxDownloadRetries)

		if err := sleeper.Sleep(ctx, delay); err != nil {
			return fmt.Errorf("download retry aborted: %w", err)
		}

		fileSize = newSize
	}
}

// acceptsExistingFile reports whether a resumed download that the portal
// answered with 416 may continue to verification. A resume at EOF returns 416,
// so the existing file is accepted if verification can check its checksum or if
// the portal reports an artifact size equal to the file's size.
func acceptsExistingFile(err error, fileSize int, download Build) bool {
	var rangeErr *rangeNotSatisfiableError
	if fileSize == 0 || !errors.As(err, &rangeErr) {
		return false
	}

	return download.Artifacts[0].Md5Sum != "" || rangeErr.CompleteLength == fileSize
}

// unacceptedRangeError explains a 416 response that acceptsExistingFile rejected.
func unacceptedRangeError(err *rangeNotSatisfiableError, path string, fileSize int) error {
	if err.CompleteLength >= 0 {
		return fmt.Errorf("failed to download build: %w: %q has %d bytes, but the artifact has %d bytes; delete the file to download the package again",
			err, path, fileSize, err.CompleteLength)
	}

	return fmt.Errorf("failed to download build: %w: %q (%d bytes) may already be complete, but the OMS-Portal reports neither checksum nor size to verify it; delete the file to download the package again",
		err, path, fileSize)
}

// destinationWriteError marks a failure to write the download destination,
// such as a full disk. Retrying cannot fix it, so it is never retried.
type destinationWriteError struct {
	err error
}

func (e *destinationWriteError) Error() string {
	return fmt.Sprintf("failed to write download destination: %v", e.err)
}

func (e *destinationWriteError) Unwrap() error {
	return e.err
}

// destinationWriter tags write errors of the destination file, so that they
// are not mistaken for network errors: syscall errors such as ENOSPC or EPIPE
// implement net.Error, too.
type destinationWriter struct {
	file io.Writer
}

func (w destinationWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if err != nil {
		return n, &destinationWriteError{err: err}
	}

	return n, nil
}

// responseBodyError marks a failure to read the portal's response after it
// started. The request was accepted and certificates were checked, so such a
// failure means that the connection broke, for example because the portal pod
// was terminated. Over HTTP/1.1 it shows as unexpected EOF, over HTTP/2 as a
// stream reset or GOAWAY error, whose types net/http does not export.
type responseBodyError struct {
	err error
}

func (e *responseBodyError) Error() string {
	return fmt.Sprintf("failed to read download response: %v", e.err)
}

func (e *responseBodyError) Unwrap() error {
	return e.err
}

// responseBodyReader tags read errors of a download response body, so that
// interrupted transfers are retried regardless of the HTTP protocol version.
type responseBodyReader struct {
	body io.Reader
}

func (r responseBodyReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, &responseBodyError{err: err}
	}

	return n, err //nolint:wrapcheck // io.EOF must reach io.Copy unwrapped.
}

// connectionLostError marks a request that failed after a connection to the
// portal was established but before any response arrived, for example an HTTP/2
// GOAWAY or stream reset of a restarting ingress. net/http does not export the
// HTTP/2 error types. Certificate and DNS errors happen before the connection is
// established, so they are never tagged.
type connectionLostError struct {
	err error
}

func (e *connectionLostError) Error() string {
	return fmt.Sprintf("connection to the OMS-Portal lost before the response: %v", e.err)
}

func (e *connectionLostError) Unwrap() error {
	return e.err
}

// connectionTrace records whether a request got a connection and a response.
// Its hooks run on transport goroutines.
type connectionTrace struct {
	connected atomic.Bool
	responded atomic.Bool
}

func (t *connectionTrace) withTrace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:              func(httptrace.GotConnInfo) { t.connected.Store(true) },
		GotFirstResponseByte: func() { t.responded.Store(true) },
	})
}

// tag marks err as connectionLostError if the request failed between getting
// a connection and receiving the first response byte.
func (t *connectionTrace) tag(err error) error {
	if !t.connected.Load() || t.responded.Load() {
		return err
	}

	return &connectionLostError{err: err}
}

// transientNetworkErrors are connection failures caused by a terminated or
// restarting portal pod, a load balancer without a ready backend or a network hiccup.
var transientNetworkErrors = []error{
	io.ErrUnexpectedEOF,
	io.EOF,
	syscall.ECONNRESET,
	syscall.ECONNREFUSED,
	syscall.ECONNABORTED,
	syscall.EPIPE,
	syscall.ETIMEDOUT,
	syscall.EHOSTUNREACH,
	syscall.ENETUNREACH,
	syscall.ENETDOWN,
	syscall.ENETRESET,
	syscall.EHOSTDOWN,
}

// isRetryableDownloadError reports whether err is a transient failure, such as
// a connection cut by a restarting portal pod or a 5xx response from the portal or its gateway.
// Every failure to read a started response is transient. Local write errors,
// certificate errors, unknown hosts and other permanent failures are not retried.
func isRetryableDownloadError(ctx context.Context, err error) bool {
	// Only the command context decides about deadlines: dial and transport
	// timeouts also match context.DeadlineExceeded, but they are transient.
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}

	if isPermanentDownloadError(err) {
		return false
	}

	var (
		bodyErr *responseBodyError
		connErr *connectionLostError
	)
	if errors.As(err, &bodyErr) || errors.As(err, &connErr) {
		return true
	}

	var statusErr *portalStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode >= http.StatusInternalServerError
	}

	for _, transient := range transientNetworkErrors {
		if errors.Is(err, transient) {
			return true
		}
	}

	// *url.Error implements net.Error for every failed request, so only timeouts
	// are treated as transient. Other socket errors, such as EACCES or a TLS alert,
	// are retried only if they are listed in transientNetworkErrors.
	var netErr net.Error

	return errors.As(err, &netErr) && netErr.Timeout()
}

// isPermanentDownloadError reports whether err cannot be fixed by retrying:
// writing the destination failed, the portal's certificate was rejected or
// its host name does not exist.
func isPermanentDownloadError(err error) bool {
	var (
		writeErr       *destinationWriteError
		certVerifyErr  *tls.CertificateVerificationError
		unknownAuthErr x509.UnknownAuthorityError
		hostnameErr    x509.HostnameError
		certInvalidErr x509.CertificateInvalidError
		dnsErr         *net.DNSError
	)

	return errors.As(err, &writeErr) ||
		errors.As(err, &certVerifyErr) ||
		errors.As(err, &unknownAuthErr) ||
		errors.As(err, &hostnameErr) ||
		errors.As(err, &certInvalidErr) ||
		(errors.As(err, &dnsErr) && dnsErr.IsNotFound)
}

// downloadRetryDelay returns the exponential backoff before the given retry.
func downloadRetryDelay(retry int) time.Duration {
	return min(initialDownloadRetryDelay<<(retry-1), maxDownloadRetryDelay)
}

func sizeOf(file *os.File) (int, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("failed to stat download destination: %w", err)
	}

	return int(info.Size()), nil
}

func openDestination(fileWriter intutil.FileIO, destination string, resume bool) (*os.File, error) {
	if resume {
		if out, err := fileWriter.OpenAppend(destination); err == nil {
			return out, nil
		}
	}

	file, err := fileWriter.Create(destination)
	if err != nil {
		return nil, fmt.Errorf("failed to open file at %q: %w", destination, err)
	}

	return file, nil
}
