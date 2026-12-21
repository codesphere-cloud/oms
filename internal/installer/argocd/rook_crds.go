// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package argocd

import "context"

// WaitForExternalRookCRDs waits for the Rook CRDs of an external Ceph cluster. pc-applications
// deploys the Rook operator, which brings the CRDs, through an ArgoCD sync that finishes on its own
// time, while the cluster setup right after it creates a CephCluster.
func (i *AppInstaller) WaitForExternalRookCRDs(ctx context.Context) error {
	if !i.cfg.Config.UsesExternalRook() {
		return nil
	}

	return i.waitForCRDs(ctx, "Rook", "cephclusters.ceph.rook.io")
}
