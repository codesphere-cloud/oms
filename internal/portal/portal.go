// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal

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
	"strconv"
	"strings"
	"time"

	"github.com/codesphere-cloud/oms/internal/env"
)

var errDownloadRangeNotSatisfiable = errors.New("download range not satisfiable")

// rangeNotSatisfiableError is a 416 response to a resumed download. CompleteLength
// is the artifact size from the Content-Range header, or -1 if the portal did not send it.
type rangeNotSatisfiableError struct {
	CompleteLength int
}

func (e *rangeNotSatisfiableError) Error() string {
	return fmt.Sprintf("HTTP %d: %v", http.StatusRequestedRangeNotSatisfiable, errDownloadRangeNotSatisfiable)
}

func (e *rangeNotSatisfiableError) Unwrap() error {
	return errDownloadRangeNotSatisfiable
}

// completeLength returns the artifact size of a 416 response's Content-Range
// header ("bytes */<size>"), or -1 if the header is missing or malformed.
func completeLength(contentRange string) int {
	size, ok := strings.CutPrefix(contentRange, "bytes */")
	if !ok {
		return -1
	}

	n, err := strconv.Atoi(size)
	if err != nil || n < 0 {
		return -1
	}

	return n
}

// portalStatusError is a non-2xx response of the OMS-Portal. It keeps the status
// code so callers can tell transient server failures from client errors.
type portalStatusError struct {
	StatusCode int
	Body       string
}

func (e *portalStatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("OMS-Portal returned status %d with an empty response body", e.StatusCode)
	}

	return fmt.Sprintf("OMS-Portal returned status %d: %s", e.StatusCode, e.Body)
}

// Portal is the client API of the OMS-Portal, which lists, downloads and verifies
// packages and manages API keys.
//
//mockery:generate: true
type Portal interface {
	ListBuilds(product Product, sort string) (availablePackages Builds, err error)
	GetBuild(product Product, version string, hash string) (Build, error)
	DownloadBuildArtifact(ctx context.Context, product Product, build Build, file io.Writer, startByte int, quiet bool) error
	VerifyBuildArtifactDownload(file io.Reader, download Build) error
	RegisterAPIKey(owner string, organization string, role string, expiresAt time.Time) (*APIKey, error)
	RevokeAPIKey(key string) error
	UpdateAPIKey(key string, expiresAt time.Time) error
	ListAPIKeys() ([]APIKey, error)
}

// Client is the production Portal implementation talking to the OMS-Portal API.
type Client struct {
	Env        env.Env
	HTTPClient HTTPClient
	// ctx is the command context. Portal requests are cancelled with it.
	ctx context.Context
}

// HTTPClient sends HTTP requests.
//
//mockery:generate: true
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// NewPortalClient returns a portal client whose requests are cancelled with ctx.
func NewPortalClient(ctx context.Context) *Client {
	return &Client{
		Env:        env.NewEnv(),
		HTTPClient: http.DefaultClient,
		ctx:        ctx,
	}
}

// context returns the client's context, or a background context for a client built without one.
func (c *Client) context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}

	return c.ctx
}

// Product is a product whose packages the OMS-Portal provides.
type Product string

// Products provided by the OMS-Portal.
const (
	CodesphereProduct Product = "codesphere"
	OmsProduct        Product = "oms"
)

// Sort orders of the OMS-Portal package list.
const (
	SortSemver = "semver"
	SortDate   = "date"
)

// AuthorizedHTTPRequest sends a HTTP request with the necessary authorization headers.
func (c *Client) AuthorizedHTTPRequest(req *http.Request) (resp *http.Response, err error) {
	apiKey, err := c.Env.GetOmsPortalAPIKey()
	if err != nil {
		return nil, fmt.Errorf("failed to get API Key: %w", err)
	}

	req.Header.Set("X-API-Key", apiKey)

	resp, err = c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}

	err = c.isOKResponseStatus(resp)
	if err != nil {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}

		return nil, fmt.Errorf("unexpected response: %w", err)
	}

	return resp, nil
}

// isOKResponseStatus checks the status code in the response
// if status is not a 2xx response it returns an error and logs some info for the user depending on the required steps
func (c *Client) isOKResponseStatus(resp *http.Response) error {
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return &rangeNotSatisfiableError{CompleteLength: completeLength(resp.Header.Get("Content-Range"))}
	}

	if resp.StatusCode == http.StatusUnauthorized {
		log.Println("You need a valid OMS API Key, please reach out to the Codesphere support at support@codesphere.com to request a new API Key.")
		log.Println("If you already have an API Key, make sure to set it using the environment variable OMS_PORTAL_API_KEY")

		return errors.New("unauthorized: invalid API key")
	}

	if resp.StatusCode >= 300 {
		var respBody string

		if resp.Body != nil {
			body, _ := io.ReadAll(resp.Body)
			respBody = strings.TrimSpace(string(body))
		}

		log.Printf("Non-2xx response received from OMS-Portal (%s) - Status: %d, Body: %s", c.Env.GetOmsPortalAPI(), resp.StatusCode, respBody)

		if healthErr := c.GetHealth(); healthErr != nil {
			log.Printf("OMS-Portal healthcheck also failed: %s", healthErr)
			log.Println("Please check if the OMS-Portal URL is correct and instance is healthy and reachable at:", c.Env.GetOmsPortalAPI())
		}

		return &portalStatusError{StatusCode: resp.StatusCode, Body: respBody}
	}

	return nil
}

// HTTPRequest sends an unauthorized HTTP request to the portal API with the specified method, path, and body.
func (c *Client) HTTPRequest(method string, path string, body []byte) (*http.Response, error) {
	requestBody := bytes.NewBuffer(body)

	url, err := url.JoinPath(c.Env.GetOmsPortalAPI(), path)
	if err != nil {
		return nil, fmt.Errorf("failed to get generate URL: %w", err)
	}

	req, err := http.NewRequestWithContext(c.context(), method, url, requestBody)
	if err != nil {
		log.Fatalf("failed to create request: %v", err)
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.AuthorizedHTTPRequest(req)
	if err != nil {
		return nil, fmt.Errorf("failed during authorized HTTP request: %w", err)
	}

	return resp, nil
}

// GetBody sends a GET request to the specified path and returns the response body and status code.
func (c *Client) GetBody(path string) ([]byte, int, error) {
	resp, err := c.HTTPRequest(http.MethodGet, path, []byte{})
	if err != nil || resp == nil {
		return nil, 0, fmt.Errorf("GET failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("failed to read response body: %w", err)
	}

	return body, resp.StatusCode, nil
}

// ListBuilds retrieves the list of available builds for the specified product.
// The sort parameter controls server-side ordering: "semver" (by semantic version)
// or "date" (by build date).
func (c *Client) ListBuilds(product Product, sort string) (Builds, error) {
	requestURL, err := url.JoinPath(c.Env.GetOmsPortalAPI(), fmt.Sprintf("/packages/%s", product))
	if err != nil {
		return Builds{}, fmt.Errorf("failed to generate URL: %w", err)
	}

	u, parseErr := url.Parse(requestURL)
	if parseErr != nil {
		return Builds{}, fmt.Errorf("failed to parse URL: %w", parseErr)
	}

	q := u.Query()
	q.Set("sort", sort)
	u.RawQuery = q.Encode()
	requestURL = u.String()

	req, err := http.NewRequestWithContext(c.context(), http.MethodGet, requestURL, nil)
	if err != nil {
		return Builds{}, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.AuthorizedHTTPRequest(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}

		return Builds{}, fmt.Errorf("failed to list packages: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	res, err := io.ReadAll(resp.Body)
	if err != nil {
		return Builds{}, fmt.Errorf("failed to read response body: %w", err)
	}

	var availablePackages Builds
	if err := json.Unmarshal(res, &availablePackages); err != nil {
		return Builds{}, fmt.Errorf("failed to parse list packages response: %w", err)
	}

	return availablePackages, nil
}

// GetBuild retrieves a specific build for the given product, version, and hash.
func (c *Client) GetBuild(product Product, version string, hash string) (Build, error) {
	packages, err := c.ListBuilds(product, SortDate)
	if err != nil {
		return Build{}, fmt.Errorf("failed to list %s packages: %w", product, err)
	}

	if len(packages.Builds) == 0 {
		return Build{}, errors.New("no builds returned")
	}

	if version == "" || version == "latest" {
		// Builds are ordered by date, newest build is latest version
		return packages.Builds[len(packages.Builds)-1], nil
	}

	matchingPackages := []Build{}

	for _, build := range packages.Builds {
		if build.Version == version {
			if len(hash) == 0 || strings.HasPrefix(hash, build.Hash) {
				matchingPackages = append(matchingPackages, build)
			}
		}
	}

	if len(matchingPackages) == 0 {
		return Build{}, fmt.Errorf("version '%s' with hash '%s' not found", version, hash)
	}

	// Builds are always ordered by date, return newest build
	return matchingPackages[len(matchingPackages)-1], nil
}

// DownloadBuildArtifact downloads the build artifact for the specified product and build.
func (c *Client) DownloadBuildArtifact(ctx context.Context, product Product, build Build, file io.Writer, startByte int, quiet bool) error {
	reqBody, err := json.Marshal(build)
	if err != nil {
		return fmt.Errorf("failed to generate request body: %w", err)
	}

	url, err := url.JoinPath(c.Env.GetOmsPortalAPI(), fmt.Sprintf("/packages/%s/download", product))
	if err != nil {
		return fmt.Errorf("failed to get generate URL: %w", err)
	}

	bodyReader := bytes.NewBuffer(reqBody)

	trace := &connectionTrace{}

	req, err := http.NewRequestWithContext(trace.withTrace(ctx), http.MethodGet, url, bodyReader)
	if err != nil {
		return fmt.Errorf("failed to create GET request to download build: %w", err)
	}

	if startByte > 0 {
		log.Printf("Resuming download of existing file at byte %d\n", startByte)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", startByte))
	}

	// Download the file from startByte to allow resuming
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.AuthorizedHTTPRequest(req)
	if err != nil {
		return fmt.Errorf("GET request to download build failed: %w", trace.tag(err))
	}

	defer func() { _ = resp.Body.Close() }()

	// Create a WriteCounter to wrap the output file and report progress, unless quiet is requested.
	// Default behavior: report progress. Quiet callers should pass true for quiet.
	counter := file
	if !quiet {
		counter = NewWriteCounter(file)
	}

	body := responseBodyReader{body: resp.Body}

	if err := skipIgnoredRange(resp.StatusCode, body, startByte); err != nil {
		return err
	}

	_, err = io.Copy(counter, body)
	if err != nil {
		return fmt.Errorf("failed to copy response body to file: %w", err)
	}

	log.Println("Download finished successfully.")

	return nil
}

// errLocalFileLargerThanArtifact means that a resumed download's local file is
// larger than the artifact, for example a stale partial file of another build.
var errLocalFileLargerThanArtifact = errors.New("local file is larger than the artifact, delete it to download the package again")

// skipIgnoredRange discards the bytes before startByte when the portal ignored
// the Range header and sent the whole artifact, so they are not appended twice.
func skipIgnoredRange(statusCode int, body io.Reader, startByte int) error {
	if startByte <= 0 || statusCode != http.StatusOK {
		return nil
	}

	log.Printf("OMS-Portal ignored the range request, skipping the first %d bytes\n", startByte)

	skipped, err := io.CopyN(io.Discard, body, int64(startByte))
	if errors.Is(err, io.EOF) {
		// io.EOF is not wrapped: the portal sent the whole artifact, so retrying cannot help.
		return fmt.Errorf("%w: the OMS-Portal sent %d bytes, but the local file already has %d bytes", errLocalFileLargerThanArtifact, skipped, startByte)
	}

	if err != nil {
		return fmt.Errorf("failed to skip already downloaded bytes: %w", err)
	}

	return nil
}

// VerifyBuildArtifactDownload compares the MD5 checksum of file with the checksum
// the portal reported for the artifact of download. Builds without a checksum are not verified.
func (c *Client) VerifyBuildArtifactDownload(file io.Reader, download Build) error {
	// skip if oms-portal does not provide MD5Sum (older builds)
	if download.Artifacts[0].Md5Sum == "" {
		return nil
	}

	log.Println("Calculating MD5 checksum to verify download integrity...")

	hash := md5.New()

	_, err := io.Copy(hash, file)
	if err != nil {
		return fmt.Errorf("failed to compute checksum: %w", err)
	}

	md5Sum := hex.EncodeToString(hash.Sum(nil))

	if !strings.EqualFold(download.Artifacts[0].Md5Sum, md5Sum) {
		return fmt.Errorf("invalid md5Sum: expected %s, but got %s", download.Artifacts[0].Md5Sum, md5Sum)
	}

	log.Println("File checksum verified successfully.")

	return nil
}

type apiKeyRegistration struct {
	Name         string    `json:"name,omitempty"`
	Owner        string    `json:"owner,omitempty"`
	Organization string    `json:"organization,omitempty"`
	Role         string    `json:"role"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// RegisterAPIKey registers a new API key with the specified parameters.
func (c *Client) RegisterAPIKey(owner string, organization string, role string, expiresAt time.Time) (*APIKey, error) {
	return c.registerAPIKey(apiKeyRegistration{Owner: owner, Organization: organization, Role: role, ExpiresAt: expiresAt})
}

// RegisterInstallationAPIKey creates an external key owned by the authenticated
// identity, with the Portal's default expiration.
func (c *Client) RegisterInstallationAPIKey(name string) (*APIKey, error) {
	return c.registerAPIKey(apiKeyRegistration{Name: name, Role: "Ext"})
}

func (c *Client) registerAPIKey(req apiKeyRegistration) (*APIKey, error) {
	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to generate request body: %w", err)
	}

	resp, err := c.HTTPRequest(http.MethodPost, "/key/register", reqBody)
	if err != nil {
		return nil, fmt.Errorf("POST request to register API key failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response body: %w", readErr)
	}

	newKey := &APIKey{}

	err = json.Unmarshal(responseBody, newKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decode response body: %w", err)
	}

	return newKey, nil
}

// DeleteOwnedAPIKey removes a key owned by the authenticated identity.
func (c *Client) DeleteOwnedAPIKey(keyID string) error {
	resp, err := c.HTTPRequest(http.MethodDelete, "/key/"+url.PathEscape(keyID), nil)
	if err != nil {
		return fmt.Errorf("delete API key: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	return nil
}

// RevokeAPIKey revokes the API key with the specified key ID.
func (c *Client) RevokeAPIKey(keyID string) error {
	req := struct {
		KeyID string `json:"keyId"`
	}{
		KeyID: keyID,
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to generate request body: %w", err)
	}

	resp, err := c.HTTPRequest(http.MethodPost, "/key/revoke", reqBody)
	if err != nil {
		return fmt.Errorf("POST request to revoke API key failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	log.Println("API key revoked successfully!")

	return nil
}

// UpdateAPIKey updates the expiration date of the specified API key.
func (c *Client) UpdateAPIKey(key string, expiresAt time.Time) error {
	req := struct {
		Key       string    `json:"keyId"`
		ExpiresAt time.Time `json:"expiresAt"`
	}{
		Key:       key,
		ExpiresAt: expiresAt,
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to generate request body: %w", err)
	}

	resp, err := c.HTTPRequest(http.MethodPost, "/key/update", reqBody)
	if err != nil {
		return fmt.Errorf("POST request to update API key failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	log.Println("API key updated successfully")

	return nil
}

// ListAPIKeys retrieves the list of API keys.
func (c *Client) ListAPIKeys() ([]APIKey, error) {
	res, _, err := c.GetBody("/keys")
	if err != nil {
		return nil, fmt.Errorf("failed to list api keys: %w", err)
	}

	var keys []APIKey
	if err := json.Unmarshal(res, &keys); err != nil {
		return nil, fmt.Errorf("failed to parse api keys response: %w", err)
	}

	return keys, nil
}

// GetHealth checks the response of the OMS-Portal health endpoint
// returns an error if portal is unhealthy
func (c *Client) GetHealth() error {
	url, err := url.JoinPath(c.Env.GetOmsPortalAPI(), "health")
	if err != nil {
		return fmt.Errorf("failed to get generate health URL: %w", err)
	}

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create healthcheck request: %w", err)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send health request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned non-OK status: %d", resp.StatusCode)
	}

	serviceNameHeader := resp.Header.Get("X-Service-Name")
	if strings.ToLower(serviceNameHeader) != "oms-portal" {
		return fmt.Errorf("unexpected service name in healthcheck response: %s", serviceNameHeader)
	}

	return nil
}
