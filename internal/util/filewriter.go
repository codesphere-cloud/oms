// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"
	"log"
	"os"
)

// FileIO abstracts file system access so it can be mocked in tests.
//
//mockery:generate: true
type FileIO interface {
	Create(filename string) (*os.File, error)
	Open(filename string) (*os.File, error)
	OpenAppend(filename string) (*os.File, error)
	Exists(filename string) bool
	IsDirectory(filename string) (bool, error)
	MkdirAll(path string, perm os.FileMode) error
	OpenFile(name string, flag int, perm os.FileMode) (*os.File, error)
	WriteFile(filename string, data []byte, perm os.FileMode) error
	ReadDir(dirname string) ([]os.DirEntry, error)
	ReadFile(filename string) ([]byte, error)
	CreateAndWrite(filePath string, data []byte, fileType string) error
	CreateTemp(dir, pattern string) (string, error)
	Rename(oldPath, newPath string) error
	Remove(path string) error
	Chmod(name string, mode os.FileMode) error
}

// FilesystemWriter implements FileIO on the local file system.
type FilesystemWriter struct{}

// NewFilesystemWriter creates a FilesystemWriter.
func NewFilesystemWriter() *FilesystemWriter {
	return &FilesystemWriter{}
}

// Create creates or truncates the named file.
func (fs *FilesystemWriter) Create(filename string) (*os.File, error) {
	file, err := os.Create(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to create file: %w", err)
	}

	return file, nil
}

// CreateAndWrite creates the file at filePath, writes data to it and logs the created file with its type.
func (fs *FilesystemWriter) CreateAndWrite(filePath string, data []byte, fileType string) error {
	file, err := fs.Create(filePath)
	if err != nil {
		return fmt.Errorf("failed to create %s file at %q: %w", fileType, filePath, err)
	}
	defer CloseFileIgnoreError(file)

	if _, err = file.Write(data); err != nil {
		return fmt.Errorf("failed to write %s file at %q: %w", fileType, filePath, err)
	}

	log.Printf("\n%s file created: %s", fileType, filePath)

	return nil
}

// CreateTemp creates an empty temporary file in dir and returns its path.
func (fs *FilesystemWriter) CreateTemp(dir, pattern string) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("failed to create temporary file: %w", err)
	}

	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("failed to close temporary file %q: %w", path, err)
	}

	return path, nil
}

// Rename moves oldPath to newPath.
func (fs *FilesystemWriter) Rename(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("failed to rename file: %w", err)
	}

	return nil
}

// Open opens the named file for reading.
func (fs *FilesystemWriter) Open(filename string) (*os.File, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}

	return file, nil
}

// OpenAppend opens an existing file for appending.
func (fs *FilesystemWriter) OpenAppend(filename string) (*os.File, error) {
	file, err := os.OpenFile(filename, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open file for appending: %w", err)
	}

	return file, nil
}

// Exists reports whether the path can be stat'ed.
func (fs *FilesystemWriter) Exists(path string) bool {
	_, err := os.Stat(path)
	if err != nil {
		// stat failed, assume file doesn't exist
		return false
	}

	return true
}

// IsDirectory reports whether the path is a directory.
func (fs *FilesystemWriter) IsDirectory(path string) (bool, error) {
	fileInfo, err := os.Stat(path)
	if err != nil {
		return false, fmt.Errorf("failed to stat path: %w", err)
	}

	return fileInfo.IsDir(), nil
}

// MkdirAll creates the directory and any missing parents.
func (fs *FilesystemWriter) MkdirAll(path string, perm os.FileMode) error {
	if err := os.MkdirAll(path, perm); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	return nil
}

// OpenFile opens the named file with the given flags and permissions.
func (fs *FilesystemWriter) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	file, err := os.OpenFile(name, flag, perm)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}

	return file, nil
}

// WriteFile writes data to the named file, creating it if necessary.
func (fs *FilesystemWriter) WriteFile(filename string, data []byte, perm os.FileMode) error {
	if err := os.WriteFile(filename, data, perm); err != nil {
		return fmt.Errorf("failed to write file: %w", err)
	}

	return nil
}

// ReadDir returns the entries of the named directory.
func (fs *FilesystemWriter) ReadDir(dirname string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dirname)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory: %w", err)
	}

	return entries, nil
}

// ReadFile returns the contents of the named file.
func (fs *FilesystemWriter) ReadFile(filename string) ([]byte, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	return data, nil
}

// Remove deletes the named file or empty directory.
func (fs *FilesystemWriter) Remove(path string) error {
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("failed to remove path: %w", err)
	}

	return nil
}

// Chmod changes the mode of the named file.
func (fs *FilesystemWriter) Chmod(name string, mode os.FileMode) error {
	if err := os.Chmod(name, mode); err != nil {
		return fmt.Errorf("failed to change file mode: %w", err)
	}

	return nil
}

// ClosableFile is anything that can be closed.
type ClosableFile interface {
	Close() error
}

// CloseFileIgnoreError closes the file and ignores the error. This function is to be used with defer only.
func CloseFileIgnoreError(f ClosableFile) {
	_ = f.Close()
}
