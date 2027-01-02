// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package testutil provides helpers shared by command tests.
package testutil

import "os/exec"

// SopsAndAgeAvailable reports whether the sops and age-keygen binaries are on the PATH.
func SopsAndAgeAvailable() bool {
	if _, err := exec.LookPath("sops"); err != nil {
		return false
	}

	if _, err := exec.LookPath("age-keygen"); err != nil {
		return false
	}

	return true
}
