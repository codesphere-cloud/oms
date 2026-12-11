// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package testing provides Gomega helpers shared by tests.
package testing

import (
	"github.com/onsi/gomega"
)

// MustMap asserts that value is a map[string]T and returns it.
func MustMap[T any](value any) map[string]T {
	result, ok := value.(map[string]T)
	gomega.Expect(ok).To(gomega.BeTrue(), "expected map[string]%T, got %T", *new(T), value)

	return result
}

// AssertZeroRequests asserts that the resource requests set cpu and memory to "0".
func AssertZeroRequests(value any) {
	requests := MustMap[string](value)
	gomega.Expect(requests).To(gomega.HaveKeyWithValue("cpu", "0"))
	gomega.Expect(requests).To(gomega.HaveKeyWithValue("memory", "0"))
}
