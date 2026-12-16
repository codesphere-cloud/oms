// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"fmt"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"

	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// InstallLocalCSIProvisioner installs the chart and selects its storage class as default.
func (b *LocalBootstrapper) InstallLocalCSIProvisioner() error {
	storage := b.localCSIStorage()

	err := storage.ValidateLocalPath()
	if err != nil {
		return fmt.Errorf("validate local CSI export path: %w", err)
	}

	repository, user, password, err := b.Env.prerequisiteChartRegistry()
	if err != nil {
		return err
	}

	chart := installer.LocalCSIChart(repository, storage, true)

	err = b.installPrerequisiteChart(chart, user, password)
	if err != nil {
		return fmt.Errorf("install local CSI provisioner: %w", err)
	}

	return b.setLocalStorageClassDefault()
}

func (b *LocalBootstrapper) localCSIStorage() files.DeploymentStorageConfig {
	var storage files.DeploymentStorageConfig
	if b.Env.InstallConfig != nil && b.Env.InstallConfig.Deployment != nil {
		storage = b.Env.InstallConfig.Deployment.Storage
	}

	if b.Env.K0s && storage.KubeletDir == "" {
		storage.KubeletDir = "/var/lib/k0s/kubelet"
	}

	return storage
}

func (b *LocalBootstrapper) setLocalStorageClassDefault() error {
	key := client.ObjectKey{Name: localStorageClassName}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		storageClass := &storagev1.StorageClass{}
		if err := b.kubeClient.Get(b.ctx, key, storageClass); err != nil {
			return fmt.Errorf("failed to get StorageClass %q: %w", key.Name, err)
		}

		before := storageClass.DeepCopy()
		if storageClass.Annotations == nil {
			storageClass.Annotations = map[string]string{}
		}

		storageClass.Annotations[defaultStorageClassAnnotation] = "true"
		delete(storageClass.Annotations, legacyDefaultClassAnnotation)

		return b.kubeClient.Patch(b.ctx, storageClass, client.MergeFrom(before))
	}); err != nil {
		return fmt.Errorf("failed to make StorageClass %q the default: %w", localStorageClassName, err)
	}

	classes := &storagev1.StorageClassList{}
	if err := b.kubeClient.List(b.ctx, classes); err != nil {
		return fmt.Errorf("failed to list StorageClasses: %w", err)
	}

	for _, class := range classes.Items {
		if class.Name == localStorageClassName || !isDefaultStorageClass(class.Annotations) {
			continue
		}

		key := client.ObjectKey{Name: class.Name}
		if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			storageClass := &storagev1.StorageClass{}
			if err := b.kubeClient.Get(b.ctx, key, storageClass); err != nil {
				return fmt.Errorf("failed to get StorageClass %q: %w", key.Name, err)
			}

			if !isDefaultStorageClass(storageClass.Annotations) {
				return nil
			}

			before := storageClass.DeepCopy()
			delete(storageClass.Annotations, defaultStorageClassAnnotation)
			delete(storageClass.Annotations, legacyDefaultClassAnnotation)

			return b.kubeClient.Patch(b.ctx, storageClass, client.MergeFrom(before))
		}); err != nil {
			return fmt.Errorf("failed to remove default annotation from StorageClass %q: %w", class.Name, err)
		}
	}

	return nil
}

func isDefaultStorageClass(annotations map[string]string) bool {
	return strings.EqualFold(annotations[defaultStorageClassAnnotation], "true") ||
		strings.EqualFold(annotations[legacyDefaultClassAnnotation], "true")
}
