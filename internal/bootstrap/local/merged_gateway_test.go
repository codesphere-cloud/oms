// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package local

import (
	"github.com/codesphere-cloud/oms/internal/installer/argocd/pcapps"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"
)

var _ = Describe("Merged single-VM gateway", func() {
	var config files.RootConfig

	BeforeEach(func() {
		config = files.NewRootConfig()
	})

	It("points the workspace Gateway and network policies at the platform proxy on repeated bootstrap", func() {
		config.Cluster.PublicGateway.Override = files.ChartValues{"workspacesNamespace": "workspaces"}
		config.Codesphere.Override = files.ChartValues{"global": files.ChartValues{"other": "kept"}}
		Expect(configureMergedGateway(&config)).To(Succeed())
		Expect(configureMergedGateway(&config)).To(Succeed())

		Expect(config.Cluster.Gateway.ServiceType).To(Equal("ClusterIP"))
		Expect(config.Cluster.Gateway.Override["gateway"]).To(HaveKeyWithValue("singleVM", true))
		apps := pcapps.PublicGatewayPcAppsValues(&config)["applications"].(files.ChartValues)
		values := apps[pcapps.PublicGatewayChartName].(files.ChartValues)["valuesObject"].(files.ChartValues)
		Expect(values).To(HaveKeyWithValue("workspacesNamespace", "workspaces"))
		Expect(values["gateway"]).To(HaveKeyWithValue("dedicated", false))
		Expect(values["gateway"]).To(HaveKeyWithValue("className", "codesphere-gateway"))

		global := config.Codesphere.Override["global"].(files.ChartValues)
		Expect(global).To(HaveKeyWithValue("other", "kept"))
		Expect(global["networkPolicies"]).To(HaveKeyWithValue("workspacesGateway",
			HaveKeyWithValue("podSelectors", ConsistOf(HaveKeyWithValue("matchLabels",
				HaveKeyWithValue("codesphere.com/envoy-proxy", "codesphere-gateway"))))))
	})

	It("rejects skipped DNS verification before changing gateway settings", func() {
		config.Codesphere.CustomDomains.InsecureSkipDomainControlVerify = ptr.To(true)
		before := config.Cluster.Gateway.ServiceType
		Expect(configureMergedGateway(&config)).To(MatchError(ContainSubstring("insecureSkipDomainControlVerify")))
		Expect(config.Cluster.Gateway.ServiceType).To(Equal(before))
	})

	It("rejects a chart override that disables DNS verification", func() {
		config.Codesphere.Override = files.ChartValues{"global": files.ChartValues{
			"customDomains": files.ChartValues{"insecureSkipDomainControlVerify": true},
		}}
		Expect(configureMergedGateway(&config)).To(MatchError(ContainSubstring("insecureSkipDomainControlVerify")))
	})

	It("preserves verified custom domains and their ACME solver settings", func() {
		config.Codesphere.CustomDomains.InsecureSkipDomainControlVerify = ptr.To(false)
		domains := files.ChartValues{
			"insecureSkipDomainControlVerify": false,
			"gatewayApi":                      files.ChartValues{"acmeSolver": files.ChartValues{"gatewayName": "workspaces-gateway"}},
		}
		config.Codesphere.Override = files.ChartValues{"global": files.ChartValues{"customDomains": domains}}
		Expect(configureMergedGateway(&config)).To(Succeed())
		Expect(config.Codesphere.Override["global"]).To(HaveKeyWithValue("customDomains", domains))
	})

	It("rejects a confidential platform proxy before changing the service type", func() {
		config.Cluster.Gateway.ServiceType = "LoadBalancer"
		config.Cluster.Gateway.Override = files.ChartValues{
			"gateway": files.ChartValues{"confidential": files.ChartValues{"enabled": true}},
		}
		Expect(configureMergedGateway(&config)).To(MatchError(ContainSubstring("confidential")))
		Expect(config.Cluster.Gateway.ServiceType).To(Equal("LoadBalancer"))
	})

	It("rejects confidential workspace settings from pc-applications", func() {
		config.PcApps = files.ChartValues{"applications": files.ChartValues{
			pcapps.PublicGatewayChartName: files.ChartValues{"valuesObject": files.ChartValues{
				"gateway": files.ChartValues{"confidential": files.ChartValues{"enabled": true}},
			}},
		}}
		Expect(configureMergedGateway(&config)).To(MatchError(ContainSubstring("confidential")))
	})
})
