// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	storagev1 "k8s.io/api/storage/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ResolveDeploymentStorage resolves omitted class names and verifies the selected classes.
func ResolveDeploymentStorage(ctx context.Context, kube client.Reader, deployment files.DeploymentConfig, checkClasses bool) (files.DeploymentStorageConfig, error) {
	storage := deployment.Storage

	classes := []*string{&storage.WorkspaceStorageClass, &storage.PostgresStorageClass, &storage.PrometheusStorageClass}
	if deployment.StorageProvider() == files.StorageRookCeph {
		defaults := []string{files.RookWorkspaceClass, files.RookPostgresClass, files.RookPostgresClass}

		for i, class := range classes {
			if *class == "" {
				*class = defaults[i]
			}
		}
	} else if slices.ContainsFunc(classes, func(class *string) bool { return *class == "" }) {
		name, err := defaultStorageClass(ctx, kube)
		if err != nil {
			return storage, err
		}

		for _, class := range classes {
			if *class == "" {
				*class = name
			}
		}
	}

	if checkClasses {
		for _, name := range []string{storage.WorkspaceStorageClass, storage.PostgresStorageClass, storage.PrometheusStorageClass} {
			if err := kube.Get(ctx, client.ObjectKey{Name: name}, &storagev1.StorageClass{}); err != nil {
				return storage, fmt.Errorf("read storage class %q: %w", name, err)
			}
		}
	}

	return storage, nil
}

func defaultStorageClass(ctx context.Context, kube client.Reader) (string, error) {
	var classes storagev1.StorageClassList
	if err := kube.List(ctx, &classes); err != nil {
		return "", fmt.Errorf("list storage classes: %w", err)
	}

	var (
		name   string
		newest time.Time
	)

	for _, class := range classes.Items {
		if class.Annotations["storageclass.kubernetes.io/is-default-class"] != "true" &&
			class.Annotations["storageclass.beta.kubernetes.io/is-default-class"] != "true" {
			continue
		}

		created := class.CreationTimestamp.Time
		if name == "" || created.After(newest) || (created.Equal(newest) && class.Name < name) {
			name, newest = class.Name, created
		}
	}

	if name == "" {
		return "", fmt.Errorf("cluster has no default StorageClass; set deployment.storage.workspaceStorageClass, postgresStorageClass and prometheusStorageClass")
	}

	return name, nil
}
