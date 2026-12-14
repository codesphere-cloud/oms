// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

// Truncate shortens s to at most maxLen runes, replacing the end with "..." when it is cut.
func Truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}

	return string(runes[:maxLen-3]) + "..."
}
