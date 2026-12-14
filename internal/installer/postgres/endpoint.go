// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// expose publishes the primary for the duration of a platform migration. The
// API server allocates the name and port so concurrent runs own distinct Services.
func (b *Database) expose() (*files.MigrationPostgresConfig, func() error, error) {
	primary := &corev1.Service{}
	if err := b.KubeClient.Get(b.Context, client.ObjectKey{Name: ServiceName, Namespace: Namespace}, primary); err != nil {
		return nil, nil, fmt.Errorf("get masterdata Service: %w", err)
	}

	if len(primary.Spec.Selector) == 0 {
		return nil, nil, fmt.Errorf("masterdata Service has no selector")
	}

	var pgPort corev1.ServicePort

	for _, port := range primary.Spec.Ports {
		if port.Port == files.PostgresPort {
			pgPort = corev1.ServicePort{Name: "postgres", Port: port.Port, TargetPort: port.TargetPort, Protocol: corev1.ProtocolTCP}
			break
		}
	}

	if pgPort.Port == 0 {
		return nil, nil, fmt.Errorf("masterdata Service has no PostgreSQL port")
	}

	host, err := b.nodeIP()
	if err != nil {
		return nil, nil, err
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "oms-masterdata-nodeport-", Namespace: Namespace},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: primary.Spec.Selector, Ports: []corev1.ServicePort{pgPort}},
	}
	if err := b.KubeClient.Create(b.Context, svc); err != nil {
		return nil, nil, fmt.Errorf("create temporary PostgreSQL NodePort: %w", err)
	}

	cleanup := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(b.Context), 30*time.Second)
		defer cancel()

		if err := client.IgnoreNotFound(b.KubeClient.Delete(ctx, svc)); err != nil {
			return fmt.Errorf("delete temporary PostgreSQL NodePort %s: %w", svc.Name, err)
		}

		return nil
	}

	port := svc.Spec.Ports[0].NodePort
	if port == 0 {
		return nil, nil, errors.Join(fmt.Errorf("no PostgreSQL NodePort allocated for %s", svc.Name), cleanup())
	}

	return &files.MigrationPostgresConfig{Host: host, Port: int(port), Database: DatabaseName, AltName: ServiceAddress}, cleanup, nil
}

func (b *Database) nodeIP() (string, error) {
	nodes := &corev1.NodeList{}
	if err := b.KubeClient.List(b.Context, nodes); err != nil {
		return "", fmt.Errorf("list nodes for PostgreSQL NodePort: %w", err)
	}

	for _, kind := range []corev1.NodeAddressType{corev1.NodeInternalIP, corev1.NodeExternalIP} {
		for _, node := range nodes.Items {
			for _, address := range node.Status.Addresses {
				if address.Type == kind && address.Address != "" {
					return address.Address, nil
				}
			}
		}
	}

	return "", fmt.Errorf("no node address available for PostgreSQL NodePort")
}
