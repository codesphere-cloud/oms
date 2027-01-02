// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal_test

import (
	"bytes"
	"log"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/codesphere-cloud/oms/internal/portal"
)

var _ = Describe("WriteCounter", func() {
	It("emits progress logs on write", func() {
		// capture log output
		var logBuf bytes.Buffer

		prev := log.Writer()

		log.SetOutput(&logBuf)
		defer log.SetOutput(prev)

		var underlying bytes.Buffer

		wc := portal.NewWriteCounter(&underlying)

		// force an update by setting LastUpdate sufficiently in the past
		wc.LastUpdate = time.Now().Add(-time.Second)

		_, err := wc.Write([]byte("hello world"))
		Expect(err).NotTo(HaveOccurred())

		out := logBuf.String()
		Expect(out).NotTo(BeEmpty())
	})

	It("renders a progress bar when the total size is known", func() {
		var logBuf bytes.Buffer

		prev := log.Writer()

		log.SetOutput(&logBuf)
		defer log.SetOutput(prev)

		var underlying bytes.Buffer

		wc := portal.NewProgressWriteCounter(&underlying, 2048)

		_, err := wc.Write(make([]byte, 1024))
		Expect(err).NotTo(HaveOccurred())
		Expect(logBuf.String()).To(ContainSubstring("[===============>              ]  50% 1.0 KB / 2.0 KB"))

		_, err = wc.Write(make([]byte, 1024))
		Expect(err).NotTo(HaveOccurred())

		wc.Finish()
		Expect(logBuf.String()).To(HaveSuffix("[==============================] 100% 2.0 KB / 2.0 KB \033[K\n"))
		Expect(underlying.Len()).To(Equal(2048))
	})

	It("prints nothing on Finish when no progress was rendered", func() {
		var logBuf bytes.Buffer

		prev := log.Writer()

		log.SetOutput(&logBuf)
		defer log.SetOutput(prev)

		var underlying bytes.Buffer

		portal.NewProgressWriteCounter(&underlying, 2048).Finish()
		Expect(logBuf.String()).To(BeEmpty())
	})
})
