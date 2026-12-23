// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/codesphere-cloud/oms/cli/cmd"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("oms set secret", func() {
	const cert = "-----BEGIN CERTIFICATE-----\nabc\n\nxyz\n-----END CERTIFICATE-----\n"

	var (
		path   string
		store  vault.Vault
		output bytes.Buffer
	)

	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "vault.yaml")

		output.Reset()

		var err error

		store, err = vault.New(vault.TypePlain, vault.Options{Path: path})
		Expect(err).NotTo(HaveOccurred())
	})

	run := func(input string, args ...string) error {
		root := cmd.GetRootCmd()
		root.SetArgs(append([]string{"set", "secret", "key", "--vault", path, "--vault-type", "plain"}, args...))
		root.SetIn(strings.NewReader(input))
		root.SetOut(&output)
		root.SetErr(&output)

		return root.Execute()
	}

	load := func() *files.InstallVault {
		GinkgoHelper()

		data, err := store.Load()
		Expect(err).NotTo(HaveOccurred())

		return data
	}

	It("reads a certificate from a file and rotates it via stdin without losing its filename", func() {
		source := filepath.Join(filepath.Dir(path), "cert.pem")
		Expect(os.WriteFile(source, []byte(cert), 0600)).To(Succeed())
		Expect(run("", "--file", source, "--file-name", "tls.crt")).To(Succeed())
		Expect(load().GetSecret("key").File).To(Equal(&files.SecretFile{Name: "tls.crt", Content: cert}))

		renewed := strings.ReplaceAll(cert, "abc", "def")
		Expect(run(renewed, "--stdin")).To(Succeed())
		Expect(load().GetSecret("key").File).To(Equal(&files.SecretFile{Name: "tls.crt", Content: renewed}))
		Expect(output.String()).NotTo(ContainSubstring("CERTIFICATE"))
	})

	It("preserves multiline environment values, usernames and unrelated entries", func() {
		data := &files.InstallVault{}
		data.SetSecret(files.SecretEntry{Name: "key", Fields: &files.SecretFields{Username: "user", Password: "old"}})
		data.SetSecret(files.SecretEntry{Name: "other", Fields: &files.SecretFields{Password: "keep"}})
		Expect(store.Save(data)).To(Succeed())
		GinkgoT().Setenv("OMS_TEST_SECRET", "  a\nb  ")

		Expect(run("", "--env", "OMS_TEST_SECRET")).To(Succeed())

		saved := load()
		Expect(saved.GetSecret("key").Fields).To(Equal(&files.SecretFields{Username: "user", Password: "  a\nb  "}))
		Expect(saved.Password("other")).To(Equal("keep"))
	})

	It("prompts for one line when no source is specified", func() {
		reader, writer, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())

		original := os.Stdin
		os.Stdin = reader

		DeferCleanup(func() { os.Stdin = original; Expect(reader.Close()).To(Succeed()) })

		_, err = writer.WriteString("  password  \n")
		Expect(err).NotTo(HaveOccurred())
		Expect(writer.Close()).To(Succeed())

		Expect(run("")).To(Succeed())
		Expect(load().Password("key")).To(Equal("  password  "))
		Expect(output.String()).NotTo(ContainSubstring("password"))
	})

	It("rejects conflicting sources", func() {
		Expect(run(cert, "--stdin", "--env", "OMS_TEST_SECRET")).To(HaveOccurred())
		Expect(path).NotTo(BeAnExistingFile())
	})

	It("leaves an existing value intact on empty input or a missing source", func() {
		Expect(run("original", "--stdin")).To(Succeed())
		Expect(run("", "--stdin")).To(MatchError(ContainSubstring("empty")))
		Expect(run("", "--env", "OMS_TEST_UNSET_4527")).To(MatchError(ContainSubstring("unset")))
		Expect(run("", "--file", path+".missing")).To(HaveOccurred())
		Expect(load().Password("key")).To(Equal("original"))
	})
})
