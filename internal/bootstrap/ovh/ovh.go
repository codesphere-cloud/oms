// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package ovh will bootstrap Codesphere environments on OVHcloud. It is not implemented yet.
package ovh

import "log"

// Bootstrapper is a placeholder for the OVHcloud bootstrapper.
type Bootstrapper struct {
	// Implementation details would go here
}

// NewBootstrapper logs that the OVH bootstrapper is not implemented and returns an empty Bootstrapper.
func NewBootstrapper() *Bootstrapper {
	log.Println("OVH Bootstrapper not yet implemented")
	return &Bootstrapper{}
}
