// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"fmt"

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
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gwv1 "sigs.k8s.io/gateway-api/apis/v1"
	gwalpha "sigs.k8s.io/gateway-api/apis/v1alpha2"
)

var _ = Describe("Shared gateway", func() {
	const registry = "mirror.example.com/codesphere-cloud/charts"

	var (
		b    *Bootstrapper
		ctx  context.Context
		kube client.WithWatch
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

	legacy := gwv1.Listener{
		Name: "tls", Protocol: gwv1.TLSProtocolType, Port: 443,
		TLS: &gwv1.ListenerTLSConfig{Mode: ptr.To(gwv1.TLSModePassthrough)},
	}
	gatewayKey := client.ObjectKey{Name: edgeName, Namespace: codesphereNamespace}
	appKey := client.ObjectKey{Name: sharedEdgeTLSChart, Namespace: "argocd"}

	var routes []client.ObjectKey

	setupHandoff := func(sync argov1alpha1.SyncStatusCode) {
		GinkgoHelper()

		gateway := &gwv1.Gateway{
			ObjectMeta: metav1.ObjectMeta{Name: gatewayKey.Name, Namespace: gatewayKey.Namespace},
			Spec:       gwv1.GatewaySpec{Listeners: []gwv1.Listener{legacy}},
		}
		Expect(kube.Create(ctx, gateway)).To(Succeed())

		routes = []client.ObjectKey{
			{Name: "codesphere-edge-platform-tls", Namespace: codesphereNamespace},
			{Name: "codesphere-edge-workspace-tls", Namespace: codesphereNamespace},
		}
		for _, key := range routes {
			route := &gwv1.TLSRoute{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
			Expect(kube.Create(ctx, route)).To(Succeed())
		}

		Expect(b.installSharedEdgeTLS("cs.example.com")).To(Succeed())

		app := &argov1alpha1.Application{}
		Expect(kube.Get(ctx, appKey, app)).To(Succeed())
		Expect(app.Finalizers).To(ContainElement(argov1alpha1.ResourcesFinalizerName))
		app.Status.Sync.Status = sync
		app.Status.Sync.ComparedTo.Source = *app.Spec.Source
		app.Status.Health.Status = synchealth.HealthStatusProgressing
		Expect(kube.Status().Update(ctx, app)).To(Succeed())
	}

	listeners := func() []gwv1.Listener {
		GinkgoHelper()

		gateway := &gwv1.Gateway{}
		Expect(kube.Get(ctx, gatewayKey, gateway)).To(Succeed())

		return gateway.Spec.Listeners
	}

	expectLegacyRoutes := func() {
		GinkgoHelper()

		for _, key := range routes {
			Expect(kube.Get(ctx, key, &gwv1.TLSRoute{})).To(Succeed())
		}
	}

	It("preserves the legacy listener and routes when the sync wait is cancelled before the chart is synced", func() {
		setupHandoff(argov1alpha1.SyncStatusCodeOutOfSync)

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		b.ctx = runCtx

		appReads := 0
		b.kubeClient = interceptor.NewClient(kube, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := c.Get(ctx, key, obj, opts...); err != nil {
					return fmt.Errorf("read resource during sync wait: %w", err)
				}

				if key == appKey {
					appReads++
					if appReads == 2 {
						cancel()
					}
				}

				return nil
			},
		})

		Expect(b.ExposeSharedGateway()).To(MatchError(ContainSubstring("wait for shared edge TLS resources")))
		Expect(listeners()).To(ContainElement(legacy))
		expectLegacyRoutes()
	})

	It("keeps the legacy routes while the synced proxy is progressing and removes them after it is healthy", func() {
		setupHandoff(argov1alpha1.SyncStatusCodeSynced)

		observedHandoff := false
		b.kubeClient = interceptor.NewClient(kube, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := c.Get(ctx, key, obj, opts...); err != nil {
					return fmt.Errorf("read resource during handoff: %w", err)
				}

				app, isApp := obj.(*argov1alpha1.Application)
				if isApp && app.Status.Health.Status == synchealth.HealthStatusProgressing && len(listeners()) == 2 {
					observedHandoff = true

					Expect(listeners()).NotTo(ContainElement(legacy))
					expectLegacyRoutes()

					app.Status.Health.Status = synchealth.HealthStatusHealthy
					Expect(c.Status().Update(ctx, app)).To(Succeed())
				}

				return nil
			},
		})

		Expect(b.ExposeSharedGateway()).To(Succeed())
		Expect(observedHandoff).To(BeTrue())
		Expect(b.ExposeSharedGateway()).To(Succeed())
		Expect(listeners()).To(ConsistOf(
			gwv1.Listener{Name: "http", Protocol: gwv1.HTTPProtocolType, Port: 80},
			gwv1.Listener{Name: "ssh", Protocol: gwv1.TCPProtocolType, Port: sharedSSHPort},
		))

		for _, key := range routes {
			Expect(apierrors.IsNotFound(kube.Get(ctx, key, &gwv1.TLSRoute{}))).To(BeTrue())
		}
	})

	It("deletes the standalone Application before restoring the old listener after the health wait is cancelled", func() {
		setupHandoff(argov1alpha1.SyncStatusCodeSynced)

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		b.ctx = runCtx

		b.kubeClient = interceptor.NewClient(kube, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := c.Get(ctx, key, obj, opts...); err != nil {
					return fmt.Errorf("read resource during rollback test: %w", err)
				}

				if key == appKey && ctx.Err() == nil && runCtx.Err() == nil && len(listeners()) == 2 {
					expectLegacyRoutes()
					cancel()

					return runCtx.Err()
				}

				return nil
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if client.ObjectKeyFromObject(obj) != appKey {
					return c.Delete(ctx, obj, opts...)
				}

				Expect(ctx.Err()).NotTo(HaveOccurred())
				Expect(listeners()).NotTo(ContainElement(legacy))
				Expect(c.Delete(ctx, obj, opts...)).To(Succeed())

				app := &argov1alpha1.Application{}
				Expect(c.Get(ctx, appKey, app)).To(Succeed())
				Expect(app.GetDeletionTimestamp()).NotTo(BeNil())
				// Simulate Argo CD releasing its finalizer after foreground cleanup.
				app.Finalizers = nil

				return c.Update(ctx, app)
			},
		})

		Expect(b.ExposeSharedGateway()).To(MatchError(ContainSubstring("wait for shared edge TLS")))
		Expect(listeners()).To(ContainElement(legacy))
		expectLegacyRoutes()
		Expect(apierrors.IsNotFound(kube.Get(ctx, appKey, &argov1alpha1.Application{}))).To(BeTrue())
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
