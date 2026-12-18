// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSHKeyType selects the algorithm of the SSH keys generated for the vault.
type SSHKeyType string

const (
	// SSHKeyTypeECDSA generates ECDSA P-384 keys, which hosts in FIPS mode (e.g. RHEL 9) accept.
	SSHKeyTypeECDSA SSHKeyType = "ecdsa"
	// SSHKeyTypeRSA generates RSA-4096 keys, the fallback for hosts that cannot use ECDSA.
	SSHKeyTypeRSA SSHKeyType = "rsa"

	// DefaultSSHKeyType is used when no key type is requested.
	DefaultSSHKeyType = SSHKeyTypeECDSA
)

// ParseSSHKeyType validates a user supplied SSH key type. An empty value selects the default.
func ParseSSHKeyType(value string) (SSHKeyType, error) {
	switch keyType := SSHKeyType(strings.ToLower(strings.TrimSpace(value))); keyType {
	case "":
		return DefaultSSHKeyType, nil
	case SSHKeyTypeECDSA, SSHKeyTypeRSA:
		return keyType, nil
	default:
		return "", fmt.Errorf("unsupported SSH key type %q (must be %q or %q)", value, SSHKeyTypeECDSA, SSHKeyTypeRSA)
	}
}

// GenerateSSHKeyPair returns a PEM private key and an authorized_keys public key of the given type.
func GenerateSSHKeyPair(keyType SSHKeyType) (privateKey string, publicKey string, err error) {
	switch keyType {
	case SSHKeyTypeECDSA:
		return generateECDSASSHKeyPair()
	case SSHKeyTypeRSA:
		return generateRSASSHKeyPair()
	default:
		return "", "", fmt.Errorf("unsupported SSH key type %q", keyType)
	}
}

// generateECDSASSHKeyPair writes the private key in the OpenSSH format, which cephadm and the
// SSH workspace proxy both parse.
func generateECDSASSHKeyPair() (privateKey string, publicKey string, err error) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generate ECDSA key: %w", err)
	}

	privKeyBlock, err := ssh.MarshalPrivateKey(ecKey, "")
	if err != nil {
		return "", "", fmt.Errorf("marshal ECDSA private key: %w", err)
	}

	return marshalSSHKeyPair(pem.EncodeToMemory(privKeyBlock), &ecKey.PublicKey)
}

func generateRSASSHKeyPair() (privateKey string, publicKey string, err error) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return "", "", fmt.Errorf("generate RSA key: %w", err)
	}

	privKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(rsaKey),
	})

	return marshalSSHKeyPair(privKeyPEM, &rsaKey.PublicKey)
}

func marshalSSHKeyPair(privKeyPEM []byte, pubKey crypto.PublicKey) (privateKey string, publicKey string, err error) {
	sshPubKey, err := ssh.NewPublicKey(pubKey)
	if err != nil {
		return "", "", fmt.Errorf("convert public key to SSH format: %w", err)
	}

	return string(privKeyPEM), string(ssh.MarshalAuthorizedKey(sshPubKey)), nil
}

// GenerateECDSAKeyPair generates a P-256 ECDSA key pair and returns both keys PEM encoded.
func GenerateECDSAKeyPair() (privateKey string, publicKey string, err error) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generate ECDSA key: %w", err)
	}

	privKeyPEM, err := encodePEMKey(ecKey, "EC")
	if err != nil {
		return "", "", err
	}

	pubBytes, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	if err != nil {
		return "", "", fmt.Errorf("marshal ECDSA public key: %w", err)
	}

	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pubBytes,
	})

	return privKeyPEM, string(pubKeyPEM), nil
}

// GenerateCA generates a self-signed RSA-2048 CA certificate.
func GenerateCA(cn, country, locality, org string) (keyPEM, certPEM string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", fmt.Errorf("generate CA key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", fmt.Errorf("generate CA serial number: %w", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   cn,
			Country:      []string{country},
			Locality:     []string{locality},
			Organization: []string{org},
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(3, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", fmt.Errorf("create CA certificate: %w", err)
	}

	keyPEM, err = encodePEMKey(key, "RSA")
	if err != nil {
		return "", "", err
	}

	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}))

	return keyPEM, certPEM, nil
}

// GenerateServerCertificate generates an RSA-4096 server certificate signed by the given CA.
// The CA private key may be in either PKCS8 ("PRIVATE KEY") or PKCS1 ("RSA PRIVATE KEY") PEM
// format to support legacy vaults that were created before the PKCS8 migration.
func GenerateServerCertificate(caKeyPEM, caCertPEM, cn string, ipAddresses []string) (keyPEM, certPEM string, err error) {
	caKey, err := ParseRSAPrivateKey(caKeyPEM)
	if err != nil {
		return "", "", fmt.Errorf("parse CA key: %w", err)
	}

	caCertBlock, _ := pem.Decode([]byte(caCertPEM))
	if caCertBlock == nil {
		return "", "", fmt.Errorf("decode CA cert PEM: empty block")
	}

	caCert, err := x509.ParseCertificate(caCertBlock.Bytes)
	if err != nil {
		return "", "", fmt.Errorf("parse CA cert: %w", err)
	}

	serverKey, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return "", "", fmt.Errorf("generate server key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", fmt.Errorf("generate server serial number: %w", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   cn,
			Organization: []string{"Codesphere"},
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(2, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	for _, ip := range ipAddresses {
		if parsed := net.ParseIP(ip); parsed != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, parsed)
		}
	}

	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &serverKey.PublicKey, caKey)
	if err != nil {
		return "", "", fmt.Errorf("create server certificate: %w", err)
	}

	keyPEM, err = encodePEMKey(serverKey, "RSA")
	if err != nil {
		return "", "", err
	}

	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}))

	return keyPEM, certPEM, nil
}

func encodePEMKey(key interface{}, keyType string) (string, error) {
	var pemBytes []byte

	switch keyType {
	case "RSA":
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("invalid RSA key type")
		}

		pemBytes = pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(rsaKey),
		})
	case "EC":
		ecKey, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("invalid EC key type")
		}

		ecBytes, err := x509.MarshalECPrivateKey(ecKey)
		if err != nil {
			return "", fmt.Errorf("marshal EC private key: %w", err)
		}

		pemBytes = pem.EncodeToMemory(&pem.Block{
			Type:  "EC PRIVATE KEY",
			Bytes: ecBytes,
		})
	default:
		return "", fmt.Errorf("unsupported key type: %s", keyType)
	}

	return string(pemBytes), nil
}

// ParseRSAPrivateKey decodes a PEM block and parses an RSA private key in either
// PKCS8 or legacy PKCS1 format.
func ParseRSAPrivateKey(keyPEM string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(keyPEM))
	if block == nil {
		return nil, fmt.Errorf("empty PEM block")
	}

	switch block.Type {
	case "PRIVATE KEY":
		raw, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS8: %w", err)
		}

		key, ok := raw.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("PKCS8 key is not RSA")
		}

		return key, nil
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS1: %w", err)
		}

		return key, nil
	default:
		return nil, fmt.Errorf("unsupported PEM type %q", block.Type)
	}
}

// GeneratePassword returns a random password of the given length.
func GeneratePassword(length int) (string, error) {
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes for password: %w", err)
	}

	return base64.StdEncoding.EncodeToString(b)[:length], nil
}

// ValidateCertKeyPair verifies that a PEM-encoded certificate's public key matches a PEM-encoded private key.
func ValidateCertKeyPair(certPEM, keyPEM string) error {
	_, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return fmt.Errorf("certificate does not match private key: %w", err)
	}

	return nil
}
