// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// EditYAMLMapping edits a YAML mapping while retaining fields outside the update.
func EditYAMLMapping(path string, edit func(map[string]any) map[string]any) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read YAML %s: %w", path, err)
	}

	values := map[string]any{}

	err = yaml.Unmarshal(data, &values)
	if err != nil {
		return nil, fmt.Errorf("parse YAML %s: %w", path, err)
	}

	if values == nil {
		values = map[string]any{}
	}

	data, err = yaml.Marshal(edit(values))
	if err != nil {
		return nil, fmt.Errorf("encode YAML %s: %w", path, err)
	}

	err = os.WriteFile(path, data, 0600)
	if err != nil {
		return nil, fmt.Errorf("write YAML %s: %w", path, err)
	}

	return data, nil
}
