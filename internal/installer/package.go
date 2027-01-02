// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
)

// DepsDir is the dependencies directory within an extracted installer package.
const DepsDir = "deps"
const depsTar = "deps.tar.gz"

// PackageManager extracts an installer package and reads its dependencies, images and version.
//
//mockery:generate: true
type PackageManager interface {
	FileIO() util.FileIO
	GetWorkDir() string
	GetDependencyPath(filename string) string
	Extract(force bool, verbose bool) error
	ExtractDependency(file string, force bool, verbose bool) error
	ExtractOciImageIndex(imagefile string, verbose bool) (files.OCIImageIndex, error)
	GetFullImageTag(baseimage string) (string, error)
	GetBaseimagePath(baseimage string, force bool, verbose bool) (string, error)
	GetCodesphereVersion() (string, error)
}

// Package is the PackageManager for an installer package file in the OMS workdir.
type Package struct {
	OmsWorkdir string
	Filename   string
	fileIO     util.FileIO
}

// NewPackage returns a PackageManager for the package file filename in omsWorkdir.
func NewPackage(omsWorkdir, filename string) PackageManager {
	return &Package{
		Filename:   filename,
		OmsWorkdir: omsWorkdir,
		fileIO:     &util.FilesystemWriter{},
	}
}

// FileIO returns the FileIO interface used by the package.
func (p *Package) FileIO() util.FileIO {
	return p.fileIO
}

// GetWorkDir returns the working directory path for the package
// by joining the OmsWorkdir and the filename (without the .tar.gz extension).
func (p *Package) GetWorkDir() string {
	filename := filepath.Base(p.Filename)
	filename = strings.TrimSuffix(filename, ".tar.gz")
	filename = strings.TrimSuffix(filename, ".tgz")

	return path.Join(p.OmsWorkdir, filename)
}

// GetDependencyPath returns the full path to a dependency file within the package's deps directory.
func (p *Package) GetDependencyPath(filename string) string {
	workDir := p.GetWorkDir()
	return path.Join(workDir, DepsDir, filename)
}

// alreadyExtracted checks if the package has already been extracted to the given directory.
func (p *Package) alreadyExtracted(dir string) (bool, error) {
	if !p.fileIO.Exists(dir) {
		return false, nil
	}

	isDir, err := p.fileIO.IsDirectory(dir)
	if err != nil {
		return false, fmt.Errorf("failed to determine if %s is a folder: %w", dir, err)
	}

	return isDir, nil
}

// Extract extracts the package tar.gz file into its working directory.
// If force is true, it will overwrite existing files.
func (p *Package) Extract(force bool, verbose bool) error {
	workDir := p.GetWorkDir()

	err := os.MkdirAll(p.OmsWorkdir, 0755)
	if err != nil {
		return fmt.Errorf("failed to ensure workdir exists: %w", err)
	}

	alreadyExtracted, err := p.alreadyExtracted(workDir)
	if err != nil {
		return fmt.Errorf("failed to figure out if package %s is already extracted in %s: %w", p.Filename, workDir, err)
	}

	if alreadyExtracted && !force {
		log.Println("Skipping extraction, package already unpacked. Use force option to overwrite.")
		return nil
	}

	err = util.ExtractTarGz(p.fileIO, p.Filename, workDir, verbose)
	if err != nil {
		return fmt.Errorf("failed to extract package %s to %s: %w", p.Filename, workDir, err)
	}

	depsArchivePath := path.Join(workDir, depsTar)
	if p.fileIO.Exists(depsArchivePath) {
		depsTargetDir := path.Join(workDir, DepsDir)

		err = util.ExtractTarGz(p.fileIO, depsArchivePath, depsTargetDir, verbose)
		if err != nil {
			return fmt.Errorf("failed to extract deps.tar.gz to %s: %w", depsTargetDir, err)
		}
	}

	return nil
}

// ExtractDependency extracts a specific dependency file from the deps.tar.gz archive within the package.
func (p *Package) ExtractDependency(file string, force bool, verbose bool) error {
	err := p.Extract(force, verbose)
	if err != nil {
		return fmt.Errorf("failed to extract package: %w", err)
	}

	workDir := p.GetWorkDir()

	if p.fileIO.Exists(p.GetDependencyPath(file)) && !force {
		log.Println("Skipping extraction, dependency already unpacked. Use force option to overwrite.")
		return nil
	}

	err = util.ExtractTarGzSingleFile(p.fileIO, path.Join(workDir, "deps.tar.gz"), file, path.Join(workDir, DepsDir), verbose)
	if err != nil {
		return fmt.Errorf("failed to extract dependency %s from deps archive to %s: %w", file, workDir, err)
	}

	return nil
}

// ExtractOciImageIndex extracts and parses the OCI image index from the given image file path.
func (p *Package) ExtractOciImageIndex(imagefile string, verbose bool) (files.OCIImageIndex, error) {
	var ociImageIndex files.OCIImageIndex

	err := util.ExtractTarSingleFile(p.fileIO, imagefile, "index.json", filepath.Dir(imagefile), verbose)
	if err != nil {
		return ociImageIndex, fmt.Errorf("failed to extract index.json: %w", err)
	}

	err = ociImageIndex.ParseOCIImageConfig(imagefile)
	if err != nil {
		return ociImageIndex, fmt.Errorf("failed to parse OCI image config: %w", err)
	}

	return ociImageIndex, nil
}

// GetFullImageTag returns the full image tag of the given workspace base image.
func (p *Package) GetFullImageTag(baseimage string) (string, error) {
	return ReadPackageBaseImage(p, baseimage)
}

// ReadPackageBaseImage looks up a workspace base image by its codesphere BOM key.
// It prefers the index and falls back to the legacy BOM only when the index is absent.
func ReadPackageBaseImage(packageManager PackageManager, baseimage string) (string, error) {
	if baseimage == "" {
		return "", fmt.Errorf("baseimage not specified")
	}

	packageConfig, err := readPackageBOM(packageManager)
	if err != nil {
		return "", fmt.Errorf("failed to load package BOM: %w", err)
	}

	containerImages, err := packageConfig.GetCodesphereContainerImages()
	if err != nil {
		return "", fmt.Errorf("failed to get codesphere container images from package BOM: %w", err)
	}

	imageName, exists := containerImages[baseimage]
	if !exists {
		return "", fmt.Errorf("baseimage %s not found in package BOM", baseimage)
	}

	return imageName, nil
}

const baseimagePath = "./codesphere/images"

// GetBaseimagePath extracts the selected base image and returns its local path.
func (p *Package) GetBaseimagePath(baseimage string, force bool, verbose bool) (string, error) {
	if baseimage == "" {
		return "", fmt.Errorf("baseimage not specified")
	}

	if !strings.HasSuffix(baseimage, ".tar") {
		baseimage = baseimage + ".tar"
	}

	baseImageTarPath := path.Join(baseimagePath, baseimage)

	err := p.ExtractDependency(baseImageTarPath, force, verbose)
	if err != nil {
		return "", fmt.Errorf("failed to extract package to workdir: %w", err)
	}

	baseimagePath := p.GetDependencyPath(baseImageTarPath)

	return baseimagePath, nil
}

// GetCodesphereVersion returns the Codesphere version, read from the codesphere image tag in the package BOM.
func (p *Package) GetCodesphereVersion() (string, error) {
	bomJSON, err := bom.Parse(p.GetDependencyPath(bom.Filename))
	if err != nil {
		return "", fmt.Errorf("failed to load bom.json: %w", err)
	}

	containerImages, err := bomJSON.GetCodesphereContainerImages()
	if err != nil {
		return "", fmt.Errorf("failed to get codesphere container images from bom.json: %w", err)
	}

	containerImage := ""

	for _, image := range containerImages {
		if strings.Contains(image, ":codesphere") {
			containerImage = image
			break
		}
	}

	if containerImage == "" {
		return "", fmt.Errorf("no container images found in bom.json")
	}

	parts := strings.Split(containerImage, ":")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid image name format: %s", containerImage)
	}

	return parts[len(parts)-1], nil
}
