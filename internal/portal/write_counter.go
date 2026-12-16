// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package portal

import (
	"fmt"
	"io"
	"log"
	"strings"
	"time"
)

// progressBarWidth is the number of characters between the brackets of the progress bar.
const progressBarWidth = 30

// WriteCounter is a custom io.Writer that counts bytes written and logs progress.
// With a known Total it renders a progress bar, otherwise the transferred bytes and a spinner.
type WriteCounter struct {
	Written     int64
	Total       int64
	LastUpdate  time.Time
	Writer      io.Writer
	currentAnim int
	rendered    bool
}

// NewWriteCounter creates a new WriteCounter for a download of unknown size.
func NewWriteCounter(writer io.Writer) *WriteCounter {
	return NewProgressWriteCounter(writer, 0)
}

// NewProgressWriteCounter creates a new WriteCounter that renders a progress bar for a
// download of total bytes. A total of zero or less renders the transferred bytes only.
func NewProgressWriteCounter(writer io.Writer, total int64) *WriteCounter {
	return &WriteCounter{
		Writer: writer,
		Total:  total,
		// Initialize to zero so the first Write triggers an immediate log
		LastUpdate: time.Time{},
	}
}

// Write implements the io.Writer interface for WriteCounter.
func (wc *WriteCounter) Write(p []byte) (int, error) {
	// Write the bytes to the underlying writer
	n, err := wc.Writer.Write(p)
	if err != nil {
		return n, fmt.Errorf("failed to write download data: %w", err)
	}

	wc.Written += int64(n)

	if time.Since(wc.LastUpdate) >= 100*time.Millisecond {
		wc.render()
		wc.LastUpdate = time.Now()
	}

	return n, nil
}

// Finish renders the final progress and ends the progress line, so following output
// starts on a new line. It does nothing if no progress was rendered.
func (wc *WriteCounter) Finish() {
	if !wc.rendered {
		return
	}

	wc.render()
	wc.print("\n")
}

func (wc *WriteCounter) render() {
	wc.rendered = true
	wc.print("\r" + wc.progressLine() + "\033[K")
}

func (wc *WriteCounter) print(s string) {
	if _, err := fmt.Fprint(log.Writer(), s); err != nil {
		log.Printf("error writing progress: %v", err)
	}
}

// progressLine returns the current progress as a single line.
func (wc *WriteCounter) progressLine() string {
	if wc.Total <= 0 {
		return fmt.Sprintf("Downloading... %s transferred %c ", byteCountToHumanReadable(wc.Written), wc.animate())
	}

	written := min(wc.Written, wc.Total)
	filled := int(written * progressBarWidth / wc.Total)

	bar := strings.Repeat("=", filled)
	if filled < progressBarWidth {
		bar += ">" + strings.Repeat(" ", progressBarWidth-filled-1)
	}

	return fmt.Sprintf("Downloading [%s] %3d%% %s / %s ", bar, written*100/wc.Total, byteCountToHumanReadable(wc.Written), byteCountToHumanReadable(wc.Total))
}

// byteCountToHumanReadable converts a byte count to a human-readable format (e.g., KB, MB, GB).
func byteCountToHumanReadable(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}

	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func (wc *WriteCounter) animate() byte {
	anim := "/-\\|"
	wc.currentAnim = (wc.currentAnim + 1) % len(anim)

	return anim[wc.currentAnim]
}
