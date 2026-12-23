// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	storagev1 "k8s.io/api/storage/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ResolveDeploymentStorage resolves omitted class names and verifies the selected classes.
func ResolveDeploymentStorage(ctx context.Context, kube client.Reader, deployment files.DeploymentConfig) (files.DeploymentStorageConfig, error) {
	storage := DeploymentStorageClasses(deployment.Storage)

	classes := []*string{&storage.WorkspaceStorageClass, &storage.PostgresStorageClass, &storage.PrometheusStorageClass}
	if slices.ContainsFunc(classes, func(class *string) bool { return *class == "" }) {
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

	if storage.RWOStorageClass != "" {
		classes = append(classes, &storage.RWOStorageClass)
	}

	for _, class := range classes {
		err := kube.Get(ctx, client.ObjectKey{Name: *class}, &storagev1.StorageClass{})
		if err != nil {
			return storage, fmt.Errorf("read storage class %q: %w", *class, err)
		}
	}

	return storage, nil
}

// DeploymentStorageClasses fills in the storage engine's class names before the classes exist.
func DeploymentStorageClasses(storage files.DeploymentStorageConfig) files.DeploymentStorageConfig {
	var defaultRWO string

	switch storage.StorageEngine(files.StorageExistingCSI) {
	case files.StorageRookCeph:
		storage.WorkspaceStorageClass = cmp.Or(storage.WorkspaceStorageClass, files.RookWorkspaceClass)
		defaultRWO = files.RookPostgresClass
	case files.StorageLocal:
		storage.WorkspaceStorageClass = cmp.Or(storage.WorkspaceStorageClass, files.LocalStorageClass)
		storage.RWOStorageClass = cmp.Or(storage.RWOStorageClass, files.LocalBlockStorageClass)
		defaultRWO = storage.RWOStorageClass
	}

	storage.PostgresStorageClass = cmp.Or(storage.PostgresStorageClass, storage.RWOStorageClass, defaultRWO)
	storage.PrometheusStorageClass = cmp.Or(storage.PrometheusStorageClass, storage.RWOStorageClass, defaultRWO)

	return storage
}

func defaultStorageClass(ctx context.Context, kube client.Reader) (string, error) {
	var classes storagev1.StorageClassList

	err := kube.List(ctx, &classes)
	if err != nil {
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
