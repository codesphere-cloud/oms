// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import (
	"context"
	"fmt"
	"log"
)

// WaitForExternalRookCRDs waits for the Rook CRDs of an external Ceph cluster. pc-applications
// deploys the Rook operator, which brings the CRDs, through an ArgoCD sync that finishes on its own
// time, while the cluster setup right after it creates a CephCluster.
func (i *AppInstaller) WaitForExternalRookCRDs(ctx context.Context) error {
	if !i.cfg.Config.UsesExternalRook() {
		return nil
	}

	if i.cfg.HelmClient == nil {
		return fmt.Errorf("helm client is required to wait for Rook CRDs")
	}

	names := []string{"cephclusters.ceph.rook.io"}
	log.Printf("Waiting for Rook CRDs to be ready: %v", names)

	if err := i.cfg.HelmClient.WaitForResources(ctx, "apiextensions.k8s.io/v1", "CustomResourceDefinition", names, applicationReadyTimeout); err != nil {
		return fmt.Errorf("waiting for Rook CRDs: %w", err)
	}

	return nil
}
