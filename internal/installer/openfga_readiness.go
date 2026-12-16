// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	openFGANamespace  = "openfga"
	openFGADeployment = "openfga"
	// OpenFGAPresharedKeysSecret supplies the OpenFGA server's startup credential.
	OpenFGAPresharedKeysSecret = "openfga-preshared-keys"
	openFGARotationAnnotation  = "oms.codesphere.com/openfga-key-revision"
	openFGAReadyTimeout        = 5 * time.Minute
)

// WaitForOpenFGAKey waits until all replicas of the local OpenFGA deployment
// accept the published key before starting the Codesphere rollout.
func WaitForOpenFGAKey(ctx context.Context, kube client.Client, config *rest.Config, vaultSource client.ObjectKey, key string) error {
	// Older packages may not manage this Secret. Preview releases can also
	// use a different vault than the one the local OpenFGA reads.
	source := &unstructured.Unstructured{}
	source.SetGroupVersionKind(externalSecretGVK)

	ref := client.ObjectKey{Namespace: openFGANamespace, Name: OpenFGAPresharedKeysSecret}
	if err := kube.Get(ctx, ref, source); err != nil {
		if apierrors.IsNotFound(err) || apimeta.IsNoMatchError(err) {
			return nil
		}

		return fmt.Errorf("read OpenFGA ExternalSecret: %w", err)
	}

	if !usesVaultStore(*source, vaultSource.Name) {
		return nil
	}

	core, err := typedcorev1.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("create OpenFGA port-forward client: %w", err)
	}

	transport, upgrader, err := spdy.RoundTripperFor(config)
	if err != nil {
		return fmt.Errorf("configure OpenFGA port-forward transport: %w", err)
	}

	probe := openFGAPodProbe{restClient: core.RESTClient(), upgrader: upgrader, transport: transport}

	var reason string

	err = wait.PollUntilContextTimeout(ctx, 3*time.Second, openFGAReadyTimeout, true, func(ctx context.Context) (bool, error) {
		reason, err = checkOpenFGARollout(ctx, kube, probe, key)
		return reason == "" && err == nil, err
	})
	if err != nil {
		return fmt.Errorf("wait for OpenFGA to accept the vault key (%s): %w", reason, err)
	}

	log.Print("OpenFGA accepts the vault key on all replicas")

	return nil
}

func checkOpenFGARollout(ctx context.Context, kube client.Client, probe openFGAPodProbe, key string) (string, error) {
	secret := &corev1.Secret{}

	secretKey := client.ObjectKey{Namespace: openFGANamespace, Name: OpenFGAPresharedKeysSecret}
	if err := kube.Get(ctx, secretKey, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "waiting for the OpenFGA Secret", nil
		}

		return "read the OpenFGA Secret", fmt.Errorf("read OpenFGA Secret: %w", err)
	}

	if string(secret.Data["keys"]) != key {
		return "waiting for ESO to publish the OpenFGA key", nil
	}

	deployment := &appsv1.Deployment{}

	deploymentKey := client.ObjectKey{Namespace: openFGANamespace, Name: openFGADeployment}
	if err := kube.Get(ctx, deploymentKey, deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return "waiting for the OpenFGA Deployment", nil
		}

		return "read the OpenFGA Deployment", fmt.Errorf("read OpenFGA Deployment: %w", err)
	}

	replicas := deployment.Status.Replicas
	if replicas == 0 || deployment.Status.ObservedGeneration < deployment.Generation ||
		deployment.Status.UpdatedReplicas != replicas || deployment.Status.AvailableReplicas != replicas ||
		(deployment.Spec.Replicas != nil && replicas != *deployment.Spec.Replicas) {
		return "waiting for the OpenFGA rollout", nil
	}

	selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
	if err != nil {
		return "read the OpenFGA pod selector", fmt.Errorf("read OpenFGA Deployment selector: %w", err)
	}

	pods := &corev1.PodList{}
	if err := kube.List(ctx, pods, client.InNamespace(openFGANamespace), client.MatchingLabelsSelector{Selector: selector}); err != nil {
		return "list OpenFGA pods", fmt.Errorf("list OpenFGA pods: %w", err)
	}

	var ready int32

	for _, pod := range pods.Items {
		if !pod.DeletionTimestamp.IsZero() || !openFGAPodReady(pod) {
			continue
		}

		ready++

		status, err := probe.getStores(ctx, pod.Name, key)
		if err != nil {
			return fmt.Sprintf("waiting for an HTTP response from %s: %v", pod.Name, err), nil
		}

		switch status {
		case http.StatusOK:
		case http.StatusUnauthorized:
			return "waiting for OpenFGA pods to reload the vault key", restartOpenFGAForKey(ctx, kube, deployment, secret.ResourceVersion)
		default:
			return fmt.Sprintf("OpenFGA pod %s returned HTTP %d", pod.Name, status), nil
		}
	}

	if ready != replicas {
		return "waiting for all updated OpenFGA pods to become ready", nil
	}

	return "", nil
}

func openFGAPodReady(pod corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}

// A Secret update can precede installation of the Reloader annotation during
// an upgrade. If the running deployment still rejects the key, request one
// rollout for this Secret version.
func restartOpenFGAForKey(ctx context.Context, kube client.Client, deployment *appsv1.Deployment, revision string) error {
	if deployment.Spec.Template.Annotations[openFGARotationAnnotation] == revision {
		return nil
	}

	patch := client.MergeFromWithOptions(deployment.DeepCopy(), client.MergeFromWithOptimisticLock{})
	if deployment.Spec.Template.Annotations == nil {
		deployment.Spec.Template.Annotations = map[string]string{}
	}

	deployment.Spec.Template.Annotations[openFGARotationAnnotation] = revision
	if err := kube.Patch(ctx, deployment, patch); err != nil && !apierrors.IsConflict(err) {
		return fmt.Errorf("roll OpenFGA to load the published key: %w", err)
	}

	return nil
}

type openFGAPodProbe struct {
	restClient rest.Interface
	upgrader   spdy.Upgrader
	transport  http.RoundTripper
}

func (p openFGAPodProbe) getStores(ctx context.Context, pod, key string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	url := p.restClient.Post().Namespace(openFGANamespace).Resource("pods").Name(pod).SubResource("portforward").URL()
	dialer := spdy.NewDialerForStreaming(p.upgrader, &http.Client{Transport: p.transport, Timeout: 5 * time.Second}, http.MethodPost, url)

	ready := make(chan struct{})

	forward, err := portforward.NewOnAddressesForStreaming(dialer, []string{"127.0.0.1"}, []string{"0:8080"}, ctx.Done(), ready, io.Discard, io.Discard)
	if err != nil {
		return 0, fmt.Errorf("set up OpenFGA port-forward: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- forward.ForwardPorts() }()

	select {
	case err := <-done:
		return 0, fmt.Errorf("OpenFGA port-forward exited: %w", err)
	case <-ctx.Done():
		return 0, fmt.Errorf("wait for OpenFGA port-forward: %w", ctx.Err())
	case <-ready:
	}

	ports, err := forward.GetPorts()
	if err != nil {
		return 0, fmt.Errorf("get OpenFGA forwarded port: %w", err)
	}

	return probeOpenFGA(ctx, fmt.Sprintf("http://127.0.0.1:%d", ports[0].Local), key)
}

func probeOpenFGA(ctx context.Context, baseURL, key string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/stores?page_size=1", nil)
	if err != nil {
		return 0, fmt.Errorf("create OpenFGA health request: %w", err)
	}

	request.Header.Set("Authorization", "Bearer "+key)

	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	response, err := httpClient.Do(request)
	if err != nil {
		return 0, fmt.Errorf("check OpenFGA key: %w", err)
	}

	_ = response.Body.Close()

	return response.StatusCode, nil
}
