// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package node

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"

	"github.com/codesphere-cloud/oms/internal/util"
)

const testKeyPath = "/keys/deploy"

// newTestKey returns a new ed25519 key with its signer.
func newTestKey() (ed25519.PrivateKey, ssh.Signer) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())

	signer, err := ssh.NewSignerFromKey(priv)
	Expect(err).NotTo(HaveOccurred())

	return priv, signer
}

// newAgentSigners returns count signers of unrelated keys, as held by an SSH agent.
func newAgentSigners(count int) []ssh.Signer {
	signers := make([]ssh.Signer, 0, count)
	for range count {
		_, s := newTestKey()
		signers = append(signers, s)
	}

	return signers
}

func publicKeyBlobs(signers []ssh.Signer) []string {
	blobs := make([]string, 0, len(signers))
	for _, s := range signers {
		blobs = append(blobs, string(s.PublicKey().Marshal()))
	}

	return blobs
}

var _ = Describe("keyPathFirst", func() {
	var (
		fileIO    *util.MockFileIO
		n         *Node
		deployKey ed25519.PrivateKey
		deploy    ssh.Signer
	)

	BeforeEach(func() {
		fileIO = util.NewMockFileIO(GinkgoT())
		n = &Node{FileIO: fileIO, KeyPath: testKeyPath}
		deployKey, deploy = newTestKey()
	})

	expectKeyFiles := func() {
		block, err := ssh.MarshalPrivateKey(deployKey, "")
		Expect(err).NotTo(HaveOccurred())

		fileIO.EXPECT().ReadFile(testKeyPath+".pub").Return(ssh.MarshalAuthorizedKey(deploy.PublicKey()), nil).Once()
		fileIO.EXPECT().ReadFile(testKeyPath).Return(pem.EncodeToMemory(block), nil).Once()
	}

	It("offers the agent keys unchanged without a key path", func() {
		n.KeyPath = ""
		agentSigners := newAgentSigners(2)

		Expect(n.keyPathFirst(agentSigners)).To(Equal(agentSigners))
	})

	// sshd disconnects after MaxAuthTries (6) rejected keys, so the deploy key must come first.
	It("offers the key file before the agent keys when the agent does not hold it", func() {
		expectKeyFiles()

		agentSigners := newAgentSigners(6)

		signers := n.keyPathFirst(agentSigners)

		Expect(signers).To(HaveLen(7))
		Expect(publicKeyBlobs(signers[:1])).To(Equal(publicKeyBlobs([]ssh.Signer{deploy})))
		Expect(signers[1:]).To(Equal(agentSigners))
	})

	It("moves the agent's signer of the key to the front without offering it twice", func() {
		fileIO.EXPECT().ReadFile(testKeyPath+".pub").Return(ssh.MarshalAuthorizedKey(deploy.PublicKey()), nil).Once()

		others := newAgentSigners(6)
		agentSigners := append(append([]ssh.Signer{}, others...), deploy)

		signers := n.keyPathFirst(agentSigners)

		Expect(signers).To(Equal(append([]ssh.Signer{deploy}, others...)))
	})

	It("offers the agent keys only when the key cannot be loaded", func() {
		fileIO.EXPECT().ReadFile(testKeyPath+".pub").Return(nil, errors.New("not found")).Once()
		fileIO.EXPECT().ReadFile(testKeyPath).Return(nil, errors.New("not found")).Once()

		agentSigners := newAgentSigners(2)

		Expect(n.keyPathFirst(agentSigners)).To(Equal(agentSigners))
	})
})
