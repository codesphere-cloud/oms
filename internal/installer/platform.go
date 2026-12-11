// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import "fmt"

const (
	// InstallGoos is the operating system k0s and Codesphere are installed on. The k0s and
	// k0sctl binaries and the airgap bundle are always downloaded for it, so they can be
	// prepared on another system and copied to the installation host.
	InstallGoos = "linux"
	// InstallGoarch is the architecture k0s and Codesphere are installed on.
	InstallGoarch = "amd64"
)

// CheckInstallPlatform fails unless goos and goarch are the installation platform.
// Downloading binaries and generating configs works on every platform, installing does not.
func CheckInstallPlatform(goos, goarch string) error {
	if goos != InstallGoos || goarch != InstallGoarch {
		return fmt.Errorf("codesphere installation is only supported on Linux amd64. Current platform: %s/%s", goos, goarch)
	}

	return nil
}
