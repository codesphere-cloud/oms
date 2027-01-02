// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package portal is the client of the OMS portal API, which serves Codesphere packages and manages API keys.
package portal

import "time"

// APIKey is an OMS portal API key.
type APIKey struct {
	KeyID        string    `json:"keyId"`
	Owner        string    `json:"owner"`
	Organization string    `json:"organization"`
	Role         string    `json:"role"`
	CreatedAt    time.Time `json:"createdAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
	// Temp
	APIKey string `json:"apiKey"`
}
