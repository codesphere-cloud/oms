// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer"
	rookcephv1 "github.com/rook/rook/pkg/apis/ceph.rook.io/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	rookNamespace           = "rook-ceph"
	rookClusterName         = "rook-ceph"
	rookCephImage           = "quay.io/ceph/ceph:v19.2.4"
	rookCephDataDirHostPath = "/var/lib/rook"

	cephBlockPoolName             = "codesphere-rbd"
	cephStorageClassName          = "codesphere-rbd"
	cephRBDProvisionerName        = "rook-ceph.rbd.csi.ceph.com"
	defaultStorageClassAnnotation = "storageclass.kubernetes.io/is-default-class"
	legacyDefaultClassAnnotation  = "storageclass.beta.kubernetes.io/is-default-class"
)

// csiResourceEntry represents a single container resource definition for Rook CSI drivers.
type csiResourceEntry struct {
	Name     string                 `json:"name"`
	Resource map[string]interface{} `json:"resource"`
}

// buildRookHelmValues constructs the Helm values for the Rook operator chart.
// It configures the operator and CSI drivers without resource requests
// but preserves the default memory limits for each container.
//
// Config is based on https://github.com/rook/rook/blob/master/deploy/charts/rook-ceph/values.yaml#L233
func (b *Bootstrapper) buildRookHelmValues() (map[string]interface{}, error) {
	limitOnly := func(memory string) map[string]interface{} {
		return map[string]interface{}{
			"limits":   map[string]string{"memory": memory},
			"requests": map[string]string{"cpu": "0", "memory": "0"},
		}
	}

	marshalCSIResources := func(entries []csiResourceEntry) (string, error) {
		b, err := json.Marshal(entries)
		if err != nil {
			return "", fmt.Errorf("failed to marshal CSI resources: %w", err)
		}

		return string(b), nil
	}

	rbdProvisioner, err := marshalCSIResources([]csiResourceEntry{
		{"csi-provisioner", limitOnly("256Mi")},
		{"csi-resizer", limitOnly("256Mi")},
		{"csi-attacher", limitOnly("256Mi")},
		{"csi-snapshotter", limitOnly("256Mi")},
		{"csi-rbdplugin", limitOnly("1Gi")},
		{"liveness-prometheus", limitOnly("256Mi")},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal csiRBDProvisionerResource: %w", err)
	}

	rbdPlugin, err := marshalCSIResources([]csiResourceEntry{
		{"driver-registrar", limitOnly("256Mi")},
		{"csi-rbdplugin", limitOnly("1Gi")},
		{"liveness-prometheus", limitOnly("256Mi")},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal csiRBDPluginResource: %w", err)
	}

	cephfsProvisioner, err := marshalCSIResources([]csiResourceEntry{
		{"csi-provisioner", limitOnly("256Mi")},
		{"csi-resizer", limitOnly("256Mi")},
		{"csi-attacher", limitOnly("256Mi")},
		{"csi-snapshotter", limitOnly("256Mi")},
		{"csi-cephfsplugin", limitOnly("1Gi")},
		{"liveness-prometheus", limitOnly("256Mi")},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal csiCephFSProvisionerResource: %w", err)
	}

	cephfsPlugin, err := marshalCSIResources([]csiResourceEntry{
		{"driver-registrar", limitOnly("256Mi")},
		{"csi-cephfsplugin", limitOnly("1Gi")},
		{"liveness-prometheus", limitOnly("256Mi")},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal csiCephFSPluginResource: %w", err)
	}

	kubeletDir := "/var/lib/kubelet"
	if b.Env.K0s {
		kubeletDir = "/var/lib/k0s/kubelet"
	}

	values := map[string]interface{}{
		"priorityClassName": "system-cluster-critical",
		"resources": map[string]interface{}{
			"requests": map[string]interface{}{
				"cpu":    "0",
				"memory": "0",
			},
		},
		"csi": map[string]interface{}{
			"kubeletDirPath":               kubeletDir,
			"csiRBDProvisionerResource":    rbdProvisioner,
			"csiRBDPluginResource":         rbdPlugin,
			"csiCephFSProvisionerResource": cephfsProvisioner,
			"csiCephFSPluginResource":      cephfsPlugin,
		},
	}

	return values, nil
}

// InstallRookHelmChart installs the Rook Ceph operator chart.
func (b *Bootstrapper) InstallRookHelmChart() error {
	helmValues, err := b.buildRookHelmValues()
	if err != nil {
		return fmt.Errorf("failed to build Helm values: %w", err)
	}

	// The separate legacy bootstrap-local path keeps its existing operator release.
	chart := installer.ChartConfig{
		ReleaseName: "rook-ceph", ChartName: "rook-ceph", RepoURL: "https://charts.rook.io/release",
		Namespace: rookNamespace, Version: "v1.19.6", Values: helmValues, CreateNamespace: true,
	}

	return b.installPrerequisiteChart(chart, "", "")
}

// DeployTestCephCluster creates or updates a single-node Ceph cluster based on Rook's test cluster example.
func (b *Bootstrapper) DeployTestCephCluster() error {
	// Ceph test cluster config from https://github.com/rook/rook/blob/0e05c6afff25a4e03649dd2092a5a10c3349fd9c/deploy/examples/cluster-test.yaml
	cephCluster := &rookcephv1.CephCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      rookClusterName,
			Namespace: rookNamespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, cephCluster, func() error {
		cephCluster.Spec = rookcephv1.ClusterSpec{
			CephVersion: rookcephv1.CephVersionSpec{
				Image: rookCephImage,
			},
			DataDirHostPath: rookCephDataDirHostPath,
			Mon: rookcephv1.MonSpec{
				Count:                1,
				AllowMultiplePerNode: true,
			},
			Mgr: rookcephv1.MgrSpec{
				Count:                1,
				AllowMultiplePerNode: true,
			},
			Storage: rookcephv1.StorageScopeSpec{
				UseAllNodes:               true,
				Selection:                 b.cephDeviceSelection(),
				AllowDeviceClassUpdate:    true,
				AllowOsdCrushWeightUpdate: false,
			},
			PriorityClassNames: rookcephv1.PriorityClassNamesSpec{
				"all": "system-node-critical",
				"mgr": "system-cluster-critical",
			},
			HealthCheck: rookcephv1.CephClusterHealthCheckSpec{
				DaemonHealth: rookcephv1.DaemonHealthSpec{
					Monitor: rookcephv1.HealthCheckSpec{
						Interval: &metav1.Duration{Duration: 45 * time.Second},
						Timeout:  "600s",
					},
				},
			},
			Dashboard: rookcephv1.DashboardSpec{
				Enabled: true,
			},
			DisruptionManagement: rookcephv1.DisruptionManagementSpec{
				ManagePodBudgets: true,
			},
			CrashCollector: rookcephv1.CrashCollectorSpec{
				Disable: true,
			},
			Monitoring: rookcephv1.MonitoringSpec{
				Enabled: false,
			},
			CephConfig: map[string]map[string]string{
				"global": {
					"osd_pool_default_size":          "1",
					"mon_warn_on_pool_no_redundancy": "false",
					"bdev_flock_retry":               "20",
					"bluefs_buffered_io":             "false",
					"mon_data_avail_warn":            "10",
				},
			},
			Resources: rookcephv1.ResourceSpec{
				"mon":            {},
				"mgr":            {},
				"osd":            {},
				"mgr-sidecar":    {},
				"crashcollector": {},
				"cleanup":        {},
			},
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to create or update Ceph cluster %q: %w", rookClusterName, err)
	}

	if err := b.WaitForTestCephClusterReady(); err != nil {
		return err
	}

	return nil
}

func (b *Bootstrapper) cephDeviceSelection() rookcephv1.Selection {
	selection := rookcephv1.Selection{UseAllDevices: ptr.To(true)}
	if b.Env.CephDeviceFilter != "" || b.Env.CephDevicePathFilter != "" {
		selection.UseAllDevices = ptr.To(false)
		selection.DeviceFilter = b.Env.CephDeviceFilter
		selection.DevicePathFilter = b.Env.CephDevicePathFilter
	}

	return selection
}

// WaitForTestCephClusterReady waits until the Ceph cluster is ready.
func (b *Bootstrapper) WaitForTestCephClusterReady() error {
	err := installer.WaitForRookCluster(b.ctx, b.kubeClient)
	if err != nil {
		return fmt.Errorf("wait for local Ceph storage: %w", err)
	}

	return nil
}

// DeployCephBlockPoolAndStorageClass creates the Ceph block pool and the storage class that uses it.
func (b *Bootstrapper) DeployCephBlockPoolAndStorageClass() error {
	// Create CephBlockPool
	blockPool := &rookcephv1.CephBlockPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:      cephBlockPoolName,
			Namespace: rookNamespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, blockPool, func() error {
		blockPool.Spec = rookcephv1.NamedBlockPoolSpec{
			PoolSpec: rookcephv1.PoolSpec{
				FailureDomain: "osd",
				Replicated: rookcephv1.ReplicatedSpec{
					Size:                   1,
					RequireSafeReplicaSize: false,
				},
			},
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to create or update CephBlockPool %q: %w", cephBlockPoolName, err)
	}

	storageClasses := &storagev1.StorageClassList{}
	if err := b.kubeClient.List(b.ctx, storageClasses); err != nil {
		return fmt.Errorf("failed to list StorageClasses: %w", err)
	}

	hasOtherDefault := hasDefaultStorageClass(storageClasses.Items, cephStorageClassName)

	// Create StorageClass
	reclaimPolicy := corev1.PersistentVolumeReclaimDelete
	volumeBindingMode := storagev1.VolumeBindingImmediate
	storageClass := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name: cephStorageClassName,
		},
	}

	_, err = controllerutil.CreateOrUpdate(b.ctx, b.kubeClient, storageClass, func() error {
		if storageClass.Annotations == nil {
			storageClass.Annotations = make(map[string]string)
		}

		if hasOtherDefault {
			delete(storageClass.Annotations, defaultStorageClassAnnotation)
			delete(storageClass.Annotations, legacyDefaultClassAnnotation)
		} else {
			storageClass.Annotations[defaultStorageClassAnnotation] = "true"
		}

		storageClass.Provisioner = cephRBDProvisionerName
		storageClass.Parameters = map[string]string{
			"clusterID":     rookNamespace,
			"pool":          cephBlockPoolName,
			"imageFormat":   "2",
			"imageFeatures": "layering",
			"csi.storage.k8s.io/provisioner-secret-name":            "rook-csi-rbd-provisioner",
			"csi.storage.k8s.io/provisioner-secret-namespace":       rookNamespace,
			"csi.storage.k8s.io/controller-expand-secret-name":      "rook-csi-rbd-provisioner",
			"csi.storage.k8s.io/controller-expand-secret-namespace": rookNamespace,
			"csi.storage.k8s.io/node-stage-secret-name":             "rook-csi-rbd-node",
			"csi.storage.k8s.io/node-stage-secret-namespace":        rookNamespace,
			"csi.storage.k8s.io/fstype":                             "ext4",
		}
		storageClass.ReclaimPolicy = &reclaimPolicy
		storageClass.VolumeBindingMode = &volumeBindingMode
		storageClass.AllowVolumeExpansion = ptr.To(true)

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to create or update StorageClass %q: %w", cephStorageClassName, err)
	}

	return nil
}

func hasDefaultStorageClass(storageClasses []storagev1.StorageClass, excludeName string) bool {
	for _, storageClass := range storageClasses {
		if storageClass.Name == excludeName {
			continue
		}

		if strings.EqualFold(storageClass.Annotations[defaultStorageClassAnnotation], "true") ||
			strings.EqualFold(storageClass.Annotations[legacyDefaultClassAnnotation], "true") {
			return true
		}
	}

	return false
}
