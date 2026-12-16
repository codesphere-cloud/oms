// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package postgres installs and provides bootstrap access to a CloudNativePG database.
package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Default names and addresses for the Codesphere bootstrap database.
const (
	ClusterName    = "masterdata"
	DatabaseName   = "masterdata"
	Namespace      = "codesphere"
	ServiceName    = ClusterName + "-rw"
	ServiceAddress = ServiceName + "." + Namespace + ".svc.cluster.local"
	// The same major-version image is shipped with the customer OpenFGA chart.
	masterdataImage         = "ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgresql:16"
	cnpgDatabaseStorageSize = "10Gi"
	cnpgReadyTimeout        = 15 * time.Minute
	cnpgReadyPollInterval   = 5 * time.Second
	cnpgSecretPasswordKey   = corev1.BasicAuthPasswordKey
	vaultSuperuserSecret    = ClusterName + "-oms-superuser"
)

// Database manages the masterdata cluster provisioned by CloudNativePG.
type Database struct {
	Context    context.Context
	KubeClient client.Client
	Config     files.K8sManagedPostgresConfig
	ImageName  string

	superuserSecretName string
}

// DeployDatabase creates or updates the PostgreSQL cluster and waits for readiness.
func (b *Database) DeployDatabase() error {
	if err := b.reconcileDatabase(); err != nil {
		return err
	}

	return b.WaitForReady()
}

func (b *Database) reconcileDatabase() error {
	// pc-apps reconciles asynchronously. The Cluster API and its admission
	// webhook can still be coming online on the first install.
	var lastErr error

	err := wait.PollUntilContextTimeout(b.Context, cnpgReadyPollInterval, cnpgReadyTimeout, true, func(ctx context.Context) (bool, error) {
		applyErr := b.applyDatabase(ctx)
		if apimeta.IsNoMatchError(applyErr) || apierrors.IsServiceUnavailable(applyErr) || apierrors.IsInternalError(applyErr) {
			lastErr = applyErr
			return false, nil
		}

		return applyErr == nil, applyErr
	})
	if err != nil {
		if wait.Interrupted(err) {
			err = errors.Join(err, lastErr)
		}

		return fmt.Errorf("apply PostgreSQL cluster %q: %w", ClusterName, err)
	}

	return nil
}

func (b *Database) applyDatabase(ctx context.Context) error {
	postgresCluster := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: ClusterName, Namespace: Namespace}}

	_, err := controllerutil.CreateOrUpdate(ctx, b.KubeClient, postgresCluster, func() error {
		// Existing local clusters may still be on PostgreSQL 15. A default for new
		// installations must not request an implicit major-version upgrade.
		if postgresCluster.ResourceVersion == "" {
			postgresCluster.Spec.ImageName = masterdataImage

			if b.Config.Version != "" {
				postgresCluster.Spec.ImageName = fmt.Sprintf("%s/cloudnative-pg/postgresql:%s-system-trixie", installer.CodesphereRegistryURL, b.Config.Version)
			}

			postgresCluster.Spec.ImageName = cmp.Or(b.ImageName, postgresCluster.Spec.ImageName)

			postgresCluster.Spec.ImagePullPolicy = corev1.PullAlways
			postgresCluster.Spec.ImagePullSecrets = []cnpgv1.LocalObjectReference{{Name: files.RegistryPullSecretName}}
		}

		if b.superuserSecretName != "" {
			postgresCluster.Spec.SuperuserSecret = &cnpgv1.LocalObjectReference{Name: b.superuserSecretName}
		}

		return configureDatabase(&postgresCluster.Spec, b.Config)
	})
	if err != nil {
		return fmt.Errorf("failed to create or update PostgreSQL cluster %q: %w", ClusterName, err)
	}

	return nil
}

// configureDatabase applies the requested masterdata settings to the existing spec.
func configureDatabase(spec *cnpgv1.ClusterSpec, cfg files.K8sManagedPostgresConfig) error {
	spec.EnableSuperuserAccess = ptr.To(true)
	spec.Instances = cmp.Or(cfg.Instances, spec.Instances, 1)

	spec.StorageConfiguration.Size = cmp.Or(cfg.StorageSize, spec.StorageConfiguration.Size, cnpgDatabaseStorageSize)
	if cfg.StorageClass != "" {
		spec.StorageConfiguration.StorageClass = &cfg.StorageClass
	}

	if cfg.PodAntiAffinityType != "" {
		if cfg.PodAntiAffinityType != "preferred" && cfg.PodAntiAffinityType != "required" {
			return fmt.Errorf("invalid PostgreSQL podAntiAffinityType %q", cfg.PodAntiAffinityType)
		}

		spec.Affinity.EnablePodAntiAffinity = ptr.To(true)
		spec.Affinity.PodAntiAffinityType = cfg.PodAntiAffinityType
	}

	if replicas := cfg.SynchronousReplicas; replicas != nil {
		if *replicas < 0 || *replicas >= spec.Instances {
			return fmt.Errorf("synchronousReplicas must be between 0 and instances - 1, got %d for %d instances", *replicas, spec.Instances)
		}

		spec.PostgresConfiguration.Synchronous = nil
		if *replicas > 0 {
			spec.PostgresConfiguration.Synchronous = &cnpgv1.SynchronousReplicaConfiguration{
				Method: cnpgv1.SynchronousReplicaConfigurationMethodAny, Number: *replicas, DataDurability: cnpgv1.DataDurabilityLevelRequired,
			}
		}
	}

	if err := setResourceList(&spec.Resources.Requests, cfg.Requests); err != nil {
		return fmt.Errorf("masterdata resource requests: %w", err)
	}

	if err := setResourceList(&spec.Resources.Limits, cfg.Limits); err != nil {
		return fmt.Errorf("masterdata resource limits: %w", err)
	}

	return nil
}

func setResourceList(target *corev1.ResourceList, configured map[string]string) error {
	if configured == nil {
		return nil
	}

	values := make(corev1.ResourceList, len(configured))
	for name, raw := range configured {
		quantity, err := resource.ParseQuantity(raw)
		if err != nil {
			return fmt.Errorf("parse %s quantity %q: %w", name, raw, err)
		}

		values[corev1.ResourceName(name)] = quantity
	}

	*target = values

	return nil
}

// WaitForReady waits for CNPG to report a ready masterdata cluster.
func (b *Database) WaitForReady() error {
	key := client.ObjectKey{Name: ClusterName, Namespace: Namespace}

	err := wait.PollUntilContextTimeout(b.Context, cnpgReadyPollInterval, cnpgReadyTimeout, true, func(ctx context.Context) (bool, error) {
		cluster := &cnpgv1.Cluster{}
		if err := b.KubeClient.Get(ctx, key, cluster); err != nil {
			if apimeta.IsNoMatchError(err) {
				return false, nil
			}

			return false, client.IgnoreNotFound(err)
		}

		return isCNPGClusterReady(cluster), nil
	})
	if err != nil {
		return fmt.Errorf("wait for PostgreSQL cluster %s: %w", key, err)
	}

	return nil
}

// ReadSuperuserPassword reads the password from the Secret used by CNPG.
func (b *Database) ReadSuperuserPassword() (string, error) {
	clusterKey := client.ObjectKey{
		Name:      ClusterName,
		Namespace: Namespace,
	}

	cluster := &cnpgv1.Cluster{}
	if err := b.KubeClient.Get(b.Context, clusterKey, cluster); err != nil {
		return "", fmt.Errorf("failed to get PostgreSQL cluster %q: %w", ClusterName, err)
	}

	return b.readSecret(cluster.GetSuperuserSecretName(), cnpgSecretPasswordKey)
}

// ReadCA reads the server CA issued for the masterdata cluster.
func (b *Database) ReadCA() (string, error) {
	return b.readSecret(ClusterName+"-ca", "ca.crt")
}

func (b *Database) readSecret(name, field string) (string, error) {
	key := client.ObjectKey{Namespace: Namespace, Name: name}

	secret := &corev1.Secret{}
	if err := b.KubeClient.Get(b.Context, key, secret); err != nil {
		return "", fmt.Errorf("read PostgreSQL Secret %s: %w", key, err)
	}

	value := secret.Data[field]
	if len(value) == 0 {
		return "", fmt.Errorf("PostgreSQL Secret %s has no value for %q", key, field)
	}

	return string(value), nil
}

func isCNPGClusterReady(cluster *cnpgv1.Cluster) bool {
	if desired := cluster.Spec.Instances; desired < 1 || cluster.Status.Instances != desired || cluster.Status.ReadyInstances != desired {
		return false
	}

	readyCondition := apimeta.FindStatusCondition(cluster.Status.Conditions, string(cnpgv1.ConditionClusterReady))

	return readyCondition == nil || readyCondition.Status == metav1.ConditionTrue
}
