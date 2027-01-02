// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"bytes"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Local CSI chart", func() {
	It("sets the NFS export host path without changing the CSI driver mounts", func() {
		chart := installer.LocalCSIChart("example.com/charts", files.DeploymentStorageConfig{
			LocalPath: "/mnt/codesphere",
		}, false)
		manifest, err := chart.PostRender(bytes.NewBufferString(`---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: csi-nfs-node
spec:
  template:
    spec:
      volumes:
      - name: kubelet-dir
        hostPath:
          path: /var/lib/kubelet
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: local-csi-provisioner-nfs-server
spec:
  template:
    spec:
      volumes:
      - name: export-volume
        hostPath:
          path: /var/lib/local-csi-provisioner
          type: DirectoryOrCreate
`))
		Expect(err).NotTo(HaveOccurred())
		Expect(manifest.String()).To(ContainSubstring("path: /mnt/codesphere"))
		Expect(manifest.String()).To(ContainSubstring("type: DirectoryOrCreate"))
		Expect(manifest.String()).To(ContainSubstring("path: /var/lib/kubelet"))
	})
})
