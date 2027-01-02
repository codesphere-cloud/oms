// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package env reads the OMS settings from environment variables.
package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultOmsWorkdir is the working directory, relative to the current one, that oms uses when
// OMS_WORKDIR is unset.
const DefaultOmsWorkdir = "oms-workdir"

// Env provides the OMS settings that are read from environment variables.
//
//mockery:generate: true
type Env interface {
	GetOmsPortalAPIKey() (string, error)
	GetOmsPortalAPI() string
	GetOmsWorkdir() string
	GetOmsCacheDir() (string, error)
}

// Environment reads the OMS settings from the process environment.
type Environment struct {
}

// legacyAPIKeyLength is the length of API keys in the old format, which are no longer supported.
const legacyAPIKeyLength = 25

// ErrLegacyAPIKey is returned when the configured API key uses the old, unsupported format.
var ErrLegacyAPIKey = errors.New("OMS_PORTAL_API_KEY uses the old API key format, which is no longer supported. Please request a new API key")

// IsLegacyAPIKey reports whether the given API key uses the old, unsupported format.
func IsLegacyAPIKey(apiKey string) bool {
	return len(apiKey) == legacyAPIKeyLength
}

// NewEnv returns an Environment that reads the process environment.
func NewEnv() *Environment {
	return &Environment{}
}

// GetOmsPortalAPIKey returns OMS_PORTAL_API_KEY, or an error when it is unset or uses the legacy format.
func (e *Environment) GetOmsPortalAPIKey() (string, error) {
	apiToken := os.Getenv("OMS_PORTAL_API_KEY")
	if apiToken == "" {
		return "", errors.New("OMS_PORTAL_API_KEY env var required, but not set")
	}

	if IsLegacyAPIKey(apiToken) {
		return "", ErrLegacyAPIKey
	}

	return apiToken, nil
}

// GetOmsWorkdir returns OMS_WORKDIR, or DefaultOmsWorkdir when it is unset.
func (e *Environment) GetOmsWorkdir() string {
	workdir := os.Getenv("OMS_WORKDIR")
	if workdir == "" {
		return DefaultOmsWorkdir
	}

	return workdir
}

// GetOmsCacheDir returns OMS_CACHE_DIR, or the oms directory in the user cache directory
// when it is unset.
func (e *Environment) GetOmsCacheDir() (string, error) {
	if cacheDir := os.Getenv("OMS_CACHE_DIR"); cacheDir != "" {
		return cacheDir, nil
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user cache directory: %w", err)
	}

	return filepath.Join(cacheDir, "oms"), nil
}

// GetOmsPortalAPI returns OMS_PORTAL_API, or the URL of the public OMS portal API when it is unset.
func (e *Environment) GetOmsPortalAPI() string {
	apiURL := os.Getenv("OMS_PORTAL_API")
	if apiURL == "" {
		return "https://oms-portal.codesphere.com/api"
	}

	return apiURL
}
