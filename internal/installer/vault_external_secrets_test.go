// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"context"
	"crypto/sha3"
	"fmt"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var _ = Describe("RefreshVaultExternalSecrets", func() {
	It("refreshes existing vault consumers and waits for ESO to acknowledge the annotation", func(ctx SpecContext) {
		source := newESOSecret(vault.VaultSecretName)
		migration := newVaultConsumer("database-setup-vault", vault.VaultSecretName)
		target := newESOSecret(migration.GetName())
		unrelated := newVaultConsumer("unrelated", "another-vault")
		kube := newExternalSecretsClient(interceptor.Funcs{Patch: acknowledgeVaultRefresh}, source, migration, target, unrelated)

		Expect(installer.RefreshVaultExternalSecrets(ctx, kube, client.ObjectKeyFromObject(source))).To(Succeed())
		Expect(readVaultConsumer(ctx, kube, migration).GetAnnotations()).To(HaveKey("force-sync"))
		Expect(readVaultConsumer(ctx, kube, unrelated).GetAnnotations()).NotTo(HaveKey("force-sync"))
	})

	It("waits for the entire migration vault even if ESO reports the refresh completed", func(ctx SpecContext) {
		waitCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		source := newESOSecret(vault.VaultSecretName)
		source.Data["second-key"] = []byte("current")
		migration := newVaultConsumer("database-setup-vault", source.Name)
		target := newESOSecret(migration.GetName())
		target.Data["second-key"] = []byte("stale")
		kube := newExternalSecretsClient(interceptor.Funcs{
			Patch: acknowledgeVaultRefresh,
			Get: func(ctx context.Context, kube client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
				if err := kube.Get(ctx, key, object, opts...); err != nil {
					return fmt.Errorf("get fixture %s: %w", key, err)
				}

				if key.Name == target.Name && object.GetObjectKind().GroupVersionKind() != externalSecretGVK {
					cancel()
				}

				return nil
			},
		}, source, migration, target)

		err := installer.RefreshVaultExternalSecrets(waitCtx, kube, client.ObjectKeyFromObject(source))
		Expect(err).To(MatchError(ContainSubstring("codesphere/database-setup-vault")))
		Expect(err).To(MatchError(context.Canceled))
	})

	It("allows Helm to create the migration consumer on a fresh install", func(ctx SpecContext) {
		kube := newExternalSecretsClient(interceptor.Funcs{})
		Expect(installer.RefreshVaultExternalSecrets(ctx, kube, client.ObjectKey{
			Namespace: vault.VaultSecretNamespace, Name: vault.VaultSecretName,
		})).To(Succeed())
	})
})

func newVaultConsumer(name, sourceName string) *unstructured.Unstructured {
	es := newExternalSecret(name)
	es.SetGeneration(1)
	es.Object["spec"] = map[string]any{
		"secretStoreRef": map[string]any{"kind": "ClusterSecretStore", "name": vault.InClusterSecretStoreName},
		"dataFrom":       []any{map[string]any{"extract": map[string]any{"key": sourceName}}},
	}

	return es
}

func readVaultConsumer(ctx context.Context, kube client.Client, consumer *unstructured.Unstructured) *unstructured.Unstructured {
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(externalSecretGVK)
	Expect(kube.Get(ctx, client.ObjectKeyFromObject(consumer), current)).To(Succeed())

	return current
}

func acknowledgeVaultRefresh(ctx context.Context, kube client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if err := kube.Patch(ctx, object, patch, opts...); err != nil {
		return fmt.Errorf("patch fixture: %w", err)
	}

	es, ok := object.(*unstructured.Unstructured)
	Expect(ok).To(BeTrue())
	Expect(es.GetAnnotations()).To(HaveKey("force-sync"))
	metadata := fmt.Sprintf("{annotations:%v labels:%v}", es.GetAnnotations(), es.GetLabels())
	es.Object["status"] = map[string]any{
		"syncedResourceVersion": fmt.Sprintf("%d-%x", es.GetGeneration(), sha3.Sum224([]byte(metadata))),
		"conditions":            []any{map[string]any{"type": "Ready", "status": "True", "reason": "SecretSynced"}},
	}

	if err := kube.Update(ctx, es); err != nil {
		return fmt.Errorf("record refresh acknowledgement: %w", err)
	}

	return nil
}

var _ = Describe("WaitForOpenFGAKey", func() {
	It("leaves older packages without an OpenFGA ExternalSecret usable", func(ctx SpecContext) {
		kube := newExternalSecretsClient(interceptor.Funcs{})

		Expect(installer.WaitForOpenFGAKey(ctx, kube, nil, client.ObjectKey{
			Namespace: vault.VaultSecretNamespace,
			Name:      vault.VaultSecretName,
		}, "new-key")).To(Succeed())
	})

	It("does not roll the shared OpenFGA when installing from a preview vault", func(ctx SpecContext) {
		consumer := newVaultConsumer(installer.OpenFGAPresharedKeysSecret, vault.VaultSecretName)
		consumer.SetNamespace("openfga")
		kube := newExternalSecretsClient(interceptor.Funcs{}, consumer)

		Expect(installer.WaitForOpenFGAKey(ctx, kube, nil, client.ObjectKey{
			Namespace: vault.VaultSecretNamespace,
			Name:      "preview-vault",
		}, "preview-key")).To(Succeed())
	})
})
