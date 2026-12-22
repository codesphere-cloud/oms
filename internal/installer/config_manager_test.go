// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package installer_test

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/secrets"
)

type MockFileIO struct {
	files         map[string][]byte
	createError   error
	openError     error
	writeError    error
	existsResult  bool
	isDirResult   bool
	mkdirAllError error
}

func NewMockFileIO() *MockFileIO {
	return &MockFileIO{
		files: make(map[string][]byte),
	}
}

func (m *MockFileIO) Create(_ string) (*os.File, error) {
	if m.createError != nil {
		return nil, m.createError
	}

	return nil, nil
}

func (m *MockFileIO) CreateAndWrite(filePath string, data []byte, _ string) error {
	if m.writeError != nil {
		return m.writeError
	}

	m.files[filePath] = data

	return nil
}

func (m *MockFileIO) CreateTemp(dir, pattern string) (string, error) {
	path := filepath.Join(dir, pattern+"mock")
	m.files[path] = nil

	return path, nil
}

func (m *MockFileIO) Rename(oldPath, newPath string) error {
	m.files[newPath] = m.files[oldPath]
	delete(m.files, oldPath)

	return nil
}

func (m *MockFileIO) Open(_ string) (*os.File, error) {
	if m.openError != nil {
		return nil, m.openError
	}

	return nil, nil
}

func (m *MockFileIO) OpenAppend(_ string) (*os.File, error) {
	return nil, nil
}

func (m *MockFileIO) Exists(path string) bool {
	_, exists := m.files[path]
	return exists || m.existsResult
}

func (m *MockFileIO) IsDirectory(_ string) (bool, error) {
	return m.isDirResult, nil
}

func (m *MockFileIO) MkdirAll(_ string, _ os.FileMode) error {
	return m.mkdirAllError
}

func (m *MockFileIO) OpenFile(_ string, _ int, _ os.FileMode) (*os.File, error) {
	return nil, nil
}

func (m *MockFileIO) WriteFile(filename string, data []byte, _ os.FileMode) error {
	if m.writeError != nil {
		return m.writeError
	}

	m.files[filename] = data

	return nil
}

func (m *MockFileIO) ReadDir(_ string) ([]os.DirEntry, error) {
	return nil, nil
}

func (m *MockFileIO) ReadFile(filename string) ([]byte, error) {
	if data, ok := m.files[filename]; ok {
		return data, nil
	}

	return nil, os.ErrNotExist
}

func (m *MockFileIO) Remove(path string) error {
	delete(m.files, path)
	return nil
}

func (m *MockFileIO) Chmod(_ string, _ os.FileMode) error {
	return nil
}

func (m *MockFileIO) GetFileContent(path string) []byte {
	return m.files[path]
}

type MockFile struct {
	*bytes.Buffer
	closed bool
}

func (m *MockFile) Close() error {
	m.closed = true
	return nil
}

var _ = Describe("ConfigManager", func() {
	var (
		configManager *installer.InstallConfig
	)

	BeforeEach(func() {
		manager := newPlainInstallConfigManager()
		configManager = manager.(*installer.InstallConfig)
	})

	Describe("NewInstallConfigManager", func() {
		It("should create a new config manager", func() {
			manager := newPlainInstallConfigManager()
			Expect(manager).ToNot(BeNil())
		})
	})

	Describe("IsValidIP", func() {
		It("should validate correct IPv4 addresses", func() {
			Expect(installer.IsValidIP("192.168.1.1")).To(BeTrue())
			Expect(installer.IsValidIP("10.0.0.1")).To(BeTrue())
			Expect(installer.IsValidIP("127.0.0.1")).To(BeTrue())
		})

		It("should validate correct IPv6 addresses", func() {
			Expect(installer.IsValidIP("::1")).To(BeTrue())
			Expect(installer.IsValidIP("2001:db8::1")).To(BeTrue())
		})

		It("should reject invalid IP addresses", func() {
			Expect(installer.IsValidIP("256.1.1.1")).To(BeFalse())
			Expect(installer.IsValidIP("not-an-ip")).To(BeFalse())
			Expect(installer.IsValidIP("")).To(BeFalse())
			Expect(installer.IsValidIP("192.168.1")).To(BeFalse())
		})
	})

	Describe("ValidateInstallConfig", func() {
		Context("with nil config", func() {
			It("should return error", func() {
				configManager.Config = nil
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(HaveLen(1))
				Expect(errors[0]).To(ContainSubstring("config not set"))
			})
		})

		Context("with empty config", func() {
			It("should return multiple validation errors", func() {
				configManager.Config = &files.RootConfig{}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(BeEmpty())
			})
		})

		Context("datacenter validation", func() {
			It("should require datacenter ID", func() {
				configManager.Config.Datacenter.ID = 0
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("datacenter ID is required")))
			})

			It("should require datacenter name", func() {
				configManager.Config.Datacenter.Name = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("datacenter name is required")))
			})

			It("should reject a default data center that is not configured", func() {
				configManager.Config.Datacenter = files.DatacenterConfig{ID: 1, Name: "primary"}
				configManager.Config.DefaultDataCenterID = 2
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring(".defaultDataCenterId 2 is not one")))
			})
		})

		Context("postgres validation", func() {
			It("should require postgres mode", func() {
				configManager.Config.Postgres.Mode = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("postgres mode is required")))
			})

			It("should reject invalid postgres mode", func() {
				configManager.Config.Postgres.Mode = "invalid"
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("invalid postgres mode")))
			})

			Context("install mode", func() {
				BeforeEach(func() {
					configManager.Config.Postgres.Mode = "install"
				})

				It("should require primary configuration", func() {
					configManager.Config.Postgres.Primary = nil
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("postgres primary configuration is required")))
				})

				It("should require primary IP", func() {
					configManager.Config.Postgres.Mode = "install"
					configManager.Config.Postgres.Primary = &files.PostgresPrimaryConfig{
						IP:       "",
						Hostname: "pg-primary",
					}
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("postgres primary IP is required")))
				})

				It("should require primary hostname", func() {
					configManager.Config.Postgres.Mode = "install"
					configManager.Config.Postgres.Primary = &files.PostgresPrimaryConfig{
						IP:       "10.50.0.2",
						Hostname: "",
					}
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("postgres primary hostname is required")))
				})

				It("should reject an external server address", func() {
					configManager.Config.Postgres.Primary = &files.PostgresPrimaryConfig{
						IP:       "10.50.0.2",
						Hostname: "pg-primary",
					}
					configManager.Config.Postgres.ServerAddress = "postgres.example.com:5432"

					errors := configManager.ValidateInstallConfig()

					Expect(errors).To(ContainElement(ContainSubstring("postgres.serverAddress must not be set when postgres.mode is 'install'")))
				})
			})

			Context("external mode", func() {
				It("should require server address", func() {
					configManager.Config.Postgres.Mode = "external"
					configManager.Config.Postgres.ServerAddress = ""
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("postgres server address is required")))
				})
			})
		})

		Context("openBao validation", func() {
			BeforeEach(func() {
				configManager.Config.Codesphere.OpenBao = &files.OpenBaoConfig{
					URI:    "https://openbao.example.com",
					Engine: "openbao-engine",
					User:   "fake-user",
				}
			})

			It("should require OpenBao URI", func() {
				configManager.Config.Codesphere.OpenBao.URI = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenBao URI is required")))
			})

			It("should require OpenBao engine", func() {
				configManager.Config.Codesphere.OpenBao.Engine = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenBao engine name is required")))
			})

			It("should require OpenBao user", func() {
				configManager.Config.Codesphere.OpenBao.User = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenBao username is required")))
			})

			It("should validate OpenBao URI format", func() {
				configManager.Config.Codesphere.OpenBao.URI = "not-a-valid-url"
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenBao URI must be a valid URL")))
			})

			It("should require OpenBao password in vault", func() {
				configManager.Vault = &files.InstallVault{
					Secrets: []files.SecretEntry{
						{Name: "cephSshPrivateKey"},
					},
				}
				errors := configManager.ValidateVault()
				Expect(errors).To(ContainElement(ContainSubstring("required OpenBao secret missing: openBaoPassword")))
			})
		})

		Context("ACME validation", func() {
			BeforeEach(func() {
				configManager.Config.Codesphere.CertIssuer = &files.CertIssuerConfig{
					Type: files.CertIssuerTypeACME,
					Acme: &files.ACMEConfig{
						EABKeyID: "eab-key-id",
					},
				}
			})

			It("should not error when only the primary EAB key ID is set", func() {
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(ContainElement(ContainSubstring("EAB key ID")))
			})

			It("should not error when the EAB key IDs differ", func() {
				configManager.Config.Codesphere.CertIssuer.Acme.CustomDomainsEABKeyID = "custom-domains-eab-key-id"
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(ContainElement(ContainSubstring("EAB key ID")))
			})

			It("should error when the EAB key IDs are the same", func() {
				configManager.Config.Codesphere.CertIssuer.Acme.CustomDomainsEABKeyID = "eab-key-id"
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("ACME EAB key ID and custom-domains EAB key ID must be different")))
			})
		})

		Context("ssh workspace proxy validation", func() {
			It("should reject an invalid service type", func() {
				configManager.Config.Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
					Service: &files.SSHWorkspaceProxyServiceConfig{Type: "ExternalName"},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("invalid codesphere.sshWorkspaceProxy.service.type")))
			})

			It("should reject a load balancer IP for a NodePort service", func() {
				configManager.Config.Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
					Service: &files.SSHWorkspaceProxyServiceConfig{Type: "NodePort", LoadBalancerIP: "203.0.113.22"},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("loadBalancerIP requires service type LoadBalancer")))
			})

			It("should accept a valid service", func() {
				configManager.Config.Codesphere.SSHWorkspaceProxy = &files.SSHWorkspaceProxyConfig{
					Service: &files.SSHWorkspaceProxyServiceConfig{Type: "NodePort", NodePort: 30022},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(ContainElement(ContainSubstring("sshWorkspaceProxy")))
			})
		})

		Context("openfga backups validation", func() {
			It("should require destinationPath and endpointURL when enabled", func() {
				configManager.Config.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{
					Enabled: true,
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("openfga backups destinationPath is required")))
				Expect(errors).To(ContainElement(ContainSubstring("openfga backups endpointURL is required")))
			})

			It("should pass when enabled with required fields set", func() {
				configManager.Config.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{
					Enabled:         true,
					DestinationPath: "s3://backup-openfga-dev",
					EndpointURL:     "https://storage.googleapis.com",
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(ContainElement(ContainSubstring("openfga backups")))
			})

			It("should not require fields when disabled", func() {
				configManager.Config.Codesphere.OpenfgaBackups = &files.OpenfgaBackupsConfig{
					Enabled: false,
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).ToNot(ContainElement(ContainSubstring("openfga backups")))
			})
		})

		Context("openFga validation", func() {
			It("should accept an absent openFga block", func() {
				configManager.Config.Codesphere.OpenFga = nil
				errors := configManager.ValidateInstallConfig()
				Expect(errors).NotTo(ContainElement(ContainSubstring("OpenFGA")))
			})

			It("should require an apiUrl when the data center does not deploy OpenFGA", func() {
				deploy := false
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{Deploy: &deploy}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenFGA apiUrl is required")))
			})

			It("should validate the apiUrl format", func() {
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{APIURL: "not-a-valid-url"}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenFGA apiUrl must be a valid URL")))
			})

			It("should require a host when exposing OpenFGA", func() {
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{
					Expose: &files.OpenFgaExposeConfig{Enabled: true},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("OpenFGA expose host is required")))
			})

			It("should reject exposing an OpenFGA the data center does not deploy", func() {
				deploy := false
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{
					Deploy: &deploy,
					APIURL: "https://openfga.1.cs.example.com",
					Expose: &files.OpenFgaExposeConfig{Enabled: true, Host: "openfga.2.cs.example.com"},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("cannot be exposed by a data center that does not deploy it")))
			})

			It("should accept a data center that deploys and exposes OpenFGA", func() {
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{
					APIURL: "https://openfga.1.cs.example.com",
					Expose: &files.OpenFgaExposeConfig{Enabled: true, Host: "openfga.1.cs.example.com"},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).NotTo(ContainElement(ContainSubstring("OpenFGA")))
			})
		})

		Context("pgOperator validation", func() {
			It("with OpenFGA deployed by default and pgOperator disabled, validating reports the disabled operator", func() {
				configManager.Config.Codesphere.OpenFga = nil
				configManager.Config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("cluster.pgOperator.enabled must be true when this data center deploys OpenFGA")))
			})

			It("with OpenFGA deploy true and pgOperator disabled, validating reports the disabled operator", func() {
				deploy := true
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{Deploy: &deploy}
				configManager.Config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("cluster.pgOperator.enabled must be true")))
			})

			It("with OpenFGA not deployed and pgOperator disabled, validating accepts the operator setting", func() {
				deploy := false
				configManager.Config.Codesphere.OpenFga = &files.OpenFgaConfig{Deploy: &deploy, APIURL: "https://openfga.1.cs.example.com"}
				configManager.Config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).NotTo(ContainElement(ContainSubstring("pgOperator")))
			})

			It("with OpenFGA deployed and pgOperator disabled but managed externally, validating accepts the operator setting", func() {
				configManager.Config.Codesphere.OpenFga = nil
				configManager.Config.Cluster.PgOperator = &files.PgOperatorConfig{Enabled: false, ManagedExternally: true}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).NotTo(ContainElement(ContainSubstring("pgOperator")))
			})

			It("with OpenFGA deployed and pgOperator unset, validating accepts the operator setting", func() {
				configManager.Config.Codesphere.OpenFga = nil
				configManager.Config.Cluster.PgOperator = nil
				errors := configManager.ValidateInstallConfig()
				Expect(errors).NotTo(ContainElement(ContainSubstring("pgOperator")))
			})
		})

		Context("ceph validation", func() {
			It("should require at least one Ceph host", func() {
				configManager.Config.Ceph.Hosts = []files.CephHost{}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("at least one Ceph host is required")))
			})

			It("should validate Ceph host IPs", func() {
				configManager.Config.Ceph.Hosts = []files.CephHost{
					{Hostname: "ceph-0", IPAddress: "invalid-ip", IsMaster: true},
				}
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("invalid Ceph host IP")))
			})
		})

		Context("kubernetes validation", func() {
			Context("managed by Codesphere", func() {
				BeforeEach(func() {
					configManager.Config.Kubernetes.ManagedByCodesphere = true
				})

				It("should require at least one control plane node", func() {
					configManager.Config.Kubernetes.ControlPlanes = []files.K8sNode{}
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("at least one K8s control plane node is required")))
				})
			})

			Context("external cluster", func() {
				BeforeEach(func() {
					configManager.Config.Kubernetes.ManagedByCodesphere = false
				})

				It("should require pod CIDR", func() {
					configManager.Config.Kubernetes.PodCIDR = ""
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("pod CIDR is required")))
				})

				It("should require service CIDR", func() {
					configManager.Config.Kubernetes.ServiceCIDR = ""
					errors := configManager.ValidateInstallConfig()
					Expect(errors).To(ContainElement(ContainSubstring("service CIDR is required")))
				})
			})
		})

		Context("codesphere validation", func() {
			It("should require Codesphere domain", func() {
				configManager.Config.Codesphere.Domain = ""
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(ContainElement(ContainSubstring("Codesphere domain is required")))
			})
		})

		Context("deploy config validation", func() {
			deployConfig := files.DeployConfig{Images: map[string]files.ImageConfig{"ubuntu-24.04": {}}}

			It("deploy config and nonzero pooled instances -> ambiguity error", func() {
				configManager.Config.Codesphere.DeployConfig = deployConfig
				configManager.Config.Codesphere.Plans.HostingPlans = map[int]files.HostingPlan{1: {PooledInstances: ptr.To(1)}}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).To(ContainElement(ContainSubstring(".pooledInstances is ambiguous")))
			})

			It("deploy config and zero pooled instances -> no ambiguity error", func() {
				configManager.Config.Codesphere.DeployConfig = deployConfig
				configManager.Config.Codesphere.Plans.HostingPlans = map[int]files.HostingPlan{1: {PooledInstances: ptr.To(0)}, 2: {}}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).NotTo(ContainElement(ContainSubstring(".pooledInstances is ambiguous")))
			})

			It("pooled instances without a deploy config -> no ambiguity error", func() {
				configManager.Config.Codesphere.DeployConfig = files.DeployConfig{}
				configManager.Config.Codesphere.Plans.HostingPlans = map[int]files.HostingPlan{1: {PooledInstances: ptr.To(1)}}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).NotTo(ContainElement(ContainSubstring(".pooledInstances is ambiguous")))
			})
		})

		Context("workspace image build validation", func() {
			agentWithDockerfile := &files.ImageRef{BomRef: "workspace-agent-24.04", Dockerfile: "Dockerfile.agent"}

			It("agent Dockerfile without a registry -> registry error", func() {
				configManager.Config.Registry = nil
				configManager.Config.Codesphere.WorkspaceImages = &files.WorkspaceImagesConfig{Agent: agentWithDockerfile}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).To(ContainElement(ContainSubstring("Dockerfile.agent requires registry.server")))
			})

			It("deploy config flavor Dockerfile with an empty registry server -> registry error", func() {
				configManager.Config.Registry = &files.RegistryConfig{}
				configManager.Config.Codesphere.DeployConfig = files.DeployConfig{Images: map[string]files.ImageConfig{
					"ubuntu-24.04": {Flavors: map[string]files.FlavorConfig{"gpu": {Image: files.ImageRef{Dockerfile: "Dockerfile.gpu"}}}},
				}}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).To(ContainElement(ContainSubstring("Dockerfile.gpu requires registry.server")))
			})

			It("agent Dockerfile with a registry -> no registry error", func() {
				configManager.Config.Registry = &files.RegistryConfig{Server: "registry.example.com"}
				configManager.Config.Codesphere.WorkspaceImages = &files.WorkspaceImagesConfig{Agent: agentWithDockerfile}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).NotTo(ContainElement(ContainSubstring("requires registry.server")))
			})

			It("Dockerfile next to an explicit image name -> no registry error", func() {
				configManager.Config.Registry = nil
				configManager.Config.Codesphere.WorkspaceImages = &files.WorkspaceImagesConfig{
					Agent: &files.ImageRef{ImageName: "registry.example.com/agent", Dockerfile: "Dockerfile.agent"},
				}

				errors := configManager.ValidateInstallConfig()

				Expect(errors).NotTo(ContainElement(ContainSubstring("requires registry.server")))
			})
		})

		Context("with valid configuration", func() {
			BeforeEach(func() {
				configManager.Config = &files.RootConfig{
					Datacenter: files.DatacenterConfig{
						ID:   1,
						Name: "test-dc",
					},
					Postgres: files.PostgresConfig{
						Mode: "install",
						Primary: &files.PostgresPrimaryConfig{
							IP:       "10.50.0.2",
							Hostname: "pg-primary",
						},
					},
					Ceph: files.CephConfig{
						Hosts: []files.CephHost{
							{Hostname: "ceph-0", IPAddress: "10.53.101.2", IsMaster: true},
						},
					},
					Kubernetes: files.KubernetesConfig{
						ManagedByCodesphere: true,
						ControlPlanes:       []files.K8sNode{{IPAddress: "10.50.0.2"}},
					},
					Codesphere: files.CodesphereConfig{
						Domain:   "codesphere.example.com",
						PublicIP: "203.0.113.10",
					},
				}
			})

			It("should return no errors", func() {
				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(BeEmpty())
			})

			It("requires the Codesphere public IP", func() {
				configManager.Config.Codesphere.PublicIP = ""

				errors := configManager.ValidateInstallConfig()

				Expect(errors).To(ConsistOf(ContainSubstring("codesphere.publicIp is required")))
			})

			It("rejects an invalid Codesphere public IP", func() {
				configManager.Config.Codesphere.PublicIP = "not-an-ip"

				errors := configManager.ValidateInstallConfig()

				Expect(errors).To(ConsistOf("invalid codesphere.publicIp: not-an-ip"))
			})
		})
	})

	Describe("ValidateVault", func() {
		Context("with nil vault", func() {
			It("should return error", func() {
				configManager.Vault = nil
				errors := configManager.ValidateVault()
				Expect(errors).To(HaveLen(1))
				Expect(errors[0]).To(ContainSubstring("vault not set"))
			})
		})

		Context("with empty vault", func() {
			It("should return errors for missing required secrets", func() {
				configManager.Vault = &files.InstallVault{
					Secrets: []files.SecretEntry{},
				}
				errors := configManager.ValidateVault()
				Expect(errors).ToNot(BeEmpty())
				Expect(errors).To(ContainElement(ContainSubstring("cephSshPrivateKey")))
				Expect(errors).To(ContainElement(ContainSubstring("selfSignedCaKeyPem")))
				Expect(errors).To(ContainElement(ContainSubstring("domainAuthPrivateKey")))
				Expect(errors).To(ContainElement(ContainSubstring("domainAuthPublicKey")))
				Expect(errors).To(ContainElement(ContainSubstring("wsProxyAgentGrantIdSecret")))
			})
		})

		Context("with valid vault", func() {
			BeforeEach(func() {
				configManager.Vault = &files.InstallVault{
					Secrets: []files.SecretEntry{
						{Name: "tokenPrivateKey"},
						{Name: "tokenPublicKey"},
						{Name: "cephSshPrivateKey"},
						{Name: "selfSignedCaKeyPem"},
						{Name: "domainAuthPrivateKey"},
						{Name: "domainAuthPublicKey"},
						{Name: "wsProxyAgentGrantIdSecret", Fields: &files.SecretFields{Password: "codesphere-test-grant-id-secret"}},
					},
				}
			})

			It("should return no errors", func() {
				errors := configManager.ValidateVault()
				Expect(errors).To(BeEmpty())
			})

			It("rejects an agent grant id secret without a password, as the install does", func() {
				configManager.Vault.SetSecret(files.SecretEntry{Name: "wsProxyAgentGrantIdSecret"})

				errors := configManager.ValidateVault()
				Expect(errors).To(ConsistOf("required secret missing or without a password: wsProxyAgentGrantIdSecret"))
			})

			It("requires the username and password of every additional registry", func() {
				configManager.Config.AdditionalRegistries = []files.AdditionalRegistryConfig{
					{Name: "codesphere", Registry: "registry.codesphere.com"},
					{Name: "other", Registry: "other.example.com"},
				}
				configManager.Vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryUsername"})
				configManager.Vault.SetSecret(files.SecretEntry{Name: "codesphereRegistryPassword"})
				configManager.Vault.SetSecret(files.SecretEntry{Name: "otherRegistryPassword"})

				errors := configManager.ValidateVault()
				Expect(errors).To(ConsistOf("required secret for additional registry other missing: otherRegistryUsername"))
			})
		})

		Context("with partial vault", func() {
			It("should return errors for missing secrets only", func() {
				configManager.Vault = &files.InstallVault{
					Secrets: []files.SecretEntry{
						{Name: "cephSshPrivateKey"},
						{Name: "selfSignedCaKeyPem"},
					},
				}
				errors := configManager.ValidateVault()
				Expect(errors).To(HaveLen(5))
				Expect(errors).To(ContainElement(ContainSubstring("domainAuthPrivateKey")))
				Expect(errors).To(ContainElement(ContainSubstring("domainAuthPublicKey")))
			})
		})
	})

	Describe("GetInstallConfig", func() {
		It("should return the current config", func() {
			testConfig := &files.RootConfig{
				Datacenter: files.DatacenterConfig{
					ID:   42,
					Name: "test",
				},
			}
			configManager.Config = testConfig

			result := configManager.GetInstallConfig()
			Expect(result).To(Equal(testConfig))
			Expect(result.Datacenter.ID).To(Equal(42))
		})
	})

	Describe("AddConfigComments", func() {
		It("should add header comments to YAML data", func() {
			yamlData := []byte("datacenter:\n  id: 1\n")
			result := installer.AddConfigComments(yamlData)

			resultStr := string(result)
			Expect(resultStr).To(ContainSubstring("Codesphere Installer Configuration"))
			Expect(resultStr).To(ContainSubstring("Generated by OMS CLI"))
			Expect(resultStr).To(ContainSubstring("datacenter:"))
		})
	})

	Describe("AddVaultComments", func() {
		It("should add security warning header to vault YAML", func() {
			yamlData := []byte("secrets:\n  - name: test\n")
			result := installer.AddVaultComments(yamlData)

			resultStr := string(result)
			Expect(resultStr).To(ContainSubstring("Codesphere Installer Secrets"))
			Expect(resultStr).To(ContainSubstring("IMPORTANT: This file contains sensitive information!"))
			Expect(resultStr).To(ContainSubstring("SOPS"))
			Expect(resultStr).To(ContainSubstring("Age"))
			Expect(resultStr).To(ContainSubstring("secrets:"))
		})
	})

	Describe("WriteInstallConfig", func() {
		It("should return error if config is nil", func() {
			configManager.Config = nil
			err := configManager.WriteInstallConfig("/tmp/config.yaml", false)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("no configuration provided"))
		})
	})

	Describe("WriteVault", func() {
		It("writes independently of the install config", func() {
			configManager.Config = nil
			vaultPath := filepath.Join(GinkgoT().TempDir(), "vault.yaml")
			Expect(configManager.WriteVault(vaultPath, false)).To(Succeed())
			Expect(vaultPath).To(BeAnExistingFile())
		})
	})

	Describe("Integration Tests", func() {
		Context("full configuration lifecycle", func() {
			It("should apply profile, validate, and prepare for write", func() {
				err := configManager.ApplyProfile("dev")
				Expect(err).ToNot(HaveOccurred())

				errors := configManager.ValidateInstallConfig()
				Expect(errors).To(BeEmpty())

				config := configManager.GetInstallConfig()
				Expect(config).ToNot(BeNil())
				Expect(config.Datacenter.Name).To(Equal("dev"))
			})

			It("should generate secrets and create valid vault", func() {
				err := configManager.ApplyProfile("prod")
				Expect(err).ToNot(HaveOccurred())

				err = configManager.GenerateSecrets(secrets.DefaultSSHKeyType)
				Expect(err).ToNot(HaveOccurred())

				errors := configManager.ValidateVault()
				Expect(errors).To(BeEmpty())
			})
		})

		Context("vault deduplication on re-write", func() {
			It("should not produce duplicate vault entries when WriteVault is called after loading existing vault", func() {
				vaultPath := filepath.Join(GinkgoT().TempDir(), "vault.yaml")

				err := configManager.ApplyProfile("prod")
				Expect(err).ToNot(HaveOccurred())

				err = configManager.GenerateSecrets(secrets.DefaultSSHKeyType)
				Expect(err).ToNot(HaveOccurred())

				// First write via WriteVault
				err = configManager.WriteVault(vaultPath, false)
				Expect(err).ToNot(HaveOccurred())

				firstVaultBytes, err := os.ReadFile(vaultPath)
				Expect(err).NotTo(HaveOccurred())
				Expect(firstVaultBytes).ToNot(BeEmpty())

				// Load the written vault back
				vault := &files.InstallVault{}
				err = vault.Unmarshal(firstVaultBytes)
				Expect(err).ToNot(HaveOccurred())

				configManager.Vault = vault

				// Re-write vault (simulating a second run)
				err = configManager.WriteVault(vaultPath, false)
				Expect(err).ToNot(HaveOccurred())

				secondVaultBytes, err := os.ReadFile(vaultPath)
				Expect(err).NotTo(HaveOccurred())
				Expect(secondVaultBytes).To(Equal(firstVaultBytes),
					"serialized vault should be identical after load and re-write")
			})
		})

		Context("full bootstrap re-run simulation", func() {
			It("should preserve matching cert/key pairs across write → load → merge → re-write cycle", func() {
				mockIO := NewMockFileIO()
				configManager.SetFileIO(mockIO)

				vaultPath := filepath.Join(GinkgoT().TempDir(), "vault.yaml")
				vaultPath2 := filepath.Join(GinkgoT().TempDir(), "vault2.yaml")

				// --- First run: generate everything from scratch ---
				err := configManager.ApplyProfile("prod")
				Expect(err).ToNot(HaveOccurred())

				err = configManager.GenerateSecrets(secrets.DefaultSSHKeyType)
				Expect(err).ToNot(HaveOccurred())

				// Verify cert/key pair matches after initial generation
				primaryKeySecret := configManager.Vault.GetSecret("postgresPrimaryServerKeyPem")
				Expect(primaryKeySecret).ToNot(BeNil())
				err = secrets.ValidateCertKeyPair(
					configManager.Config.Postgres.Primary.SSLConfig.ServerCertPem,
					primaryKeySecret.File.Content,
				)
				Expect(err).ToNot(HaveOccurred(), "cert/key should match after initial generation")

				// Save the original cert and key for later comparison
				origCert := configManager.Config.Postgres.Primary.SSLConfig.ServerCertPem
				origKey := primaryKeySecret.File.Content

				Expect(origCert).ToNot(BeEmpty())
				Expect(origKey).ToNot(BeEmpty())

				// Write config and vault
				err = configManager.WriteInstallConfig("/tmp/config.yaml", false)
				Expect(err).ToNot(HaveOccurred())
				err = configManager.WriteVault(vaultPath, false)
				Expect(err).ToNot(HaveOccurred())

				// --- Second run: simulate loading existing files ---
				configManager2 := newPlainInstallConfigManager().(*installer.InstallConfig)
				configManager2.SetFileIO(mockIO)

				// Reload config from written YAML
				configBytes := mockIO.GetFileContent("/tmp/config.yaml")
				Expect(configBytes).ToNot(BeNil())

				config2 := files.NewRootConfig()
				err = config2.Unmarshal(configBytes)
				Expect(err).ToNot(HaveOccurred())

				configManager2.Config = &config2

				Expect(configManager2.Config.Postgres.Primary.SSLConfig.ServerCertPem).To(Equal(origCert),
					"cert should be in config.yaml")

				// Reload vault from written YAML
				vaultBytes, err := mockIO.ReadFile(vaultPath)
				Expect(err).NotTo(HaveOccurred())
				Expect(vaultBytes).ToNot(BeNil())

				vault2 := &files.InstallVault{}
				err = vault2.Unmarshal(vaultBytes)
				Expect(err).ToNot(HaveOccurred())

				configManager2.Vault = vault2

				// Private key lives in vault, not config
				primaryKey2 := configManager2.Vault.GetSecret("postgresPrimaryServerKeyPem")
				Expect(primaryKey2).ToNot(BeNil())
				Expect(primaryKey2.File.Content).To(Equal(origKey),
					"private key should be preserved in vault after reload")

				// Cert/key should still match
				err = secrets.ValidateCertKeyPair(
					configManager2.Config.Postgres.Primary.SSLConfig.ServerCertPem,
					primaryKey2.File.Content,
				)
				Expect(err).ToNot(HaveOccurred(), "cert/key should match after load from vault")

				// Write vault again
				err = configManager2.WriteVault(vaultPath2, false)
				Expect(err).ToNot(HaveOccurred())

				// Verify no duplicates in re-written vault
				vault3 := &files.InstallVault{}
				vaultBytes2, err := mockIO.ReadFile(vaultPath2)
				Expect(err).NotTo(HaveOccurred())
				err = vault3.Unmarshal(vaultBytes2)
				Expect(err).ToNot(HaveOccurred())

				nameCount := make(map[string]int)
				for _, secret := range vault3.Secrets {
					nameCount[secret.Name]++
				}

				for name, count := range nameCount {
					Expect(count).To(Equal(1), "secret '%s' has %d entries (expected 1) — duplication bug!", name, count)
				}

				// Verify the key in re-written vault still matches the cert
				var rewrittenKey string

				for _, secret := range vault3.Secrets {
					if secret.Name == "postgresPrimaryServerKeyPem" && secret.File != nil {
						rewrittenKey = secret.File.Content
					}
				}

				Expect(rewrittenKey).To(Equal(origKey),
					"re-written vault should contain the same key")
				err = secrets.ValidateCertKeyPair(
					configManager2.Config.Postgres.Primary.SSLConfig.ServerCertPem,
					rewrittenKey,
				)
				Expect(err).ToNot(HaveOccurred(), "cert/key should match in re-written vault")
			})
		})
	})
})

// Bootstrap vault loading guards against "vault file prod.vault.yaml is SOPS-encrypted, but
// vault type is plain", which broke bootstrapping with a vault from `oms init install-config`.
var _ = Describe("Bootstrap vault loading", func() {
	var (
		vaultPath string
		ageKey    string
	)

	BeforeEach(func() {
		vaultPath, ageKey = writeVaultFile(GinkgoT().TempDir(), &files.InstallVault{Secrets: []files.SecretEntry{
			{Name: "registryPassword", Fields: &files.SecretFields{Password: "ghcr-token"}},
		}})
	})

	It("loads an existing SOPS-encrypted vault with the auto backend", func() {
		manager, err := installer.NewAutoInstallConfigManager(ageKey)
		Expect(err).NotTo(HaveOccurred())

		Expect(manager.LoadVaultFromFileOrCreate(vaultPath)).To(Succeed())
		Expect(manager.GetVault().GetSecret("registryPassword").Fields.Password).To(Equal("ghcr-token"))
	})

	It("re-encrypts a loaded SOPS vault when it is written back", func() {
		manager, err := installer.NewAutoInstallConfigManager(ageKey)
		Expect(err).NotTo(HaveOccurred())
		Expect(manager.LoadVaultFromFileOrCreate(vaultPath)).To(Succeed())

		manager.GetVault().SetSecret(files.SecretEntry{Name: "extra", Fields: &files.SecretFields{Password: "value"}})
		Expect(manager.WriteVault(vaultPath, false)).To(Succeed())

		raw, err := os.ReadFile(vaultPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring("sops"))

		reloaded, err := installer.NewAutoInstallConfigManager(ageKey)
		Expect(err).NotTo(HaveOccurred())
		Expect(reloaded.LoadVaultFromFileOrCreate(vaultPath)).To(Succeed())
		Expect(reloaded.GetVault().GetSecret("extra").Fields.Password).To(Equal("value"))
	})
})
