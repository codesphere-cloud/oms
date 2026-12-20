// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/installer/files"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gwv1 "sigs.k8s.io/gateway-api/apis/v1"
	gwalpha "sigs.k8s.io/gateway-api/apis/v1alpha2"
)

var _ = Describe("Shared gateway", func() {
	const workspaceRoute = "codesphere-edge-workspace-tls"

	var (
		b    *Bootstrapper
		ctx  context.Context
		kube client.Client
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(gwv1.Install(scheme)).To(Succeed())
		Expect(gwalpha.Install(scheme)).To(Succeed())

		ctx = context.Background()
		kube = fake.NewClientBuilder().WithScheme(scheme).Build()
		config := files.NewRootConfig()
		config.Codesphere.Domain = "cs.example.com"
		config.Codesphere.WorkspaceHostingBaseDomain = "ws.example.com"
		config.Codesphere.CustomDomains.CNameBaseDomain = "custom.example.com"
		b = &Bootstrapper{ctx: ctx, kubeClient: kube, Env: &CodesphereEnvironment{InstallConfig: &config}}
	})

	It("keeps the platform domain and its subdomains on the platform gateway", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())

		route := &gwv1.TLSRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "codesphere-edge-platform-tls", Namespace: codesphereNamespace}, route)).To(Succeed())
		Expect(route.Spec.Hostnames).To(ConsistOf(gwv1.Hostname("cs.example.com"), gwv1.Hostname("*.cs.example.com")))
		Expect(route.Spec.ParentRefs).To(Equal([]gwv1.ParentReference{edgeParent("tls")}))
		Expect(route.Spec.Rules).To(Equal([]gwv1.TLSRouteRule{{BackendRefs: []gwv1.BackendRef{edgeBackend("gateway-controller", 443)}}}))
	})

	It("forwards arbitrary custom domain SNI to the public gateway on port 443", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())

		route := &gwalpha.TLSRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: workspaceRoute, Namespace: codesphereNamespace}, route)).To(Succeed())
		Expect(route.Spec.Hostnames).To(BeEmpty())
		Expect(route.Spec.ParentRefs).To(Equal([]gwv1.ParentReference{edgeParent("tls")}))
		Expect(route.Spec.Rules).To(Equal([]gwalpha.TLSRouteRule{{BackendRefs: []gwv1.BackendRef{edgeBackend("public-gateway-controller", 443)}}}))
	})

	It("clears the previous hostname restrictions when upgrading an existing edge gateway", func() {
		b.Env.InstallConfig.Codesphere.CustomDomains.CNameBaseDomain = "ws.example.com"
		route := &gwalpha.TLSRoute{}
		route.Name, route.Namespace = workspaceRoute, codesphereNamespace
		route.Spec.Hostnames = []gwv1.Hostname{"ws.example.com", "*.ws.example.com"}
		Expect(kube.Create(ctx, route)).To(Succeed())
		Expect(b.ExposeSharedGateway()).To(Succeed())

		updated := &gwalpha.TLSRoute{}
		Expect(kube.Get(ctx, client.ObjectKeyFromObject(route), updated)).To(Succeed())
		Expect(updated.Spec.Hostnames).To(BeEmpty())
	})

	It("uses host networking and binds the listener ports without extra capabilities", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())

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

	It("preserves TLS passthrough and SSH listeners on repeated bootstrap", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())
		Expect(b.ExposeSharedGateway()).To(Succeed())

		gateway := &gwv1.Gateway{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: edgeName, Namespace: codesphereNamespace}, gateway)).To(Succeed())
		Expect(gateway.Spec.Listeners).To(HaveLen(3))
		Expect(gateway.Spec.Listeners[1].Hostname).To(BeNil())
		Expect(gateway.Spec.Listeners[1].TLS.Mode).To(HaveValue(Equal(gwv1.TLSModePassthrough)))
		Expect(gateway.Spec.Listeners[2].Port).To(Equal(gwv1.PortNumber(sharedSSHPort)))
	})

	It("keeps the HTTP fallback on the public gateway", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())

		http := &gwv1.HTTPRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "codesphere-edge-workspace-http", Namespace: codesphereNamespace}, http)).To(Succeed())
		Expect(http.Spec.Hostnames).To(BeEmpty())
		Expect(http.Spec.Rules[0].BackendRefs[0].Name).To(Equal(gwv1.ObjectName("public-gateway-controller")))
	})

	It("keeps SSH on the workspace proxy", func() {
		Expect(b.ExposeSharedGateway()).To(Succeed())

		ssh := &gwalpha.TCPRoute{}
		Expect(kube.Get(ctx, client.ObjectKey{Name: "codesphere-edge-ssh", Namespace: codesphereNamespace}, ssh)).To(Succeed())
		Expect(ssh.Spec.Rules[0].BackendRefs[0].Name).To(Equal(gwv1.ObjectName("ssh-workspace-proxy")))
	})
})

func TestConfigureSharedExposure(t *testing.T) {
	config := files.NewRootConfig()
	configureSharedExposure(&config)

	if config.Cluster.Gateway.ServiceType != "ClusterIP" || config.Cluster.PublicGateway.ServiceType != "ClusterIP" {
		t.Fatal("downstream gateways should be ClusterIP")
	}

	apps := config.PcApps["applications"].(map[string]any)
	ssh := apps["ssh-workspace-proxy"].(map[string]any)

	service := ssh["valuesObject"].(map[string]any)["service"].(map[string]any)
	if service["port"] != 22 {
		t.Fatalf("unexpected SSH backend: %#v", service)
	}

	if serviceType := config.Codesphere.SSHWorkspaceProxy.ServiceConfig().ServiceType(); serviceType != "ClusterIP" {
		t.Fatalf("SSH proxy service should be ClusterIP, got %q", serviceType)
	}
}
