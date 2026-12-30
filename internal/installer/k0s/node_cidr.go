// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"

	"github.com/codesphere-cloud/oms/internal/util"
)

const (
	// DefaultNodeCIDRMaskSize is the IPv4 per-node prefix length used by k0s.
	DefaultNodeCIDRMaskSize = 24
	singleNodePodCIDR       = "10.244.0.0/16"
	singleNodeConfigPath    = "/etc/k0s/k0s.yaml"
)

// ControllerManager holds overrides applied after k0s sets its controller defaults.
type ControllerManager struct {
	ExtraArgs map[string]string `yaml:"extraArgs"`
}

func controllerManagerWithMask(mask int) *ControllerManager {
	return &ControllerManager{ExtraArgs: map[string]string{"node-cidr-mask-size": strconv.Itoa(mask)}}
}

// ValidateSingleNodeMask checks the prefix against the single-node k0s pod range.
func ValidateSingleNodeMask(mask int) error {
	return validateNodeMask(mask, singleNodePodCIDR)
}

func validateNodeMask(mask int, podCIDR string) error {
	prefix, err := netip.ParsePrefix(podCIDR)
	if err != nil || !prefix.Addr().Is4() {
		return fmt.Errorf("expected an IPv4 pod CIDR, got %q", podCIDR)
	}

	// Leave room for network, gateway and broadcast addresses.
	if mask < prefix.Bits() || mask > 30 {
		return fmt.Errorf("prefix /%d must fit in %s and leave usable pod addresses (maximum /30)", mask, podCIDR)
	}

	return nil
}

// ConfigureSingleNodeMask supplies a minimal cluster config before the first
// controller start. k0s merges this file with its single-node defaults.
func ConfigureSingleNodeMask(files util.FileIO, mask int) error {
	if mask == DefaultNodeCIDRMaskSize {
		return nil
	}

	if err := ValidateSingleNodeMask(mask); err != nil {
		return err
	}

	cfg := Config{
		APIVersion: "k0s.k0sproject.io/v1beta1",
		Kind:       "ClusterConfig",
		Metadata:   Metadata{Name: "k0s"},
		Spec:       Spec{ControllerManager: controllerManagerWithMask(mask)},
	}

	data, err := cfg.Marshal()
	if err != nil {
		return err
	}

	if err := files.MkdirAll(filepath.Dir(singleNodeConfigPath), 0755); err != nil {
		return fmt.Errorf("create k0s config directory: %w", err)
	}

	// A retry can encounter our file if the earlier service installation failed.
	f, err := files.OpenFile(singleNodeConfigPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) {
		existing, readErr := files.ReadFile(singleNodeConfigPath)
		if readErr != nil {
			return fmt.Errorf("read existing k0s config: %w", readErr)
		}

		if !bytes.Equal(existing, data) {
			return fmt.Errorf("refusing to overwrite existing %s, configure node-cidr-mask-size there instead", singleNodeConfigPath)
		}

		return nil
	}

	if err != nil {
		return fmt.Errorf("create k0s config: %w", err)
	}

	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return fmt.Errorf("write k0s config: %w", errors.Join(err, files.Remove(singleNodeConfigPath)))
	}

	return nil
}
