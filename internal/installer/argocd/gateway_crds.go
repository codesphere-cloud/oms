// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import "context"

// WaitForGatewayCRDs waits for API definitions, rather than controllers whose
// startup depends on PriorityClasses created later by cluster setup.
func (i *AppInstaller) WaitForGatewayCRDs(ctx context.Context) error {
	gateway := i.cfg.Config.Cluster.Gateway.GatewayAPI

	publicGateway := i.cfg.Config.Cluster.PublicGateway.GatewayAPI
	if gateway != nil && !gateway.Enabled && publicGateway != nil && !publicGateway.Enabled {
		return nil
	}

	return i.waitForCRDs(ctx, "Gateway",
		"gatewayclasses.gateway.networking.k8s.io",
		"gateways.gateway.networking.k8s.io",
		"httproutes.gateway.networking.k8s.io",
		"envoyproxies.gateway.envoyproxy.io",
	)
}
