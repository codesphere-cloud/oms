// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps

import (
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/util"
)

// PublicGateway is the key of the public-gateway chart under `applications` in the pc-applications
// values. It is also the Helm release name, the same one the PC installer used, so ArgoCD adopts the
// resources of an installation the PC installer set up.
const PublicGateway = "public-gateway"

// publicGatewayTLSSecretName is the secret of the workspace dev domain certificate.
const publicGatewayTLSSecretName = "workspace-reverse-proxy-tls"

// registryPullSecretName is the pull secret cluster-config creates in the Codesphere namespaces.
const registryPullSecretName = "docker-regcred"

// PublicGatewayPcAppsValues hands public-gateway to ArgoCD for packages whose PC installer no longer
// installs it, which is the case when the package BOM has no public-gateway chart. For older packages
// it returns nil: the PC installer installs the chart and the application stays off, its
// pc-applications default.
//
// The values reproduce what the PC installer rendered (PublicGatewayComponent in
// codesphere-monorepo packages/script-lib/src/ts/private-cloud/cluster.ts and the chart's
// values-private-cloud.yaml), so the handover changes nothing in the cluster but the
// workspace-reverse-proxy pull secret the installer listed twice. Images are the chart defaults,
// like for the other pc-applications. cluster.publicGateway.override is merged last.
//
// When the set-up-cluster step is skipped, the application is turned off like the charts in
// InstallerChartsPcAppsValues. ArgoCD then deletes the Application but none of its resources.
func PublicGatewayPcAppsValues(config *files.RootConfig, packageBOM *bom.Config, skipSteps []string) files.ChartValues {
	if packageBOM == nil {
		return nil
	}

	if _, legacy := packageBOM.GetChart(PublicGateway); legacy {
		return nil
	}

	if installer.IsStepSkipped(*config, skipSteps, installer.SetUpClusterStep) {
		return publicGatewayApplication(files.ChartValues{"enabled": false})
	}

	return publicGatewayApplication(files.ChartValues{
		"enabled":      true,
		"valuesObject": util.DeepMergeMaps(publicGatewayValues(config), config.Cluster.PublicGateway.Override),
	})
}

func publicGatewayApplication(app files.ChartValues) files.ChartValues {
	return files.ChartValues{"applications": files.ChartValues{PublicGateway: app}}
}

func publicGatewayValues(config *files.RootConfig) files.ChartValues {
	gatewayConf := config.Cluster.PublicGateway
	wildcard := "*." + config.Codesphere.WorkspaceHostingBaseDomain

	// The PC installer left a field out when the config does not set it, so the chart default applies.
	service := files.ChartValues{}
	if gatewayConf.ServiceType != "" {
		service["type"] = gatewayConf.ServiceType
	}

	if gatewayConf.Annotations != nil {
		// map[string]any, so that an override merges into the annotations.
		annotations := files.ChartValues{}
		for key, value := range gatewayConf.Annotations {
			annotations[key] = value
		}

		service["annotations"] = annotations
	}

	proxy := files.ChartValues{
		"imagePullSecrets": publicGatewayPullSecrets(config),
		"service":          service,
	}
	if gatewayConf.IPAddresses != nil {
		proxy["externalIPs"] = gatewayConf.IPAddresses
	}

	return files.ChartValues{
		"gateway": files.ChartValues{
			// The chart renders the external Service `public-gateway-controller` pointing at the
			// proxy, which keeps its LoadBalancer IP. Envoy's own Service is ClusterIP.
			"overrideIngressNginxService": true,
			"proxy":                       proxy,
		},
		"workspacesDevGateway": files.ChartValues{
			"host": files.ChartValues{
				"name":          wildcard,
				"tlsSecretName": publicGatewayTLSSecretName,
			},
			"extraHosts": []any{},
		},
		"nginx": files.ChartValues{
			// Only feeds the workspace-reverse-proxy-tls certificate.
			"ingress": files.ChartValues{
				"issuer":   publicGatewayCertIssuer(config),
				"hostname": wildcard,
			},
			"extraEnvVars": workspaceReverseProxyEnv(config),
			// values-private-cloud.yaml of the chart.
			"resources": files.ChartValues{
				"requests": files.ChartValues{"cpu": "400m", "memory": "256Mi"},
				"limits":   files.ChartValues{"cpu": "1000m", "memory": "256Mi"},
			},
		},
	}
}

// publicGatewayPullSecrets mirrors the PC installer, which set the pull secret only with a registry.
func publicGatewayPullSecrets(config *files.RootConfig) []any {
	if config.Registry == nil || config.Registry.Server == "" {
		return []any{}
	}

	return []any{files.ChartValues{"name": registryPullSecretName}}
}

// publicGatewayCertIssuer is the ClusterIssuer of the certificate, named after the issuer type.
func publicGatewayCertIssuer(config *files.RootConfig) string {
	if issuer := config.Codesphere.CertIssuer; issuer != nil && issuer.Type != "" {
		return string(issuer.Type)
	}

	return string(files.CertIssuerTypeSelfSigned)
}

// workspaceReverseProxyEnv are the env vars the ws-reverse-proxy image renders its nginx server
// blocks from.
func workspaceReverseProxyEnv(config *files.RootConfig) []any {
	return []any{
		// Embedded into the server_name regexes.
		envVar("DOMAIN_NAME", strings.ReplaceAll(config.Codesphere.WorkspaceHostingBaseDomain, ".", `\.`)),
		envVar("PLATFORM_DOMAIN", config.Codesphere.Domain),
		envVar("ERROR_PAGE_SERVER_HOSTNAME", "error-page-server"),
		envVar("IDE_SERVICE_HOSTNAME", "ide-service"),
		// Sizes worker_processes. Rounded up to whole cores.
		files.ChartValues{
			"name": "CPU_LIMIT",
			"valueFrom": files.ChartValues{
				"resourceFieldRef": files.ChartValues{"resource": "limits.cpu", "divisor": "1"},
			},
		},
	}
}

func envVar(name, value string) files.ChartValues {
	return files.ChartValues{"name": name, "value": value}
}
