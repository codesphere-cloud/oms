// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

const (
	localCSIReleaseName = "local-csi-provisioner"
	localCSIVersion     = "0.5.0-svm.rawfile.b13de108"

	// LocalCSINamespace contains the local NFS and OpenEBS Rawfile drivers.
	LocalCSINamespace = "local-csi"
)

// LocalCSIChart builds the single-node CSI release with separate workspace and block storage.
func LocalCSIChart(repository string, storage files.DeploymentStorageConfig, isDefault bool) ChartConfig {
	chart := ChartConfig{
		ReleaseName: localCSIReleaseName, ChartName: "oci://" + repository + "/" + localCSIReleaseName,
		Namespace: LocalCSINamespace, Version: localCSIVersion, CreateNamespace: true,
		Values: map[string]any{"storageClass": map[string]any{"name": files.LocalStorageClass}},
	}
	// Keep the default designation in Helm so upgrades preserve it.
	chart.Values["rawfileStorageClass"] = map[string]any{"name": files.LocalBlockStorageClass, "isDefault": isDefault}
	if storage.KubeletDir != "" {
		chart.Values["rawfile"] = map[string]any{"node": map[string]any{"kubeletPath": storage.KubeletDir}}
		chart.Values["nfsCSI"] = map[string]any{"kubeletDir": storage.KubeletDir}
	}

	if storage.LocalPath != "" {
		chart.PostRender = localCSIExportPath(path.Clean(storage.LocalPath))
	}

	return chart
}

// InstallLocalCSIStorage reconciles NFS and Rawfile without
// changing the cluster's default StorageClass.
func InstallLocalCSIStorage(ctx context.Context, helm HelmClient, cfg files.RootConfig, vault *files.InstallVault) error {
	repository, username, password, err := PrerequisiteChartRegistry(cfg, vault)
	if err != nil {
		return err
	}

	chart := LocalCSIChart(repository, cfg.Deployment.Storage, false)

	err = LoginChartRegistry(ctx, helm, chart.ChartName, username, password)
	if err != nil {
		return err
	}

	return ReconcilePrerequisiteChart(ctx, helm, chart)
}

// ReconcilePrerequisiteChart installs or upgrades a Helm release before Argo CD is available.
func ReconcilePrerequisiteChart(ctx context.Context, helm HelmClient, chart ChartConfig) error {
	release, err := helm.FindRelease(chart.Namespace, chart.ReleaseName)
	if err != nil {
		return fmt.Errorf("find Helm release %q: %w", chart.ReleaseName, err)
	}

	switch release {
	case nil:
		err = helm.InstallChart(ctx, chart, InstallChartOptions{})
	default:
		err = helm.UpgradeChart(ctx, chart, UpgradeChartOptions{})
	}

	if err != nil {
		return fmt.Errorf("reconcile Helm release %q: %w", chart.ReleaseName, err)
	}

	return nil
}

// The pinned chart hardcodes its host path. Patch only the named NFS server
// volume so Helm tracks the override on both install and upgrade.
func localCSIExportPath(exportPath string) ManifestPostRenderer {
	return func(manifests *bytes.Buffer) (*bytes.Buffer, error) {
		reader := kyaml.NewYAMLReader(bufio.NewReader(manifests))
		result := new(bytes.Buffer)
		patched := false

		for {
			doc, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}

			if err != nil {
				return nil, fmt.Errorf("read local CSI manifests: %w", err)
			}

			if len(bytes.TrimSpace(doc)) == 0 {
				continue
			}

			var obj unstructured.Unstructured

			err = yaml.Unmarshal(doc, &obj.Object)
			if err != nil {
				return nil, fmt.Errorf("decode local CSI manifest: %w", err)
			}

			if obj.GetKind() == "Deployment" && obj.GetName() == localCSIReleaseName+"-nfs-server" {
				doc, err = patchLocalCSIDeployment(obj, exportPath)
				if err != nil {
					return nil, err
				}

				patched = true
			}

			result.WriteString("---\n")
			result.Write(doc)
			result.WriteByte('\n')
		}

		if !patched {
			return nil, fmt.Errorf("local CSI chart has no NFS server deployment")
		}

		return result, nil
	}
}

func patchLocalCSIDeployment(deployment unstructured.Unstructured, exportPath string) ([]byte, error) {
	fields := []string{"spec", "template", "spec", "volumes"}

	volumes, _, err := unstructured.NestedSlice(deployment.Object, fields...)
	if err != nil {
		return nil, fmt.Errorf("read local CSI deployment volumes: %w", err)
	}

	for _, item := range volumes {
		volume, ok := item.(map[string]any)
		if !ok || volume["name"] != "export-volume" {
			continue
		}

		err = unstructured.SetNestedField(volume, exportPath, "hostPath", "path")
		if err != nil {
			return nil, fmt.Errorf("set local CSI export path: %w", err)
		}

		err = unstructured.SetNestedSlice(deployment.Object, volumes, fields...)
		if err != nil {
			return nil, fmt.Errorf("update local CSI deployment volumes: %w", err)
		}

		data, err := yaml.Marshal(deployment.Object)
		if err != nil {
			return nil, fmt.Errorf("encode local CSI deployment: %w", err)
		}

		return data, nil
	}

	return nil, fmt.Errorf("local CSI NFS server has no export volume")
}

// LocalPrometheusStorageDefaults sizes Prometheus for a single node when it uses Rawfile.
func LocalPrometheusStorageDefaults() files.ChartOverride {
	return files.ChartOverride{
		"kube-prometheus-stack": map[string]any{"prometheus": map[string]any{"prometheusSpec": map[string]any{
			"retentionSize": "8GB",
			"storageSpec": map[string]any{"volumeClaimTemplate": map[string]any{"spec": map[string]any{
				"resources": map[string]any{"requests": map[string]any{"storage": "10Gi"}},
			}}},
		}}},
	}
}

// LocalVClusterStorage keeps tenant-facing class names separate from host storage.
func LocalVClusterStorage(workspace, block string) map[string]any {
	return map[string]any{
		"controlPlaneStorageClass": block,
		"storageClassMappings":     map[string]any{"codesphere": workspace, "codesphere-rbd": block},
	}
}
