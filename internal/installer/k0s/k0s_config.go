// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package k0s

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"gopkg.in/yaml.v3"
)

// Config is the k0s ClusterConfig that oms generates from an install-config.
type Config struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Metadata   Metadata `yaml:"metadata"`
	Spec       Spec     `yaml:"spec"`
}

// Metadata is the metadata of the k0s ClusterConfig.
type Metadata struct {
	Name string `yaml:"name"`
}

// Spec is the spec of the k0s ClusterConfig.
type Spec struct {
	ControllerManager *ControllerManager `yaml:"controllerManager,omitempty"`
	WorkerProfiles    []WorkerProfile    `yaml:"workerProfiles,omitempty"`
	API               *API               `yaml:"api,omitempty"`
	Network           *Network           `yaml:"network,omitempty"`
	Storage           *Storage           `yaml:"storage,omitempty"`
	Images            *Images            `yaml:"images,omitempty"`
	Telemetry         *Telemetry         `yaml:"telemetry,omitempty"`
	Konnectivity      *Konnectivity      `yaml:"konnectivity,omitempty"`
}

// WorkerProfile overrides kubelet settings for nodes using the named k0s profile.
type WorkerProfile struct {
	Name   string        `yaml:"name"`
	Values KubeletConfig `yaml:"values"`
}

// KubeletConfig contains the kubelet settings managed by OMS.
type KubeletConfig struct {
	MaxPods int32 `yaml:"maxPods"`
}

// API configures the Kubernetes API server of k0s.
type API struct {
	Address         string   `yaml:"address,omitempty"`
	ExternalAddress string   `yaml:"externalAddress,omitempty"`
	SANs            []string `yaml:"sans,omitempty"`
	Port            int      `yaml:"port,omitempty"`
}

// Network configures the cluster network of k0s.
type Network struct {
	PodCIDR       string `yaml:"podCIDR,omitempty"`
	ServiceCIDR   string `yaml:"serviceCIDR,omitempty"`
	Provider      string `yaml:"provider,omitempty"`
	ClusterDomain string `yaml:"clusterDomain,omitempty"`
}

// Storage configures the storage backend of the k0s control plane.
type Storage struct {
	Type string `yaml:"type,omitempty"`
	Etcd *Etcd  `yaml:"etcd,omitempty"`
}

// Etcd configures the etcd storage backend of k0s.
type Etcd struct {
	PeerAddress string `yaml:"peerAddress,omitempty"`
}

// Images configures how k0s pulls its system images.
type Images struct {
	DefaultPullPolicy string `yaml:"default_pull_policy,omitempty"`
}

// Telemetry configures the k0s telemetry.
type Telemetry struct {
	Enabled bool `yaml:"enabled"`
}

// Konnectivity configures the konnectivity ports of k0s.
type Konnectivity struct {
	AdminPort int `yaml:"adminPort,omitempty"`
	AgentPort int `yaml:"agentPort,omitempty"`
}

// GenerateK0sConfig generates the k0s ClusterConfig for the Codesphere-managed Kubernetes
// of the install-config.
func GenerateK0sConfig(installConfig *files.RootConfig) (*Config, error) {
	if installConfig == nil {
		return nil, fmt.Errorf("installConfig cannot be nil")
	}

	k0sConfig := &Config{
		APIVersion: "k0s.k0sproject.io/v1beta1",
		Kind:       "ClusterConfig",
		Metadata: Metadata{
			Name: fmt.Sprintf("codesphere-%s", installConfig.Datacenter.Name),
		},
		Spec: Spec{},
	}

	if installConfig.Kubernetes.ManagedByCodesphere {
		if maxPods := installConfig.Kubernetes.MaxPods; maxPods != nil {
			if *maxPods < 1 {
				return nil, fmt.Errorf("kubernetes.maxPods must be positive")
			}

			k0sConfig.Spec.WorkerProfiles = []WorkerProfile{{
				Name:   "default",
				Values: KubeletConfig{MaxPods: *maxPods},
			}}
		}

		if len(installConfig.Kubernetes.ControlPlanes) > 0 {
			firstControlPlaneIP := installConfig.Kubernetes.ControlPlanes[0].IPAddress

			sans := make([]string, 0, len(installConfig.Kubernetes.ControlPlanes)+1)
			for _, cp := range installConfig.Kubernetes.ControlPlanes {
				sans = append(sans, cp.IPAddress)
			}

			if installConfig.Kubernetes.APIServerHost != "" {
				sans = append(sans, installConfig.Kubernetes.APIServerHost)
			}

			k0sConfig.Spec.API = &API{
				Address:         firstControlPlaneIP,
				ExternalAddress: installConfig.Kubernetes.APIServerHost,
				SANs:            sans,
				Port:            6443,
			}

			k0sConfig.Spec.Storage = &Storage{
				Type: "etcd",
				Etcd: &Etcd{
					PeerAddress: firstControlPlaneIP,
				},
			}
		}

		podCIDR, serviceCIDR := installConfig.Kubernetes.CIDRs()
		if mask := installConfig.Kubernetes.NodeCIDRMaskSize; mask != nil {
			if err := validateNodeMask(*mask, podCIDR); err != nil {
				return nil, fmt.Errorf("kubernetes.nodeCidrMaskSize: %w", err)
			}

			k0sConfig.Spec.ControllerManager = controllerManagerWithMask(*mask)
		}

		k0sConfig.Spec.Network = &Network{
			Provider:      "calico",
			PodCIDR:       podCIDR,
			ServiceCIDR:   serviceCIDR,
			ClusterDomain: "cluster.local",
		}

		k0sConfig.Spec.Images = &Images{
			DefaultPullPolicy: "IfNotPresent",
		}

		k0sConfig.Spec.Telemetry = &Telemetry{
			Enabled: false,
		}

		k0sConfig.Spec.Konnectivity = &Konnectivity{
			AdminPort: 8133,
			AgentPort: 8132,
		}
	}

	return k0sConfig, nil
}

// Marshal serializes the k0s config to YAML.
func (c *Config) Marshal() ([]byte, error) {
	data, err := yaml.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal k0s config: %w", err)
	}

	return data, nil
}

// Unmarshal deserializes YAML to a k0s config.
func (c *Config) Unmarshal(data []byte) error {
	if err := yaml.Unmarshal(data, c); err != nil {
		return fmt.Errorf("failed to unmarshal k0s config: %w", err)
	}

	return nil
}
