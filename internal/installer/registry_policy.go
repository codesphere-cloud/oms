// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	admissionv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/apimachinery/pkg/util/wait"
	versioninfo "k8s.io/apimachinery/pkg/version"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	registryPolicyName         = "codesphere-image-registry"
	registryPolicyKind         = "MutatingAdmissionPolicy"
	registryPolicyBindingKind  = "MutatingAdmissionPolicyBinding"
	codesphereImagePrefix      = DefaultRegistryURL + "/" + codesphereRepository
	codesphereRegistryPrefix   = CodesphereRegistryURL + "/" + codesphereRepository
	registryPolicyReadyTimeout = 30 * time.Second
	registryPolicyPollInterval = time.Second
	// registryPolicyCleanupTimeout bounds the cleanup for the default registry, so an API
	// server that is not reachable delays the installation by at most this long.
	registryPolicyCleanupTimeout = time.Minute
)

// RegistryPolicyCleanupCommand removes the policy and binding that a custom registry
// installed. Run it when the automatic cleanup for the default registry did not succeed.
const RegistryPolicyCleanupCommand = "kubectl delete mutatingadmissionpolicybinding,mutatingadmissionpolicy " + registryPolicyName

// codesphereImagePrefixes are the source repositories of Codesphere images. Images are
// migrating from GHCR to the Codesphere registry, so both are mirrored below
// <registry>/codesphere-cloud/ and rewritten by the admission policy.
var codesphereImagePrefixes = []string{codesphereImagePrefix, codesphereRegistryPrefix}

// RegistryPolicyClient is the Kubernetes API surface needed to apply and remove admission resources.
//
//mockery:generate: true
type RegistryPolicyClient interface {
	Apply(context.Context, runtime.ApplyConfiguration, ...ctrlclient.ApplyOption) error
	Create(context.Context, ctrlclient.Object, ...ctrlclient.CreateOption) error
	Delete(context.Context, ctrlclient.Object, ...ctrlclient.DeleteOption) error
}

// ClusterVersionClient reads the configured Kubernetes API server version.
//
//mockery:generate: true
type ClusterVersionClient interface {
	ServerVersion() (*versioninfo.Info, error)
}

// EnsureRegistryPolicy installs the policy and binding before dependency workloads.
// It also rewrites CNPG Cluster imageName on create/update so operators use the
// same mirrored image as their Pods.
// It requires Kubernetes 1.34 or newer and uses the beta API before 1.36,
// where the MutatingAdmissionPolicy feature and v1beta1 API must be enabled.
// After applying both resources, it verifies container and init-container mutation
// through dry-run Pod admission, waiting at most 30 seconds before returning an error.
// The default registry needs no rewriting: it removes an existing Codesphere policy
// and binding left by a previous custom registry and otherwise changes nothing. That
// cleanup is best effort, see cleanupDefaultRegistryPolicy.
func EnsureRegistryPolicy(ctx context.Context, client RegistryPolicyClient, base string, versions ClusterVersionClient) error {
	registry, err := NormalizeRegistry(base)
	if err != nil {
		return err
	}

	if registry == DefaultRegistryURL {
		return cleanupDefaultRegistryPolicy(ctx, client)
	}

	apiVersion, err := registryPolicyAPIVersion(versions)
	if err != nil {
		return err
	}

	failurePolicy := admissionv1.Fail

	policy := &admissionv1.MutatingAdmissionPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: admissionv1.SchemeGroupVersion.String(), Kind: registryPolicyKind},
		ObjectMeta: metav1.ObjectMeta{Name: registryPolicyName},
		Spec: admissionv1.MutatingAdmissionPolicySpec{
			MatchConstraints: &admissionv1.MatchResources{ResourceRules: []admissionv1.NamedRuleWithOperations{{
				RuleWithOperations: admissionv1.RuleWithOperations{
					Operations: []admissionv1.OperationType{admissionv1.Create},
					Rule:       admissionv1.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"pods"}},
				},
			}, {
				RuleWithOperations: admissionv1.RuleWithOperations{
					Operations: []admissionv1.OperationType{admissionv1.Create, admissionv1.Update},
					Rule:       admissionv1.Rule{APIGroups: []string{"postgresql.cnpg.io"}, APIVersions: []string{"v1"}, Resources: []string{"clusters"}},
				},
			}}},
			FailurePolicy:      &failurePolicy,
			ReinvocationPolicy: admissionv1.IfNeededReinvocationPolicy,
			Variables: []admissionv1.Variable{
				{Name: "oldRegistries", Expression: celStringList(codesphereImagePrefixes)},
				{Name: "newRegistry", Expression: strconv.Quote(registry + "/" + codesphereRepository)},
			},
			Mutations: []admissionv1.Mutation{{
				PatchType: admissionv1.PatchTypeJSONPatch,
				JSONPatch: &admissionv1.JSONPatch{Expression: `request.resource.group == "" ? (` + registryImagePatches("containers") + " + " +
					"(has(object.spec.initContainers) ? " + registryImagePatches("initContainers") + " : [])) : []"},
			}, {
				PatchType: admissionv1.PatchTypeJSONPatch,
				JSONPatch: &admissionv1.JSONPatch{Expression: `request.resource.group == "postgresql.cnpg.io" ? (` + registryClusterImagePatch + ") : []"},
			}},
		},
	}
	if err := applyRegistryResource(ctx, client, policy, apiVersion); err != nil {
		return fmt.Errorf("failed to apply image registry policy: %w", err)
	}

	binding := &admissionv1.MutatingAdmissionPolicyBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: admissionv1.SchemeGroupVersion.String(), Kind: registryPolicyBindingKind},
		ObjectMeta: metav1.ObjectMeta{Name: registryPolicyName},
		Spec:       admissionv1.MutatingAdmissionPolicyBindingSpec{PolicyName: registryPolicyName},
	}
	if err := applyRegistryResource(ctx, client, binding, apiVersion); err != nil {
		return fmt.Errorf("failed to apply image registry policy binding: %w", err)
	}

	return waitForRegistryPolicy(ctx, client, registry)
}

// cleanupDefaultRegistryPolicy removes a policy left by a previous custom registry. Fresh
// installations on the default registry have nothing to remove, so a failed cleanup, for
// example because the API server is not reachable yet, is logged with the manual cleanup
// command instead of stopping the installation. Only cancellation of ctx is returned.
func cleanupDefaultRegistryPolicy(ctx context.Context, client RegistryPolicyClient) error {
	cleanupCtx, cancel := context.WithTimeout(ctx, registryPolicyCleanupTimeout)
	defer cancel()

	err := removeRegistryPolicy(cleanupCtx, client)
	if err == nil {
		return nil
	}

	if ctx.Err() != nil {
		return fmt.Errorf("image registry policy cleanup cancelled: %w", errors.Join(ctx.Err(), err))
	}

	log.Printf("WARNING: image registry policy cleanup failed, continuing: %v\n"+
		"If this cluster previously used a custom registry, remove the leftover policy with: %s\n", err, RegistryPolicyCleanupCommand)

	return nil
}

// removeRegistryPolicy deletes the binding before its policy so admission stops rewriting
// images first. Both API versions are listed because Kubernetes 1.34–1.35 only serve the
// beta API. Version discovery is skipped so clusters without the policy API succeed.
// When anything was removed, it waits until dry-run Pods keep their default images.
func removeRegistryPolicy(ctx context.Context, client RegistryPolicyClient) error {
	removed, err := deleteRegistryResources(ctx, client, []*unstructured.Unstructured{
		registryResource(admissionv1.SchemeGroupVersion.WithKind(registryPolicyBindingKind)),
		registryResource(admissionv1beta1.SchemeGroupVersion.WithKind(registryPolicyBindingKind)),
		registryResource(admissionv1.SchemeGroupVersion.WithKind(registryPolicyKind)),
		registryResource(admissionv1beta1.SchemeGroupVersion.WithKind(registryPolicyKind)),
	})
	if err != nil {
		return fmt.Errorf("failed to remove image registry policy: %w", err)
	}

	if !removed {
		return nil
	}

	if err := waitForRegistryPolicy(ctx, client, DefaultRegistryURL); err != nil {
		return fmt.Errorf("failed to verify image registry policy removal: %w", err)
	}

	return nil
}

func registryResource(gvk schema.GroupVersionKind) *unstructured.Unstructured {
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(gvk)
	resource.SetName(registryPolicyName)

	return resource
}

// deleteRegistryResources deletes the resources in order, skipping those whose API is not
// served or that do not exist. It reports whether any resource was deleted.
func deleteRegistryResources(ctx context.Context, client RegistryPolicyClient, resources []*unstructured.Unstructured) (bool, error) {
	removed := false

	for _, resource := range resources {
		err := client.Delete(ctx, resource)
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return removed, fmt.Errorf("failed to delete %s %s: %w", resource.GetAPIVersion(), resource.GetKind(), err)
		}

		removed = true
	}

	return removed, nil
}

// waitForRegistryPolicy verifies admission has observed the policy and binding before
// dependency Pods can be created. Dry-run requests never persist the probe Pod.
func waitForRegistryPolicy(ctx context.Context, client RegistryPolicyClient, registry string) error {
	var lastProbeErr error

	err := wait.PollUntilContextTimeout(ctx, registryPolicyPollInterval, registryPolicyReadyTimeout, true, func(ctx context.Context) (bool, error) {
		pod := registryProbePod()
		if err := client.Create(ctx, pod, ctrlclient.DryRunAll); err != nil {
			if isTransientRegistryProbeError(err) {
				lastProbeErr = fmt.Errorf("dry-run registry policy probe: %w", err)
				return false, nil
			}

			lastProbeErr = nil

			return false, fmt.Errorf("dry-run registry policy probe: %w", err)
		}

		lastProbeErr = nil

		return slices.ContainsFunc(pod.Spec.Containers, func(c corev1.Container) bool {
			return c.Name == "probe" && c.Image == registry+"/"+codesphereRepository+"registry-probe:admission"
		}) && slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
			return c.Name == "probe-init" && c.Image == registry+"/"+codesphereRepository+"registry-probe:init"
		}), nil
	})
	if err != nil {
		return fmt.Errorf("failed to verify image registry policy readiness (timeout %s): %w", registryPolicyReadyTimeout, errors.Join(err, lastProbeErr))
	}

	return nil
}

func isTransientRegistryProbeError(err error) bool {
	return apierrors.IsTooManyRequests(err) || apierrors.IsTimeout(err) ||
		apierrors.IsServerTimeout(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsInternalError(err) || utilnet.IsTimeout(err) ||
		utilnet.IsConnectionReset(err) || utilnet.IsProbableEOF(err)
}

func registryProbePod() *corev1.Pod {
	runAsNonRoot, allowPrivilegeEscalation := true, false
	container := corev1.Container{
		Name: "probe", Image: codesphereImagePrefix + "registry-probe:admission",
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: &allowPrivilegeEscalation,
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
	}
	initContainer := *container.DeepCopy()
	initContainer.Name = "probe-init"
	initContainer.Image = codesphereImagePrefix + "registry-probe:init"

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: registryPolicyName + "-probe-", Namespace: metav1.NamespaceDefault},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   &runAsNonRoot,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{container}, InitContainers: []corev1.Container{initContainer},
		},
	}
}

// registryPolicyAPIVersion selects the mutating admission policy API for the server's
// Kubernetes version. It returns "admissionregistration.k8s.io/v1beta1" for 1.34–1.35
// and "admissionregistration.k8s.io/v1" for 1.36 or newer, comparing release numbers
// without vendor suffixes. It returns an empty string and an error if version
// discovery or parsing fails, or if the cluster is older than 1.34.
func registryPolicyAPIVersion(client ClusterVersionClient) (string, error) {
	info, err := client.ServerVersion()
	if err != nil {
		return "", fmt.Errorf("failed to check Kubernetes version for image registry policy: %w", err)
	}

	serverVersion, err := version.ParseSemantic(info.GitVersion)
	if err != nil {
		return "", fmt.Errorf("failed to parse Kubernetes server version %q: %w", info.GitVersion, err)
	}

	// Compare release numbers so vendor suffixes such as -eks-... remain supported.
	if !serverVersion.AtLeast(version.MustParseGeneric("v1.34.0")) {
		return "", fmt.Errorf("image registry policy requires Kubernetes 1.34 or newer; configured cluster is %s", info.GitVersion)
	}

	if !serverVersion.AtLeast(version.MustParseGeneric("v1.36.0")) {
		return admissionv1beta1.SchemeGroupVersion.String(), nil
	}

	return admissionv1.SchemeGroupVersion.String(), nil
}

func applyRegistryResource(ctx context.Context, client RegistryPolicyClient, obj ctrlclient.Object, apiVersion string) error {
	data, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return fmt.Errorf("failed to encode admission resource: %w", err)
	}

	resource := &unstructured.Unstructured{Object: data}
	resource.SetAPIVersion(apiVersion)

	if err := client.Apply(ctx, ctrlclient.ApplyConfigurationFromUnstructured(resource), ctrlclient.FieldOwner(registryPolicyName)); err != nil {
		return fmt.Errorf("failed to apply admission resource: %w", err)
	}

	return nil
}

// celStringList encodes values as a CEL (Common Expression Language) list
// literal of strings, for example ["a", "b"]. Kubernetes admission policies
// define variables as CEL expressions rather than plain values, so Go data must
// be rendered as CEL source before it can be used in the policy manifest.
// strconv.Quote is safe here because its escape sequences are a subset of what
// CEL string literals accept.
func celStringList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = strconv.Quote(value)
	}

	return "[" + strings.Join(quoted, ", ") + "]"
}

// registryImageRewrite returns CEL that rewrites the image expression from the
// matching Codesphere source repository to the configured registry.
func registryImageRewrite(image string) string {
	return fmt.Sprintf(`variables.newRegistry + %[1]s.substring(size(
			variables.oldRegistries.filter(p, %[1]s.startsWith(p))[0]))`, image)
}

// registryImageMatch returns CEL that selects images from a Codesphere source
// repository that are not already below the configured registry.
func registryImageMatch(image string) string {
	return fmt.Sprintf(`variables.oldRegistries.exists(p, %[1]s.startsWith(p)) &&
			!%[1]s.startsWith(variables.newRegistry)`, image)
}

func registryImagePatches(field string) string {
	image := fmt.Sprintf("object.spec.%s[i].image", field)

	return fmt.Sprintf(`object.spec.%[1]s
		.map(c, object.spec.%[1]s.indexOf(c))
		.filter(i, %[2]s)
		.map(i, JSONPatch{
			op: "replace",
			path: "/spec/%[1]s/" + string(i) + "/image",
			value: %[3]s
		})`, field, registryImageMatch(image), registryImageRewrite(image))
}

// Only explicit imageName references are changed. ImageCatalog-based selection needs
// its own catalog policy if it is introduced in the installer.
var registryClusterImagePatch = `
	(has(object.spec.imageName) && ` + registryImageMatch("object.spec.imageName") + `) ?
	[JSONPatch{
		op: "replace", path: "/spec/imageName",
		value: ` + registryImageRewrite("object.spec.imageName") + `
	}] : []`
