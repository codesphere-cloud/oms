// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

// IgnoreError calls fn and discards its error. Use it with defer for cleanup calls such as Close.
func IgnoreError(fn func() error) {
	_ = fn()
}
