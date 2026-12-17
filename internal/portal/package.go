// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal

import (
	"fmt"
	"strings"
	"time"
)

// Builds is the list of builds the OMS portal returns.
type Builds struct {
	Builds []Build `json:"builds"`
}

// Build is a build of a product in the OMS portal, with its downloadable artifacts.
type Build struct {
	Version   string     `json:"version"`
	Date      time.Time  `json:"date"`
	Hash      string     `json:"hash"`
	Artifacts []Artifact `json:"artifacts"`
	Internal  bool       `json:"internal"`
}

// Artifact is a downloadable file of a Build.
type Artifact struct {
	Md5Sum   string `json:"md5sum"`
	Filename string `json:"filename"`
	Name     string `json:"name"`
}

// GetBuildForDownload returns a copy of the build that contains only the artifact with the given filename.
func (b *Build) GetBuildForDownload(filename string) (Build, error) {
	for _, a := range b.Artifacts {
		if a.Filename != filename {
			continue
		}

		// Generate identical build but with only the matching artifact
		build := *b
		build.Artifacts = []Artifact{
			a,
		}

		return build, nil
	}

	return Build{}, fmt.Errorf("artifact not found: %s", filename)
}

// BuildPackageFilename generates the standard package filename for a given build
// Format: {version}-{hash}-{filename}
// Version slashes are replaced with dashes.
func (b *Build) BuildPackageFilename(filename string) string {
	return BuildPackageFilenameFromParts(b.Version, b.Hash, filename)
}

// BuildPackageFilenameFromParts generates the standard package filename from individual parts
// Format: {version}-{hash}-{filename}
// Version slashes are replaced with dashes.
func BuildPackageFilenameFromParts(version, hash, filename string) string {
	sanitizedVersion := strings.ReplaceAll(version, "/", "-")
	return sanitizedVersion + "-" + hash + "-" + filename
}
