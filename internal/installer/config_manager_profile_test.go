// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	inttesting "github.com/codesphere-cloud/oms/internal/util/testing"
)

var _ = Describe("ConfigManagerProfile", func() {
	var manager installer.InstallConfigManager

	BeforeEach(func() {
		manager = newPlainInstallConfigManager()
	})

	Describe("ApplyProfile", func() {
		Context("with dev profile", func() {
			It("should configure single-node development setup", func() {
				err := manager.ApplyProfile(installer.ProfileDev)
				Expect(err).ToNot(HaveOccurred())

				config := manager.GetInstallConfig()
				Expect(config.Datacenter.Name).To(Equal("dev"))
				Expect(config.Postgres.Primary.IP).To(Equal("127.0.0.1"))
				Expect(config.Postgres.Primary.Hostname).To(Equal("localhost"))
				Expect(config.Ceph.NodesSubnet).To(Equal("127.0.0.1/32"))
				Expect(config.Ceph.Hosts).To(HaveLen(1))
				Expect(config.Ceph.Hosts[0].IPAddress).To(Equal("127.0.0.1"))
				Expect(config.Ceph.Hosts[0].IsMaster).To(BeTrue())
				Expect(config.Kubernetes.APIServerHost).To(Equal("127.0.0.1"))
				Expect(config.Kubernetes.ControlPlanes).To(HaveLen(1))
				Expect(config.Kubernetes.Workers).To(HaveLen(1))
				Expect(config.Codesphere.Domain).To(Equal("codesphere.local"))
				Expect(config.Codesphere.PublicIP).To(Equal("127.0.0.1"))
			})

			It("keeps an existing Codesphere public IP", func() {
				manager.GetInstallConfig().Codesphere.PublicIP = "203.0.113.10"

				Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())

				Expect(manager.GetInstallConfig().Codesphere.PublicIP).To(Equal("203.0.113.10"))
			})

			It("uses one replica and explicit zero requests for every Codesphere service", func() {
				Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())

				global := inttesting.MustMap[any](manager.GetInstallConfig().Codesphere.Override["global"])
				Expect(global["services"]).To(HaveEach(And(
					HaveKeyWithValue("replicas", 1),
					HaveKeyWithValue("requests", map[string]string{"cpu": "0", "memory": "0"}),
				)))
			})

			It("should set managed Kubernetes configuration", func() {
				err := manager.ApplyProfile(installer.ProfileDev)
				Expect(err).ToNot(HaveOccurred())

				config := manager.GetInstallConfig()
				Expect(config.Kubernetes.ManagedByCodesphere).To(BeTrue())
				Expect(config.Kubernetes.NeedsKubeConfig).To(BeFalse())
			})
		})

		Context("with development profile", func() {
			It("should apply development profile as alias for dev", func() {
				err := manager.ApplyProfile(installer.ProfileDevelopment)
				Expect(err).ToNot(HaveOccurred())

				config := manager.GetInstallConfig()
				Expect(config.Datacenter.Name).To(Equal("dev"))
				global := inttesting.MustMap[any](config.Codesphere.Override["global"])
				Expect(global["services"]).To(HaveEach(HaveKeyWithValue("replicas", 1)))
				Expect(getAuthServiceRequests(config)).To(Equal(map[string]string{"cpu": "0", "memory": "0"}))
			})
		})

		Context("with unknown profile", func() {
			It("should return error for unknown profile", func() {
				err := manager.ApplyProfile("unknown")
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("unknown profile"))
			})
		})

		It("restores the standard workspace and hosting plans alongside custom plans", func() {
			config := manager.GetInstallConfig()
			customWorkspace := files.WorkspacePlan{Name: "Custom", HostingPlanID: 42}
			customHosting := files.HostingPlan{CPUTenth: 160}
			config.Codesphere.Plans.WorkspacePlans = map[int]files.WorkspacePlan{42: customWorkspace}
			config.Codesphere.Plans.HostingPlans = map[int]files.HostingPlan{42: customHosting}

			Expect(manager.ApplyProfile(installer.ProfileMinimal)).To(Succeed())

			Expect(config.Codesphere.Plans.WorkspacePlans).To(HaveKeyWithValue(42, customWorkspace))
			Expect(config.Codesphere.Plans.HostingPlans).To(HaveKeyWithValue(42, customHosting))
			plan := config.Codesphere.Plans.WorkspacePlans[1]
			Expect(plan.HostingPlanID).To(Equal(1))
			Expect(plan.OnDemand).To(BeTrue())
			Expect(config.Codesphere.Plans.HostingPlans).To(HaveKeyWithValue(1, installer.DefaultCodespherePlans().HostingPlans[1]))
		})

		Context("common configuration across all profiles", func() {
			profiles := []string{
				installer.ProfileDev,
				installer.ProfileProd,
				installer.ProfileMinimal,
			}

			for _, profile := range profiles {
				It("should set all common properties for "+profile, func() {
					err := manager.ApplyProfile(profile)
					Expect(err).ToNot(HaveOccurred())

					config := manager.GetInstallConfig()

					// Datacenter config
					Expect(config.Datacenter.ID).To(Equal(1))
					Expect(config.Datacenter.City).To(Equal("Karlsruhe"))
					Expect(config.Datacenter.CountryCode).To(Equal("DE"))

					// PostgreSQL mode
					Expect(config.Postgres.Mode).To(Equal("install"))
					Expect(config.Postgres.Primary).ToNot(BeNil())

					// Kubernetes
					Expect(config.Kubernetes.ManagedByCodesphere).To(BeTrue())
					Expect(config.Kubernetes.NeedsKubeConfig).To(BeFalse())

					// Cluster certificates
					Expect(config.Cluster.Certificates.CA.Algorithm).To(Equal("RSA"))
					Expect(config.Cluster.Certificates.CA.KeySizeBits).To(Equal(2048))

					// Gateway
					Expect(config.Cluster.Gateway.ServiceType).To(Equal("LoadBalancer"))
					Expect(config.Cluster.PublicGateway.ServiceType).To(Equal("LoadBalancer"))

					// MetalLB
					Expect(config.Cluster.MetalLB).ToNot(BeNil())
					Expect(config.Cluster.MetalLB.Enabled).To(BeFalse())

					// Ceph OSDs
					Expect(config.Ceph.OSDs).To(HaveLen(1))
					osd := config.Ceph.OSDs[0]
					Expect(osd.SpecID).To(Equal("default"))
					Expect(osd.Placement.HostPattern).To(Equal("*"))
					Expect(osd.DataDevices.Size).To(Equal("240G:300G"))
					Expect(osd.DataDevices.Limit).To(Equal(1))
					Expect(osd.DBDevices.Size).To(Equal("120G:150G"))
					Expect(osd.DBDevices.Limit).To(Equal(1))

					// Workspace images
					Expect(config.Codesphere.WorkspaceImages).ToNot(BeNil())
					Expect(config.Codesphere.WorkspaceImages.Agent).ToNot(BeNil())
					Expect(config.Codesphere.WorkspaceImages.Agent.BomRef).To(Equal("workspace-agent-24.04"))

					// Deploy config
					images := config.Codesphere.DeployConfig.Images
					Expect(images).To(HaveKey("ubuntu-24.04"))
					ubuntu := images["ubuntu-24.04"]
					Expect(ubuntu.Name).To(Equal("Ubuntu 24.04"))
					Expect(ubuntu.SupportedUntil).To(Equal("2028-05-31"))
					Expect(ubuntu.Flavors).To(HaveKey("default"))

					// Hosting plans
					hostingPlans := config.Codesphere.Plans.HostingPlans
					Expect(hostingPlans).To(HaveKey(1))
					hostingPlan := hostingPlans[1]
					Expect(hostingPlan.CPUTenth).To(Equal(20))
					Expect(hostingPlan.MemoryMb).To(Equal(4096))
					Expect(hostingPlan.StorageMb).To(Equal(20480))
					Expect(hostingPlan.TempStorageMb).To(Equal(1024))

					// Workspace plans
					workspacePlans := config.Codesphere.Plans.WorkspacePlans
					Expect(workspacePlans).To(HaveKey(1))
					workspacePlan := workspacePlans[1]
					Expect(workspacePlan.HostingPlanID).To(Equal(1))
					Expect(workspacePlan.OnDemand).To(BeTrue())

					// Managed service backends
					Expect(config.ManagedServiceBackends).ToNot(BeNil())
					Expect(config.ManagedServiceBackends.Postgres).ToNot(BeNil())

					// Managed service config is opt-in, with no defaults
					Expect(config.Codesphere.ManagedServices).To(BeNil())

					// Secrets
					Expect(config.Secrets.BaseDir).To(Equal("/root/secrets"))
				})
			}
		})

		Context("CloudNativePG operator", func() {
			for _, profile := range []string{installer.ProfileDev, installer.ProfileMinimal, installer.ProfileProd} {
				It("with an empty config, applying the "+profile+" profile enables the pgOperator and barman plugin", func() {
					Expect(manager.ApplyProfile(profile)).To(Succeed())

					config := manager.GetInstallConfig()
					Expect(config.Cluster.PgOperator.Enabled).To(BeTrue())
					Expect(config.ManagedServiceBackends.BarmanCloudPlugin.Enabled).To(BeTrue())
					Expect(manager.ValidateInstallConfig()).NotTo(ContainElement(ContainSubstring("pgOperator")))
				})
			}

			It("with an explicitly disabled pgOperator, applying the dev profile keeps it disabled", func() {
				manager.GetInstallConfig().Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false}

				Expect(manager.ApplyProfile(installer.ProfileDev)).To(Succeed())

				Expect(manager.GetInstallConfig().Cluster.PgOperator.Enabled).To(BeFalse())
			})
		})

		Context("profile-specific differences", func() {
			It("should have the expected datacenter names", func() {
				devManager := newPlainInstallConfigManager()
				prodManager := newPlainInstallConfigManager()
				minimalManager := newPlainInstallConfigManager()

				err := devManager.ApplyProfile(installer.ProfileDev)
				Expect(err).ToNot(HaveOccurred())
				err = prodManager.ApplyProfile(installer.ProfileProd)
				Expect(err).ToNot(HaveOccurred())
				err = minimalManager.ApplyProfile(installer.ProfileMinimal)
				Expect(err).ToNot(HaveOccurred())

				Expect(devManager.GetInstallConfig().Datacenter.Name).To(Equal("dev"))
				Expect(minimalManager.GetInstallConfig().Datacenter.Name).To(Equal("dev"))
				Expect(prodManager.GetInstallConfig().Datacenter.Name).To(Equal("production"))
			})

			It("should have different resource profiles", func() {
				devManager := newPlainInstallConfigManager()
				prodManager := newPlainInstallConfigManager()
				minimalManager := newPlainInstallConfigManager()

				err := devManager.ApplyProfile(installer.ProfileDev)
				Expect(err).ToNot(HaveOccurred())
				err = prodManager.ApplyProfile(installer.ProfileProd)
				Expect(err).ToNot(HaveOccurred())
				err = minimalManager.ApplyProfile(installer.ProfileMinimal)
				Expect(err).ToNot(HaveOccurred())

				Expect(devManager.GetInstallConfig().Datacenter.Name).To(Equal("dev"))
				Expect(minimalManager.GetInstallConfig().Datacenter.Name).To(Equal("dev"))
				Expect(prodManager.GetInstallConfig().Datacenter.Name).To(Equal("production"))

				// DEV
				Expect(getAuthServiceRequests(devManager.GetInstallConfig())).To(Equal(map[string]string{"cpu": "0", "memory": "0"}))
				Expect(devManager.GetInstallConfig().Cluster.Monitoring.Grafana.Enabled).To(BeFalse())
				// Minimal
				Expect(getAuthServiceRequests(minimalManager.GetInstallConfig())).To(Equal(map[string]string{"cpu": "0", "memory": "0"}))
				Expect(minimalManager.GetInstallConfig().Cluster.Monitoring.Loki.Enabled).To(BeTrue())
				Expect(minimalManager.GetInstallConfig().Cluster.Monitoring.Grafana.Enabled).To(BeTrue())
				Expect(minimalManager.GetInstallConfig().Cluster.Monitoring.GrafanaAlloy.Enabled).To(BeTrue())
				// Prod
				Expect(prodManager.GetInstallConfig().Cluster.Monitoring.Loki.Enabled).To(BeTrue())
				Expect(prodManager.GetInstallConfig().Cluster.Monitoring.Grafana.Enabled).To(BeTrue())
				Expect(prodManager.GetInstallConfig().Cluster.Monitoring.GrafanaAlloy.Enabled).To(BeTrue())
				Expect(prodManager.GetInstallConfig().Codesphere.Override).To(BeNil())
			})

			It("should have the expected default workspace plans", func() {
				devManager := newPlainInstallConfigManager()
				prodManager := newPlainInstallConfigManager()
				minimalManager := newPlainInstallConfigManager()

				err := devManager.ApplyProfile(installer.ProfileDev)
				Expect(err).ToNot(HaveOccurred())
				err = prodManager.ApplyProfile(installer.ProfileProd)
				Expect(err).ToNot(HaveOccurred())
				err = minimalManager.ApplyProfile(installer.ProfileMinimal)
				Expect(err).ToNot(HaveOccurred())

				plan := func(mgr installer.InstallConfigManager) files.WorkspacePlan {
					return mgr.GetInstallConfig().Codesphere.Plans.WorkspacePlans[1]
				}

				// Dev inherits the common default.
				Expect(plan(devManager).Name).To(Equal("Standard"))
				Expect(plan(devManager).MaxReplicas).To(Equal(3))

				// Minimal and production override the name and replicas.
				Expect(plan(minimalManager).Name).To(Equal("Standard Developer"))
				Expect(plan(minimalManager).MaxReplicas).To(Equal(1))
				Expect(plan(prodManager).Name).To(Equal("Standard Developer"))
				Expect(plan(prodManager).MaxReplicas).To(Equal(3))
			})
		})
	})

	Describe("Profile Constants", func() {
		It("should have correct profile constant values", func() {
			Expect(installer.ProfileDev).To(Equal("dev"))
			Expect(installer.ProfileDevelopment).To(Equal("development"))
			Expect(installer.ProfileProd).To(Equal("prod"))
			Expect(installer.ProfileProduction).To(Equal("production"))
			Expect(installer.ProfileMinimal).To(Equal("minimal"))
		})
	})
})

func getAuthServiceRequests(config *files.RootConfig) map[string]string {
	authService := inttesting.MustMap[any](inttesting.MustMap[any](inttesting.MustMap[any](config.Codesphere.Override["global"])["services"])["auth_service"])
	return inttesting.MustMap[string](authService["requests"])
}
