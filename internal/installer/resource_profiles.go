// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
)

// ResourceProfile names a set of resource settings that ApplyResourceProfile applies to a config.
type ResourceProfile string

const (
	// ResourceProfileNoRequests removes the resource requests of the Codesphere services.
	ResourceProfileNoRequests ResourceProfile = "noRequests"
	// ResourceProfileNoRequestsSingleReplica is ResourceProfileNoRequests with a
	// single replica for the Codesphere services, for setups with a single node.
	ResourceProfileNoRequestsSingleReplica ResourceProfile = "noRequestsSingleReplica"
)

// ApplyResourceProfile mutates a RootConfig in-place to apply the requested
// resource profile overrides.
func ApplyResourceProfile(config *files.RootConfig, profile ResourceProfile) error {
	if config == nil {
		return fmt.Errorf("root config is nil")
	}

	switch profile {
	case ResourceProfileNoRequests:
		applyNoRequestsProfile(config, 2)
		return nil
	case ResourceProfileNoRequestsSingleReplica:
		applyNoRequestsProfile(config, 1)
		return nil
	default:
		return fmt.Errorf("unsupported resource profile %q", profile)
	}
}

// applyNoRequestsProfile zeroes resource requests and sets serviceReplicas for
// the Codesphere services that run more than one replica by default.
func applyNoRequestsProfile(config *files.RootConfig, serviceReplicas int) {
	if config.Cluster.CertManager == nil {
		config.Cluster.CertManager = &files.CertManagerConfig{}
	}

	config.Cluster.CertManager.Override = util.DeepMergeMaps(config.Cluster.CertManager.Override, map[string]any{
		"cert-manager": map[string]any{
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
			"cainjector": map[string]any{
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
			"webhook": map[string]any{
				"replicaCount": 1,
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
			"startupapicheck": map[string]any{
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
		},
	})

	if config.Cluster.TrustManager == nil {
		config.Cluster.TrustManager = &files.TrustManagerConfig{}
	}

	config.Cluster.TrustManager.Override = util.DeepMergeMaps(config.Cluster.TrustManager.Override, map[string]any{
		"trust-manager": map[string]any{
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	if config.Cluster.Monitoring == nil {
		config.Cluster.Monitoring = &files.MonitoringConfig{}
	}

	if config.Cluster.Monitoring.Prometheus == nil {
		config.Cluster.Monitoring.Prometheus = &files.PrometheusConfig{}
	}

	config.Cluster.Monitoring.Prometheus.Override = util.DeepMergeMaps(config.Cluster.Monitoring.Prometheus.Override, map[string]any{
		"kube-prometheus-stack": map[string]any{
			"prometheusOperator": map[string]any{
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
			"prometheus": map[string]any{
				"prometheusSpec": map[string]any{
					"resources": map[string]any{
						"requests": zeroRequests(),
					},
				},
			},
			"prometheus-node-exporter": map[string]any{
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
			"kube-state-metrics": map[string]any{
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
		},
	})

	if config.Cluster.Monitoring.BlackboxExporter == nil {
		config.Cluster.Monitoring.BlackboxExporter = &files.BlackboxExporterConfig{}
	}

	config.Cluster.Monitoring.BlackboxExporter.Override = util.DeepMergeMaps(config.Cluster.Monitoring.BlackboxExporter.Override, map[string]any{
		"prometheus-blackbox-exporter": map[string]any{
			"replicas": 1,
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	if config.Cluster.Monitoring.Loki == nil {
		config.Cluster.Monitoring.Loki = &files.LokiConfig{}
	}

	config.Cluster.Monitoring.Loki.Override = util.DeepMergeMaps(config.Cluster.Monitoring.Loki.Override, map[string]any{
		"loki": map[string]any{
			"read":         minimalResourceValues(),
			"write":        minimalResourceValues(),
			"backend":      minimalResourceValues(),
			"resultsCache": minimalResourceValues(),
			"chunksCache":  minimalResourceValues(),
			"canary":       minimalResourceValues(),
			"gateway":      minimalResourceValues(),
		},
	})

	if config.Cluster.Monitoring.PushGateway == nil {
		config.Cluster.Monitoring.PushGateway = &files.PushGatewayConfig{}
	}

	config.Cluster.Monitoring.PushGateway.Override = util.DeepMergeMaps(config.Cluster.Monitoring.PushGateway.Override, map[string]any{
		"prometheus-pushgateway": map[string]any{
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	config.Cluster.Gateway.Override = util.DeepMergeMaps(config.Cluster.Gateway.Override, map[string]any{
		"ingress-nginx": map[string]any{
			"controller": map[string]any{
				"replicaCount": 1,
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
		},
	})

	config.Cluster.PublicGateway.Override = util.DeepMergeMaps(config.Cluster.PublicGateway.Override, map[string]any{
		"ingress-nginx": map[string]any{
			"controller": map[string]any{
				"replicaCount": 1,
				"resources": map[string]any{
					"requests": zeroRequests(),
				},
			},
		},
		"nginx": map[string]any{
			"replicaCount": 1,
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	// The PC installer installs an unset component, so creating one to hold the
	// override must not disable it.
	if config.Cluster.PgOperator == nil {
		config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: true}
	}

	config.Cluster.PgOperator.Override = util.DeepMergeMaps(config.Cluster.PgOperator.Override, map[string]any{
		"cloudnative-pg": map[string]any{
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	if config.Cluster.RgwLoadBalancer == nil {
		config.Cluster.RgwLoadBalancer = &files.RgwLoadBalancerConfig{Enabled: new(false)}
	}

	config.Cluster.RgwLoadBalancer.Override = util.DeepMergeMaps(config.Cluster.RgwLoadBalancer.Override, map[string]any{
		"replicas": 1,
	})

	if config.ManagedServiceBackends == nil {
		config.ManagedServiceBackends = &files.ManagedServiceBackendsConfig{}
	}

	if config.ManagedServiceBackends.BarmanCloudPlugin == nil {
		config.ManagedServiceBackends.BarmanCloudPlugin = &files.BarmanCloudPluginConfig{Enabled: true}
	}

	config.ManagedServiceBackends.BarmanCloudPlugin.Override = util.DeepMergeMaps(config.ManagedServiceBackends.BarmanCloudPlugin.Override, map[string]any{
		"plugin-barman-cloud": map[string]any{
			"resources": map[string]any{
				"requests": zeroRequests(),
			},
		},
	})

	if config.ManagedServiceBackends.Postgres == nil {
		config.ManagedServiceBackends.Postgres = &files.PgManagedServiceConfig{}
	}

	config.ManagedServiceBackends.Postgres.Override = util.DeepMergeMaps(config.ManagedServiceBackends.Postgres.Override, map[string]any{
		"replicas": 1,
		"resources": map[string]any{
			"requests": zeroRequests(),
		},
	})

	if config.ManagedServiceBackends.S3 == nil {
		config.ManagedServiceBackends.S3 = &files.S3ManagedServiceConfig{}
	}

	config.ManagedServiceBackends.S3.Override = util.DeepMergeMaps(config.ManagedServiceBackends.S3.Override, map[string]any{
		"replicas": 1,
		"resources": map[string]any{
			"requests": zeroRequests(),
		},
	})

	serviceProfiles := map[string]any{}
	for _, serviceName := range []string{
		"auth_service",
		"deployment_service",
		"error_page_server",
		"ide_frontend",
		"ide_service",
		"marketplace",
		"payment_service",
		"public_api_service",
		"team_service",
		"vm_vnc_proxy",
		"website",
		"workspace_proxy",
		"workspace_service",
	} {
		serviceProfiles[serviceName] = map[string]any{
			"replicas": 1,
			"requests": zeroRequests(),
		}
	}

	serviceProfiles["deployment_service"].(map[string]any)["replicas"] = serviceReplicas
	serviceProfiles["public_api_service"].(map[string]any)["replicas"] = serviceReplicas
	serviceProfiles["team_service"].(map[string]any)["replicas"] = serviceReplicas
	serviceProfiles["workspace_service"].(map[string]any)["replicas"] = serviceReplicas
	serviceProfiles["auth_service"].(map[string]any)["replicas"] = serviceReplicas

	serviceProfiles["error_page_server"].(map[string]any)["proxy"] = map[string]any{
		"replicas": 1,
		"requests": zeroRequests(),
	}

	if config.Codesphere.Override == nil {
		config.Codesphere.Override = map[string]any{}
	}

	config.Codesphere.Override = util.DeepMergeMaps(config.Codesphere.Override, map[string]any{
		"global": map[string]any{
			"services": serviceProfiles,
			"frontendGateway": map[string]any{
				"replicas": 1,
				"requests": zeroRequests(),
			},
			"otel": map[string]any{
				"replicas": 1,
				"requests": zeroRequests(),
			},
			"underprovisionFactors": map[string]string{
				"cpu":    "0.01",
				"memory": "0.01",
			},
		},
	})
}

// zeroRequests keeps zero quantities truthy in conditional Helm templates.
// Omitting a request lets Kubernetes default it to the corresponding limit.
func zeroRequests() map[string]string {
	return map[string]string{
		"cpu":    "0",
		"memory": "0",
	}
}

func minimalResourceValues() map[string]any {
	return map[string]any{
		"replicas": 1,
		"resources": map[string]any{
			"requests": zeroRequests(),
		},
	}
}
