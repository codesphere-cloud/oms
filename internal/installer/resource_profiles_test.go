// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"bytes"
	"text/template"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	inttesting "github.com/codesphere-cloud/oms/internal/util/testing"
)

var _ = Describe("ApplyResourceProfile", func() {
	Describe("noRequests", func() {
		It("preserves existing config while adding zero requests", func() {
			config := &files.RootConfig{
				Cluster: files.ClusterConfig{
					Monitoring: &files.MonitoringConfig{
						Prometheus: &files.PrometheusConfig{
							RemoteWrite: &files.RemoteWriteConfig{
								Enabled:     true,
								ClusterName: "existing-cluster",
							},
						},
					},
					Gateway: files.GatewayConfig{
						ServiceType: "LoadBalancer",
						Override: map[string]interface{}{
							"ingress-nginx": map[string]interface{}{
								"controller": map[string]interface{}{
									"existing": "value",
								},
							},
						},
					},
				},
				Codesphere: files.CodesphereConfig{
					Override: map[string]interface{}{
						"global": map[string]interface{}{
							"services": map[string]interface{}{
								"auth_service": map[string]interface{}{
									"existing": "value",
								},
							},
						},
					},
				},
			}

			Expect(installer.ApplyResourceProfile(config, installer.ResourceProfileNoRequests)).To(Succeed())

			Expect(config.Cluster.Monitoring).NotTo(BeNil())
			Expect(config.Cluster.Monitoring.Prometheus).NotTo(BeNil())
			Expect(config.Cluster.Monitoring.Prometheus.RemoteWrite).NotTo(BeNil())
			Expect(config.Cluster.Monitoring.Prometheus.RemoteWrite.Enabled).To(BeTrue())
			Expect(config.Cluster.Monitoring.Prometheus.RemoteWrite.ClusterName).To(Equal("existing-cluster"))

			controller := inttesting.MustMap[any](inttesting.MustMap[any](config.Cluster.Gateway.Override["ingress-nginx"])["controller"])
			inttesting.AssertZeroRequests(inttesting.MustMap[any](controller["resources"])["requests"])

			deployService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["deployment_service"])
			Expect(deployService["requests"]).To(Equal(map[string]string{"cpu": "0", "memory": "0"}))
			Expect(deployService["replicas"]).To(Equal(2))

			authService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["auth_service"])
			Expect(authService["replicas"]).To(Equal(2))

			publicAPIService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["public_api_service"])
			Expect(publicAPIService["replicas"]).To(Equal(2))

			workspaceService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["workspace_service"])
			Expect(workspaceService["replicas"]).To(Equal(2))

			underprovisionFactors := inttesting.MustMap[string](inttesting.MustMap[any](config.Codesphere.Override["global"])["underprovisionFactors"])
			Expect(underprovisionFactors["cpu"]).To(Equal("0.01"))
			Expect(underprovisionFactors["memory"]).To(Equal("0.01"))

			Expect(config.Cluster.CertManager).NotTo(BeNil())
			Expect(config.Cluster.TrustManager).NotTo(BeNil())
			Expect(config.Cluster.CertManager.Override).NotTo(BeNil())
			Expect(config.Cluster.TrustManager.Override).NotTo(BeNil())
			Expect(config.Cluster.Monitoring.BlackboxExporter).NotTo(BeNil())
			Expect(config.Cluster.Monitoring.PushGateway).NotTo(BeNil())
			Expect(config.Cluster.PublicGateway.Override).NotTo(BeNil())
			Expect(config.Cluster.PgOperator).NotTo(BeNil())
			Expect(config.Cluster.RgwLoadBalancer).NotTo(BeNil())
			Expect(config.Cluster.RgwLoadBalancer.Override).NotTo(BeNil())
			Expect(config.ManagedServiceBackends).NotTo(BeNil())
			Expect(config.ManagedServiceBackends.Postgres).NotTo(BeNil())
			Expect(config.ManagedServiceBackends.S3).NotTo(BeNil())
			Expect(config.ManagedServiceBackends.BarmanCloudPlugin).NotTo(BeNil())

			trustManager := inttesting.MustMap[any](config.Cluster.TrustManager.Override["trust-manager"])
			inttesting.AssertZeroRequests(inttesting.MustMap[any](trustManager["resources"])["requests"])

			pgOperator := inttesting.MustMap[any](config.Cluster.PgOperator.Override["cloudnative-pg"])
			inttesting.AssertZeroRequests(inttesting.MustMap[any](pgOperator["resources"])["requests"])

			barmanCloud := inttesting.MustMap[any](config.ManagedServiceBackends.BarmanCloudPlugin.Override["plugin-barman-cloud"])
			inttesting.AssertZeroRequests(inttesting.MustMap[any](barmanCloud["resources"])["requests"])

			Expect(config.Cluster.RgwLoadBalancer.Override["replicas"]).To(Equal(1))

			managedPostgres := config.ManagedServiceBackends.Postgres.Override
			Expect(managedPostgres["replicas"]).To(Equal(1))
			inttesting.AssertZeroRequests(inttesting.MustMap[any](managedPostgres["resources"])["requests"])

			managedS3 := config.ManagedServiceBackends.S3.Override
			Expect(managedS3["replicas"]).To(Equal(1))
			inttesting.AssertZeroRequests(inttesting.MustMap[any](managedS3["resources"])["requests"])
		})
	})

	Describe("CloudNativePG components", func() {
		It("with pgOperator and barman plugin unset, applying noRequests creates them enabled", func() {
			config := &files.RootConfig{}

			Expect(installer.ApplyResourceProfile(config, installer.ResourceProfileNoRequests)).To(Succeed())

			Expect(config.Cluster.PgOperator.Enabled).To(BeTrue())
			Expect(config.ManagedServiceBackends.BarmanCloudPlugin.Enabled).To(BeTrue())
		})

		It("with pgOperator and barman plugin disabled, applying noRequests keeps them disabled", func() {
			config := &files.RootConfig{
				Cluster: files.ClusterConfig{
					PgOperator: &files.PgOperatorConfig{Enabled: false},
				},
				ManagedServiceBackends: &files.ManagedServiceBackendsConfig{
					BarmanCloudPlugin: &files.BarmanCloudPluginConfig{Enabled: false},
				},
			}

			Expect(installer.ApplyResourceProfile(config, installer.ResourceProfileNoRequests)).To(Succeed())

			Expect(config.Cluster.PgOperator.Enabled).To(BeFalse())
			Expect(config.ManagedServiceBackends.BarmanCloudPlugin.Enabled).To(BeFalse())
		})
	})

	Describe("noRequestsSingleReplica", func() {
		It("runs a single replica of the Codesphere services and still zeroes requests", func() {
			config := &files.RootConfig{}

			Expect(installer.ApplyResourceProfile(config, installer.ResourceProfileNoRequestsSingleReplica)).To(Succeed())

			services := inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])
			Expect(services).To(HaveEach(And(
				HaveKeyWithValue("replicas", 1),
				HaveKeyWithValue("requests", map[string]string{"cpu": "0", "memory": "0"}),
			)))
			proxy := inttesting.MustMap[any](inttesting.MustMap[any](services["error_page_server"])["proxy"])
			Expect(proxy).To(HaveKeyWithValue("replicas", 1))
			Expect(proxy).To(HaveKeyWithValue("requests", map[string]string{"cpu": "0", "memory": "0"}))

			global := inttesting.MustMap[any](config.Codesphere.Override["global"])
			Expect(global["frontendGateway"]).To(HaveKeyWithValue("replicas", 1))
			Expect(global["frontendGateway"]).To(HaveKeyWithValue("requests", map[string]string{"cpu": "0", "memory": "0"}))
			Expect(global["otel"]).To(HaveKeyWithValue("replicas", 1))
			Expect(global["otel"]).To(HaveKeyWithValue("requests", map[string]string{"cpu": "0", "memory": "0"}))
		})
	})

	It("keeps zero requests in conditional Helm templates after YAML serialization", func() {
		config := &files.RootConfig{}
		Expect(installer.ApplyResourceProfile(config, installer.ResourceProfileNoRequestsSingleReplica)).To(Succeed())

		valuesYAML, err := yaml.Marshal(config.Codesphere.Override)
		Expect(err).NotTo(HaveOccurred())

		var values map[string]any
		Expect(yaml.Unmarshal(valuesYAML, &values)).To(Succeed())

		// The service charts conditionally emit requests. Numeric zero would be
		// omitted here, allowing Kubernetes to copy the memory limit as a request.
		chart, err := template.New("requests").Parse(`{{ with .global.services.deployment_service.requests }}
{{ if .cpu }}cpu: {{ .cpu }}{{ end }}
{{ if .memory }}memory: {{ .memory }}{{ end }}
{{ end }}`)
		Expect(err).NotTo(HaveOccurred())

		var rendered bytes.Buffer
		Expect(chart.Execute(&rendered, values)).To(Succeed())
		Expect(rendered.String()).To(ContainSubstring("cpu: 0"))
		Expect(rendered.String()).To(ContainSubstring("memory: 0"))
	})

	It("returns an error for an invalid profile", func() {
		config := &files.RootConfig{}
		Expect(installer.ApplyResourceProfile(config, installer.ResourceProfile("invalid"))).To(MatchError(ContainSubstring("unsupported resource profile")))
	})

	It("returns an error for a nil config", func() {
		Expect(installer.ApplyResourceProfile(nil, installer.ResourceProfileNoRequests)).To(MatchError("root config is nil"))
	})
})
