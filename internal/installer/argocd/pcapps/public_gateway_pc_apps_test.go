// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package pcapps_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

var _ = Describe("PublicGatewayPcAppsValues", func() {
	var config *files.RootConfig

	BeforeEach(func() {
		c := files.NewRootConfig()
		c.Codesphere.Domain = "cs.example.com"
		c.Codesphere.WorkspaceHostingBaseDomain = "ws.example.com"
		config = &c
	})

	application := func(values files.ChartValues) files.ChartValues {
		apps, ok := values["applications"].(files.ChartValues)
		Expect(ok).To(BeTrue(), "expected an applications map")

		app, ok := apps["public-gateway"].(files.ChartValues)
		Expect(ok).To(BeTrue(), "expected a public-gateway application")

		return app
	}

	valuesObject := func(values files.ChartValues) files.ChartValues {
		vo, ok := application(values)["valuesObject"].(files.ChartValues)
		Expect(ok).To(BeTrue(), "expected a valuesObject")

		return vo
	}

	render := func() files.ChartValues {
		return pcapps.PublicGatewayPcAppsValues(config)
	}

	proxy := func(values files.ChartValues) files.ChartValues {
		return valuesObject(values)["gateway"].(files.ChartValues)["proxy"].(files.ChartValues)
	}

	It("leaves the enablement to the pc-applications default", func() {
		Expect(application(render())).NotTo(HaveKey("enabled"))
	})

	It("keeps the external Service of the PC installer", func() {
		config.Cluster.PublicGateway.ServiceType = "LoadBalancer"
		config.Cluster.PublicGateway.Annotations = map[string]string{"foo": "bar"}
		config.Cluster.PublicGateway.IPAddresses = []string{"1.2.3.4"}

		values := render()

		Expect(valuesObject(values)["gateway"]).To(HaveKeyWithValue("overrideIngressNginxService", true))
		Expect(proxy(values)["service"]).To(Equal(files.ChartValues{
			"type":        "LoadBalancer",
			"annotations": files.ChartValues{"foo": "bar"},
		}))
		Expect(proxy(values)["externalIPs"]).To(Equal([]string{"1.2.3.4"}))
	})

	It("service settings unset -> leaves the chart defaults", func() {
		values := render()

		Expect(proxy(values)["service"]).To(Equal(files.ChartValues{}))
		Expect(proxy(values)).NotTo(HaveKey("externalIPs"))
	})

	It("registry configured -> pull secret on the proxy", func() {
		config.Registry = &files.RegistryConfig{Server: "registry.example.com"}

		Expect(proxy(render())["imagePullSecrets"]).
			To(Equal([]any{files.ChartValues{"name": "docker-regcred"}}))
	})

	It("no registry -> no pull secret on the proxy", func() {
		Expect(proxy(render())["imagePullSecrets"]).To(Equal([]any{}))
	})

	It("passes the workspace domains and the reverse proxy env", func() {
		values := valuesObject(render())

		Expect(values["workspacesDevGateway"]).To(Equal(files.ChartValues{
			"host":       files.ChartValues{"name": "*.ws.example.com", "tlsSecretName": "workspace-reverse-proxy-tls"},
			"extraHosts": []any{},
		}))

		nginx := values["nginx"].(files.ChartValues)
		Expect(nginx["ingress"]).To(Equal(files.ChartValues{"issuer": "self-signed", "hostname": "*.ws.example.com"}))
		Expect(nginx["extraEnvVars"]).To(ContainElements(
			files.ChartValues{"name": "DOMAIN_NAME", "value": `ws\.example\.com`},
			files.ChartValues{"name": "PLATFORM_DOMAIN", "value": "cs.example.com"},
		))
		Expect(nginx).NotTo(HaveKey("duplicatePullSecret"))
	})

	It("cert issuer configured -> uses it", func() {
		config.Codesphere.CertIssuer = &files.CertIssuerConfig{Type: files.CertIssuerTypeACME}

		nginx := valuesObject(render())["nginx"].(files.ChartValues)
		Expect(nginx["ingress"]).To(HaveKeyWithValue("issuer", "acme"))
	})

	It("override wins over the derived values", func() {
		config.Cluster.PublicGateway.Annotations = map[string]string{"foo": "bar"}
		config.Cluster.PublicGateway.Override = files.ChartOverride{
			"gateway": map[string]any{"proxy": map[string]any{"service": map[string]any{
				"loadBalancerIP": "5.6.7.8",
				"annotations":    map[string]any{"baz": "qux"},
			}}},
		}

		Expect(proxy(render())["service"]).To(Equal(files.ChartValues{
			"loadBalancerIP": "5.6.7.8",
			"annotations":    files.ChartValues{"foo": "bar", "baz": "qux"},
		}))
	})
})
