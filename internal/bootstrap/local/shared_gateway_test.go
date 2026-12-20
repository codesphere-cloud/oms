// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	synchealth "github.com/argoproj/argo-cd/gitops-engine/pkg/health"
	argov1alpha1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gwv1 "sigs.k8s.io/gateway-api/apis/v1"
	gwalpha "sigs.k8s.io/gateway-api/apis/v1alpha2"
)

var _ = Describe("Shared gateway", func() {
	const registry = "mirror.example.com/codesphere-cloud/charts"

	var (
		b    *Bootstrapper
		ctx  context.Context
		kube client.Client
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(gwv1.Install(scheme)).To(Succeed())
		Expect(gwalpha.Install(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(argov1alpha1.AddToScheme(scheme)).To(Succeed())

		ctx = context.Background()
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "argocd-codesphere-oci-read", Namespace: "argocd"},
			Data:       map[string][]byte{"url": []byte(registry)},
		}
		kube = fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(secret).WithStatusSubresource(&argov1alpha1.Application{}).Build()
		config := files.NewRootConfig()
		config.Codesphere.Domain = "cs.example.com"
		config.Codesphere.WorkspaceHostingBaseDomain = "ws.example.com"
		config.Codesphere.CustomDomains.CNameBaseDomain = "custom.example.com"
		b = &Bootstrapper{ctx: ctx, kubeClient: kube, Env: &CodesphereEnvironment{InstallConfig: &config}}
	})

	It("creates an Argo CD Application with the configured OCI registry and edge TLS values", func() {
		Expect(b.installSharedEdgeTLS("cs.example.com")).To(Succeed())

		app := &argov1alpha1.Application{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "shared-edge-tls", Namespace: "argocd"}, app)).To(Succeed())
		Expect(app.Spec.Destination.Namespace).To(Equal(codesphereNamespace))
		Expect(app.Spec.Source.RepoURL).To(Equal(registry))
		Expect(app.Spec.Source.Chart).To(Equal("shared-edge-tls"))
		Expect(app.Spec.Source.TargetRevision).To(Equal(sharedEdgeTLSVersion))
		Expect(app.Spec.Source.Helm.ValuesObject.Raw).To(MatchJSON(`{
			"chartsRegistry": "mirror.example.com/codesphere-cloud/charts",
			"platformDomain": "cs.example.com",
			"platformBackend": "gateway-controller.codesphere.svc.cluster.local",
			"publicBackend": "public-gateway-controller.codesphere.svc.cluster.local"
		}`))
	})

	It("hands off the legacy TLS listener and removes its routes on repeated bootstrap", func() {
		gateway := &gwv1.Gateway{
			ObjectMeta: metav1.ObjectMeta{Name: edgeName, Namespace: codesphereNamespace},
			Spec: gwv1.GatewaySpec{Listeners: []gwv1.Listener{
				{Name: "tls", Protocol: gwv1.TLSProtocolType, Port: 443},
			}},
		}
		legacyRoute := &gwv1.TLSRoute{
			ObjectMeta: metav1.ObjectMeta{Name: "codesphere-edge-workspace-tls", Namespace: codesphereNamespace},
		}

		Expect(kube.Create(ctx, gateway)).To(Succeed())
		Expect(kube.Create(ctx, legacyRoute)).To(Succeed())

		Expect(b.installSharedEdgeTLS("cs.example.com")).To(Succeed())

		app := &argov1alpha1.Application{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: sharedEdgeTLSChart, Namespace: "argocd"}, app)).To(Succeed())
		app.Status.Sync.Status = argov1alpha1.SyncStatusCodeSynced
		app.Status.Sync.ComparedTo.Source = *app.Spec.Source
		app.Status.Health.Status = synchealth.HealthStatusHealthy
		Expect(kube.Status().Update(ctx, app)).To(Succeed())

		Expect(b.ExposeSharedGateway()).To(Succeed())
		Expect(b.ExposeSharedGateway()).To(Succeed())

		Expect(kube.Get(ctx, client.ObjectKeyFromObject(gateway), gateway)).To(Succeed())
		Expect(gateway.Spec.Listeners).To(ConsistOf(
			gwv1.Listener{Name: "http", Protocol: gwv1.HTTPProtocolType, Port: 80},
			gwv1.Listener{Name: "ssh", Protocol: gwv1.TCPProtocolType, Port: sharedSSHPort},
		))
		Expect(apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(legacyRoute), legacyRoute))).To(BeTrue())
	})

	It("uses host networking and binds the listener ports without extra capabilities", func() {
		Expect(b.reconcileSharedGateway("cs.example.com")).To(Succeed())

		proxy := &unstructured.Unstructured{}
		proxy.SetGroupVersionKind(schema.GroupVersionKind{Group: "gateway.envoyproxy.io", Version: "v1alpha1", Kind: "EnvoyProxy"})
		Expect(kube.Get(ctx, client.ObjectKey{Name: edgeName + "-config", Namespace: codesphereNamespace}, proxy)).To(Succeed())

		provider, found, err := unstructured.NestedMap(proxy.Object, "spec", "provider", "kubernetes")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(provider).To(HaveKeyWithValue("useListenerPortAsContainerPort", true))
		Expect(provider).To(HaveKeyWithValue("envoyService", HaveKeyWithValue("type", "ClusterIP")))
		pod, found, err := unstructured.NestedMap(provider, "envoyDeployment", "patch", "value", "spec", "template", "spec")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(pod).To(HaveKeyWithValue("hostNetwork", true))
		Expect(pod["containers"]).To(ConsistOf(Not(HaveKey("securityContext"))))
	})

	It("keeps the HTTP fallback on the public gateway", func() {
		Expect(b.reconcileSharedGateway("cs.example.com")).To(Succeed())

		http := &gwv1.HTTPRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "codesphere-edge-workspace-http", Namespace: codesphereNamespace}, http)).To(Succeed())
		Expect(http.Spec.Hostnames).To(BeEmpty())
		Expect(http.Spec.Rules[0].BackendRefs[0].Name).To(Equal(gwv1.ObjectName("public-gateway-controller")))
	})

	It("keeps SSH on the workspace proxy", func() {
		Expect(b.reconcileSharedGateway("cs.example.com")).To(Succeed())

		ssh := &gwalpha.TCPRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "codesphere-edge-ssh", Namespace: codesphereNamespace}, ssh)).To(Succeed())
		Expect(ssh.Spec.Rules[0].BackendRefs[0].Name).To(Equal(gwv1.ObjectName("ssh-workspace-proxy")))
	})
})

var _ = Describe("Shared exposure install values", func() {
	It("uses internal downstream services for the gateways and SSH proxy", func() {
		config := files.NewRootConfig()

		configureSharedExposure(&config)

		Expect(config.Cluster.Gateway.ServiceType).To(Equal("ClusterIP"))
		Expect(config.Cluster.PublicGateway.ServiceType).To(Equal("ClusterIP"))
		Expect(config.Codesphere.SSHWorkspaceProxy.ServiceConfig().ServiceType()).To(Equal("ClusterIP"))
		Expect(config.PcApps).To(HaveKeyWithValue("applications",
			HaveKeyWithValue("ssh-workspace-proxy",
				HaveKeyWithValue("valuesObject", HaveKeyWithValue("service", HaveKeyWithValue("port", 22))),
			),
		))
	})
})
