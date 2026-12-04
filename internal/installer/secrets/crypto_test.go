// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"crypto/x509"
	"encoding/pem"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
)

var _ = Describe("ParseSSHKeyType", func() {
	It("defaults an empty value to ECDSA", func() {
		Expect(ParseSSHKeyType("")).To(Equal(SSHKeyTypeECDSA))
	})

	It("accepts ecdsa regardless of case and surrounding whitespace", func() {
		Expect(ParseSSHKeyType(" ECDSA ")).To(Equal(SSHKeyTypeECDSA))
	})

	It("accepts rsa", func() {
		Expect(ParseSSHKeyType("rsa")).To(Equal(SSHKeyTypeRSA))
	})

	It("rejects an unsupported key type", func() {
		_, err := ParseSSHKeyType("ed25519")
		Expect(err).To(MatchError(ContainSubstring(`unsupported SSH key type "ed25519"`)))
	})
})

var _ = Describe("GenerateSSHKeyPair", func() {
	It("generates an ECDSA P-384 key pair in the OpenSSH format", func() {
		privKey, pubKey, err := GenerateSSHKeyPair(SSHKeyTypeECDSA)
		Expect(err).NotTo(HaveOccurred())

		Expect(privKey).To(HavePrefix("-----BEGIN OPENSSH PRIVATE KEY-----"))

		signer, err := ssh.ParsePrivateKey([]byte(privKey))
		Expect(err).NotTo(HaveOccurred())
		Expect(signer.PublicKey().Type()).To(Equal(ssh.KeyAlgoECDSA384))

		parsedPubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubKey))
		Expect(err).NotTo(HaveOccurred())
		Expect(parsedPubKey.Marshal()).To(Equal(signer.PublicKey().Marshal()))
	})

	It("generates an RSA-4096 key pair in the PKCS#1 format", func() {
		privKey, pubKey, err := GenerateSSHKeyPair(SSHKeyTypeRSA)
		Expect(err).NotTo(HaveOccurred())

		block, _ := pem.Decode([]byte(privKey))
		Expect(block).NotTo(BeNil())
		Expect(block.Type).To(Equal("RSA PRIVATE KEY"))

		rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		Expect(err).NotTo(HaveOccurred())
		Expect(rsaKey.N.BitLen()).To(Equal(4096))

		parsedPubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubKey))
		Expect(err).NotTo(HaveOccurred())
		Expect(parsedPubKey.Type()).To(Equal(ssh.KeyAlgoRSA))
	})

	It("rejects an unsupported key type", func() {
		_, _, err := GenerateSSHKeyPair("ed25519")
		Expect(err).To(MatchError(ContainSubstring(`unsupported SSH key type "ed25519"`)))
	})
})

var _ = Describe("GenerateCA", func() {
	It("generates a valid CA certificate", func() {
		keyPEM, certPEM, err := GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
		Expect(err).NotTo(HaveOccurred())

		Expect(keyPEM).To(HavePrefix("-----BEGIN RSA PRIVATE KEY-----"))
		Expect(certPEM).To(HavePrefix("-----BEGIN CERTIFICATE-----"))

		certBlock, _ := pem.Decode([]byte(certPEM))
		Expect(certBlock).NotTo(BeNil())

		cert, err := x509.ParseCertificate(certBlock.Bytes)
		Expect(err).NotTo(HaveOccurred())

		Expect(cert.IsCA).To(BeTrue())
		Expect(cert.Subject.CommonName).To(Equal("Test CA"))
		Expect(cert.Subject.Country).To(ContainElement("DE"))
		Expect(cert.Subject.Locality).To(ContainElement("Berlin"))
		Expect(cert.Subject.Organization).To(ContainElement("TestOrg"))
	})
})

var _ = Describe("GenerateServerCertificate", func() {
	It("generates a valid server certificate", func() {
		caKeyPEM, caCertPEM, err := GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
		Expect(err).NotTo(HaveOccurred())

		serverKeyPEM, serverCertPEM, err := GenerateServerCertificate(
			caKeyPEM,
			caCertPEM,
			"test-server",
			[]string{"192.168.1.1", "10.0.0.1"},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(serverKeyPEM).To(HavePrefix("-----BEGIN RSA PRIVATE KEY-----"))
		Expect(serverCertPEM).To(HavePrefix("-----BEGIN CERTIFICATE-----"))

		certBlock, _ := pem.Decode([]byte(serverCertPEM))
		Expect(certBlock).NotTo(BeNil())

		cert, err := x509.ParseCertificate(certBlock.Bytes)
		Expect(err).NotTo(HaveOccurred())

		Expect(cert.Subject.CommonName).To(Equal("test-server"))
		Expect(cert.IPAddresses).To(HaveLen(2))
	})
})

var _ = Describe("GenerateECDSAKeyPair", func() {
	It("generates a valid ECDSA key pair", func() {
		privKey, pubKey, err := GenerateECDSAKeyPair()
		Expect(err).NotTo(HaveOccurred())

		Expect(privKey).To(HavePrefix("-----BEGIN EC PRIVATE KEY-----"))
		Expect(pubKey).To(HavePrefix("-----BEGIN PUBLIC KEY-----"))

		privBlock, _ := pem.Decode([]byte(privKey))
		Expect(privBlock).NotTo(BeNil())
		Expect(privBlock.Type).To(Equal("EC PRIVATE KEY"))

		pubBlock, _ := pem.Decode([]byte(pubKey))
		Expect(pubBlock).NotTo(BeNil())
		Expect(pubBlock.Type).To(Equal("PUBLIC KEY"))
	})
})

var _ = Describe("GeneratePassword", func() {
	It("generates passwords of the correct length", func() {
		password, err := GeneratePassword(20)
		Expect(err).NotTo(HaveOccurred())
		Expect(password).To(HaveLen(20))
	})

	It("generates different passwords", func() {
		password1, err := GeneratePassword(20)
		Expect(err).NotTo(HaveOccurred())
		password2, err := GeneratePassword(20)
		Expect(err).NotTo(HaveOccurred())
		Expect(password1).NotTo(Equal(password2))
	})
})

var _ = Describe("ValidateCertKeyPair", func() {
	It("succeeds for a matching cert and key pair", func() {
		caKeyPEM, caCertPEM, err := GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
		Expect(err).NotTo(HaveOccurred())

		keyPEM, certPEM, err := GenerateServerCertificate(caKeyPEM, caCertPEM, "test-server", []string{"10.0.0.1"})
		Expect(err).NotTo(HaveOccurred())

		err = ValidateCertKeyPair(certPEM, keyPEM)
		Expect(err).NotTo(HaveOccurred())
	})

	It("fails for a mismatched cert and key pair", func() {
		caKeyPEM, caCertPEM, err := GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
		Expect(err).NotTo(HaveOccurred())

		_, certPEM, err := GenerateServerCertificate(caKeyPEM, caCertPEM, "server-1", []string{"10.0.0.1"})
		Expect(err).NotTo(HaveOccurred())

		keyPEM, _, err := GenerateServerCertificate(caKeyPEM, caCertPEM, "server-2", []string{"10.0.0.2"})
		Expect(err).NotTo(HaveOccurred())

		err = ValidateCertKeyPair(certPEM, keyPEM)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("private key does not match public key"))
	})

	It("fails for invalid cert PEM", func() {
		err := ValidateCertKeyPair("not-a-cert", "not-a-key")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to find any PEM data"))
	})

	It("fails for invalid key PEM", func() {
		caKeyPEM, caCertPEM, err := GenerateCA("Test CA", "DE", "Berlin", "TestOrg")
		Expect(err).NotTo(HaveOccurred())

		_, certPEM, err := GenerateServerCertificate(caKeyPEM, caCertPEM, "test-server", []string{"10.0.0.1"})
		Expect(err).NotTo(HaveOccurred())

		err = ValidateCertKeyPair(certPEM, "not-a-key")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to find any PEM data"))
	})
})
