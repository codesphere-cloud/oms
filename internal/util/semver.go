// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

// releaseBranchVersion matches dash-separated versions like 1-114-0.
var releaseBranchVersion = regexp.MustCompile(`^(\d+)-(\d+)-(\d+)$`)

// InstallVersionAtLeast compares numbered packages and assumes named branch builds
// include the feature. An empty version does not select a package by name.
func InstallVersionAtLeast(installVersion, minimum string) bool {
	version := strings.TrimPrefix(installVersion, "codesphere-")
	if version == "" {
		return false
	}

	version = releaseBranchVersion.ReplaceAllString(version, "v$1.$2.$3")

	version = "v" + strings.TrimPrefix(version, "v")
	if !semver.IsValid(version) {
		return true
	}

	return semver.Compare(version, minimum) >= 0
}
