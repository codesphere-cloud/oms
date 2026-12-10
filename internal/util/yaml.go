// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// EditYAMLMapping edits a YAML mapping while retaining fields outside the update.
func EditYAMLMapping(path string, edit func(map[string]any)) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read YAML %s: %w", path, err)
	}

	values := map[string]any{}
	if err := yaml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("parse YAML %s: %w", path, err)
	}

	if values == nil {
		values = map[string]any{}
	}

	edit(values)

	data, err = yaml.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode YAML %s: %w", path, err)
	}

	if err := os.WriteFile(path, data, 0600); err != nil {
		return nil, fmt.Errorf("write YAML %s: %w", path, err)
	}

	return data, nil
}

// ChildMapping returns nested YAML mappings, creating missing mappings along the path.
func ChildMapping(parent map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		child, ok := parent[key].(map[string]any)
		if !ok || child == nil {
			child = map[string]any{}
			parent[key] = child
		}

		parent = child
	}

	return parent
}
