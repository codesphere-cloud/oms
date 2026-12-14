// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha3"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/codesphere-cloud/oms/internal/installer/vault"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	externalSecretRefreshTimeout    = 2 * time.Minute
	externalSecretRefreshAnnotation = "force-sync"
)

// RefreshVaultExternalSecrets requests reconciliation of existing consumers of the
// installer vault and waits for ESO to acknowledge each request. On a fresh
// install Helm creates the database hook's ExternalSecret with the new source.
func RefreshVaultExternalSecrets(ctx context.Context, kube client.Client, sourceKey client.ObjectKey) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(externalSecretGVK.GroupVersion().WithKind("ExternalSecretList"))

	if err := kube.List(ctx, list); err != nil {
		if apimeta.IsNoMatchError(err) {
			return nil
		}

		return fmt.Errorf("list ExternalSecrets: %w", err)
	}

	var consumers []unstructured.Unstructured

	for _, secret := range list.Items {
		if usesVaultStore(secret, sourceKey.Name) {
			consumers = append(consumers, secret)
		}
	}

	if len(consumers) == 0 {
		return nil
	}

	source := &corev1.Secret{}
	if err := kube.Get(ctx, sourceKey, source); err != nil {
		return fmt.Errorf("read source vault Secret %s: %w", sourceKey, err)
	}

	trigger := rand.Text()

	pending := make(map[client.ObjectKey]struct{}, len(consumers))
	for _, secret := range consumers {
		key := client.ObjectKeyFromObject(&secret)
		patch := client.MergeFrom(secret.DeepCopy())

		annotations := secret.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}

		annotations[externalSecretRefreshAnnotation] = trigger
		secret.SetAnnotations(annotations)

		if err := kube.Patch(ctx, &secret, patch); err != nil {
			return fmt.Errorf("request ExternalSecret %s refresh: %w", key, err)
		}

		pending[key] = struct{}{}
	}

	err := wait.PollUntilContextTimeout(ctx, time.Second, externalSecretRefreshTimeout, true, func(ctx context.Context) (bool, error) {
		for key := range pending {
			synced, err := externalSecretRefreshed(ctx, kube, key, trigger, source)
			if err != nil {
				return false, fmt.Errorf("verify ExternalSecret %s: %w", key, err)
			}

			if synced {
				delete(pending, key)
			}
		}

		return len(pending) == 0, nil
	})
	if err != nil {
		return fmt.Errorf("wait for ExternalSecrets %v: %w", slices.Collect(maps.Keys(pending)), err)
	}

	return nil
}

func usesVaultStore(secret unstructured.Unstructured, sourceName string) bool {
	kind, _, _ := unstructured.NestedString(secret.Object, "spec", "secretStoreRef", "kind")

	store, _, _ := unstructured.NestedString(secret.Object, "spec", "secretStoreRef", "name")
	if kind != "ClusterSecretStore" || store != vault.InClusterSecretStoreName || !secret.GetDeletionTimestamp().IsZero() {
		return false
	}

	return hasVaultReference(secret, sourceName, "data", "remoteRef") || hasVaultReference(secret, sourceName, "dataFrom", "extract")
}

func hasVaultReference(secret unstructured.Unstructured, name, field, ref string) bool {
	data, _, _ := unstructured.NestedSlice(secret.Object, "spec", field)
	for _, entry := range data {
		item, _ := entry.(map[string]any)

		key, _, _ := unstructured.NestedString(item, ref, "key")
		if _, override, _ := unstructured.NestedFieldNoCopy(item, "sourceRef"); !override && key == name {
			return true
		}
	}

	return false
}

func externalSecretRefreshed(ctx context.Context, kube client.Client, key client.ObjectKey, trigger string, source *corev1.Secret) (bool, error) {
	secret := &unstructured.Unstructured{}
	secret.SetGroupVersionKind(externalSecretGVK)

	if err := kube.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("read ExternalSecret %s: %w", key, err)
	}

	if secret.GetAnnotations()[externalSecretRefreshAnnotation] != trigger || !externalSecretSyncAcknowledged(secret) {
		return false, nil
	}

	targetName, _, _ := unstructured.NestedString(secret.Object, "spec", "target", "name")
	if targetName == "" {
		targetName = key.Name
	}

	target := &corev1.Secret{}

	targetKey := client.ObjectKey{Namespace: key.Namespace, Name: targetName}
	if err := kube.Get(ctx, targetKey, target); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("read target Secret %s: %w", targetKey, err)
	}

	// Verify all keys in consumers that copy the vault verbatim, including
	// the migration hook. ESO applies the mappings for other consumers.
	if copiesWholeVault(secret, source.Name) {
		return maps.EqualFunc(source.Data, target.Data, bytes.Equal), nil
	}

	return true, nil
}

func copiesWholeVault(secret *unstructured.Unstructured, sourceName string) bool {
	from, _, _ := unstructured.NestedSlice(secret.Object, "spec", "dataFrom")
	data, _, _ := unstructured.NestedSlice(secret.Object, "spec", "data")

	_, templated, _ := unstructured.NestedFieldNoCopy(secret.Object, "spec", "target", "template")
	if len(from) != 1 || len(data) != 0 || templated {
		return false
	}

	item, _ := from[0].(map[string]any)
	key, _, _ := unstructured.NestedString(item, "extract", "key")
	rewrite, _, _ := unstructured.NestedSlice(item, "rewrite")
	decoding, _, _ := unstructured.NestedString(item, "extract", "decodingStrategy")
	conversion, _, _ := unstructured.NestedString(item, "extract", "conversionStrategy")

	return key == sourceName && len(rewrite) == 0 &&
		(decoding == "" || decoding == "None") && (conversion == "" || conversion == "Default")
}

func externalSecretSyncAcknowledged(secret *unstructured.Unstructured) bool {
	// ESO's syncedResourceVersion is the ExternalSecret generation plus
	// SHA3-224 of its annotations and labels, including our refresh request.
	// See external-secrets/pkg/controllers/util.GetResourceVersion.
	metadata := struct {
		annotations map[string]string
		labels      map[string]string
	}{secret.GetAnnotations(), secret.GetLabels()}
	version := fmt.Sprintf("%d-%x", secret.GetGeneration(), sha3.Sum224(fmt.Appendf(nil, "%+v", metadata)))

	syncedVersion, _, _ := unstructured.NestedString(secret.Object, "status", "syncedResourceVersion")
	if syncedVersion != version {
		return false
	}

	conditions, _, _ := unstructured.NestedSlice(secret.Object, "status", "conditions")
	for _, raw := range conditions {
		condition, _ := raw.(map[string]any)
		if condition["type"] == "Ready" && condition["status"] == "True" && condition["reason"] == "SecretSynced" {
			return true
		}
	}

	return false
}
