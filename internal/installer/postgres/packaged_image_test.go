// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"github.com/codesphere-cloud/oms/internal/installer"
	"github.com/codesphere-cloud/oms/internal/installer/bom"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/postgres"
	"github.com/codesphere-cloud/oms/internal/util"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("packaged masterdata image", func() {
	const imageDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	var (
		pm       *installer.MockPackageManager
		registry *files.RegistryConfig
	)

	BeforeEach(func() {
		fileIO := util.NewMockFileIO(GinkgoT())
		pm = installer.NewMockPackageManager(GinkgoT())
		pm.EXPECT().FileIO().Return(fileIO)
		pm.EXPECT().GetDependencyPath(bom.IndexFilename).Return("bom-index.json")
		fileIO.EXPECT().ReadFile("bom-index.json").Return([]byte(`{
			"version":"v3",
			"components":[{
				"name":"ms-backend-postgres", "version":"2",
				"containerImages":{
					"postgis18_6":{"ref":"ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:18.6-3.6.4-standard-trixie", "digest":"`+imageDigest+`"},
					"postgis18_5":{"ref":"ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:18.5-3.6.4-standard-trixie"},
					"postgis17":{"ref":"ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:17.11-3.6.4-standard-trixie"},
					"postgis19":{"ref":"ghcr.io/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:19.1-3.6.4-standard-trixie"}
				}
			}]
		}`), nil)

		registry = &files.RegistryConfig{Server: "10.10.0.5:5000", ReplaceImagesInBom: true}
	})

	It("uses the highest packaged minor in the default PostgreSQL major and pins the mirrored digest", func() {
		image, err := postgres.PackagedImage(pm, registry, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("10.10.0.5:5000/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:18.6-3.6.4-standard-trixie@" + imageDigest))
	})

	It("uses the same packaged image and digest through the default Codesphere registry", func() {
		image, err := postgres.PackagedImage(pm, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("registry.codesphere.com/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:18.6-3.6.4-standard-trixie@" + imageDigest))
	})

	It("honors an explicit packaged PostgreSQL minor version", func() {
		image, err := postgres.PackagedImage(pm, registry, "18.5")
		Expect(err).NotTo(HaveOccurred())
		Expect(image).To(Equal("10.10.0.5:5000/codesphere-cloud/docker/ghcr.io/cloudnative-pg/postgis:18.5-3.6.4-standard-trixie"))
	})

	It("reports a requested PostgreSQL version missing from the package", func() {
		_, err := postgres.PackagedImage(pm, registry, "18.7")
		Expect(err).To(MatchError(ContainSubstring("no CNPG PostGIS image for PostgreSQL 18.7")))
	})
})
