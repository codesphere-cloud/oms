// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import (
	"context"
	"fmt"
	"log"
	"strings"

	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// WaitForGatewayCRDs waits for API definitions, rather than controllers whose
// startup depends on PriorityClasses created later by cluster setup.
func (i *AppInstaller) WaitForGatewayCRDs(ctx context.Context) error {
	gateway := i.cfg.Config.Cluster.Gateway.GatewayAPI

	publicGateway := i.cfg.Config.Cluster.PublicGateway.GatewayAPI
	if gateway != nil && !gateway.Enabled && publicGateway != nil && !publicGateway.Enabled {
		return nil
	}

	if i.cfg.HelmClient == nil {
		return fmt.Errorf("helm client is required to wait for Gateway CRDs")
	}

	names := []string{
		"gatewayclasses.gateway.networking.k8s.io",
		"gateways.gateway.networking.k8s.io",
		"httproutes.gateway.networking.k8s.io",
		"envoyproxies.gateway.envoyproxy.io",
	}
	log.Printf("Waiting for Gateway CRDs to be ready: %v", names)

	if err := i.cfg.HelmClient.WaitForResources(ctx, "apiextensions.k8s.io/v1", "CustomResourceDefinition", names, applicationReadyTimeout); err != nil {
		// The CRDs come from Applications that pc-applications deploys, so its state usually
		// names the cause.
		return fmt.Errorf("waiting for Gateway CRDs (ArgoCD Application %q: %s): %w",
			pcAppsName, describeApplication(ctx, i.cfg.KubeClient, pcAppsName), err)
	}

	return nil
}

// describeApplication summarizes an Application's sync, health and last operation for an error
// message. It never fails: a state that cannot be read is described instead.
func describeApplication(ctx context.Context, kubeClient client.Client, name string) string {
	if kubeClient == nil {
		return "state unknown"
	}

	app := &argov1alpha1.Application{}
	if err := kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: DefaultNamespace}, app); err != nil {
		return fmt.Sprintf("state unknown: %v", err)
	}

	parts := []string{
		fmt.Sprintf("sync=%q", app.Status.Sync.Status),
		fmt.Sprintf("health=%q", app.Status.Health.Status),
	}

	if op := app.Status.OperationState; op != nil {
		parts = append(parts, fmt.Sprintf("operation=%q", op.Phase))
		if op.Message != "" {
			parts = append(parts, fmt.Sprintf("operation message=%q", op.Message))
		}
	}

	for _, condition := range app.Status.Conditions {
		parts = append(parts, fmt.Sprintf("%s=%q", condition.Type, condition.Message))
	}

	return strings.Join(parts, ", ")
}
