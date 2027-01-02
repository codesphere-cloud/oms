// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package bootstrap provides the step logger and defaults shared by the bootstrap flows.
package bootstrap

// Note: In this file we need to use fmt.Print for the line reset.
// Line resets don't work with log.Print as expected.
import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// ANSI escape sequences used by the StepLogger to redraw lines and color its output.
const (
	LineReset       = "\r\033[2K"
	MoveUp          = "\033[1A"
	MoveUpClearLine = "\033[1A\033[K"
	ResetText       = "\033[0m"
	RedText         = "\033[31m"
	GreenText       = "\033[32m"
)

// StepLogger runs named steps and substeps, logs their progress and optionally records their timings.
type StepLogger struct {
	config      StepLoggerConfig
	subSteps    int
	currentStep string
	timings     []stepTiming
	depth       int
	retryDelay  time.Duration
}

const defaultRetryDelay = 1000 * time.Millisecond

type stepTiming struct {
	name     string
	duration time.Duration
	depth    int
	failed   bool
}

// StepLoggerConfig controls step logger output.
type StepLoggerConfig struct {
	Silent bool
	Timer  bool
}

// StepLoggerOption configures a step logger.
type StepLoggerOption func(*StepLoggerConfig)

// WithTimer enables elapsed times and the final timing summary.
func WithTimer(enabled bool) StepLoggerOption {
	return func(config *StepLoggerConfig) {
		config.Timer = enabled
	}
}

// NewStepLogger creates a logger with the supplied options.
func NewStepLogger(silent bool, options ...StepLoggerOption) *StepLogger {
	config := StepLoggerConfig{Silent: silent}
	for _, option := range options {
		option(&config)
	}

	return &StepLogger{config: config, retryDelay: defaultRetryDelay}
}

func (b *StepLogger) elapsed(start time.Time) string {
	if !b.config.Timer {
		return ""
	}

	return fmt.Sprintf(" (%s)", time.Since(start).Round(time.Millisecond))
}

func (b *StepLogger) runTimed(name string, fn func() error) error {
	if !b.config.Timer {
		return fn()
	}

	index := len(b.timings)
	b.timings = append(b.timings, stepTiming{name: name, depth: b.depth})
	b.depth++
	start := time.Now()
	err := fn()
	b.depth--
	b.timings[index].duration = time.Since(start)
	b.timings[index].failed = err != nil

	return err
}

// PrintSummary prints recorded steps in execution order when timing is enabled.
// Defer this at the command boundary to include completed steps on failure too.
func (b *StepLogger) PrintSummary() {
	if b.config.Silent || !b.config.Timer || len(b.timings) == 0 {
		return
	}

	fmt.Println("\nStep timing summary:")

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "Step\tStatus\tDuration")

	var total time.Duration

	for _, step := range b.timings {
		status := "OK"
		if step.failed {
			status = "FAILED"
		}

		_, _ = fmt.Fprintf(w, "%s%s\t%s\t%s\n", strings.Repeat("  ", step.depth), step.name, status, step.duration.Round(time.Millisecond))
		if step.depth == 0 {
			total += step.duration
		}
	}

	_, _ = fmt.Fprintf(w, "Total\t\t%s\n", total.Round(time.Millisecond))
	_ = w.Flush()
}

// Step runs fn as a top-level step, printing its progress, result, and duration and recording its timing.
// Returns an error if fn does.
func (b *StepLogger) Step(name string, fn func() error) error {
	if b.config.Silent {
		return fn()
	}

	b.subSteps = 0
	b.currentStep = name

	fmt.Printf("%s%s%s...", LineReset, ResetText, name)

	start := time.Now()

	err := b.runTimed(name, fn)
	if err != nil {
		fmt.Printf("%s%s%s failed: %v%s%s\n", LineReset, RedText, name, err, b.elapsed(start), ResetText)
	} else {
		for i := 0; i < b.subSteps; i++ {
			fmt.Printf("%s", MoveUpClearLine)
		}

		fmt.Printf("%s%s%s %s✓%s%s\n", LineReset, ResetText, name, GreenText, b.elapsed(start), ResetText)
	}

	return err
}

// StepWithRetry is calling Step up to maxRetries with a backoff of 1000ms.
// Returns an error if all attempts failed.
func (b *StepLogger) StepWithRetry(name string, fn func() error, maxRetries int) error {
	var lastError error

	for i := range maxRetries {
		attemptID := i + 1

		stepName := name
		if attemptID != 1 {
			stepName = fmt.Sprintf("%s (Retry %v/%v)", name, attemptID, maxRetries)
		}

		err := b.Step(stepName, fn)
		if err == nil {
			return nil
		}

		lastError = err

		if !b.config.Silent {
			fmt.Printf("'%s' failed on attempt %v/%v: %s", name, attemptID, maxRetries, err)
		}

		if attemptID < maxRetries {
			time.Sleep(b.retryDelay * time.Duration(attemptID*attemptID))

			if !b.config.Silent {
				fmt.Printf("Retrying '%s'...", name)
			}
		}
	}

	return fmt.Errorf("'%s' failed after %v retries - last error: %w", name, maxRetries, lastError)
}

// Substep runs fn as an indented substep of the current step, printing its progress, result, and duration and recording its timing.
// Returns an error if fn does.
func (b *StepLogger) Substep(name string, fn func() error) error {
	if b.config.Silent {
		return fn()
	}

	b.subSteps++
	b.currentStep = name

	fmt.Printf("%s%s   %s...", LineReset, ResetText, name)

	start := time.Now()

	err := b.runTimed(name, fn)
	if err != nil {
		fmt.Printf("%s%s   %s failed: %v%s%s\n", LineReset, RedText, name, err, b.elapsed(start), ResetText)
	} else {
		fmt.Printf("%s%s   %s %s✓%s%s\n", LineReset, ResetText, name, GreenText, b.elapsed(start), ResetText)
	}

	return err
}

// LogRetry prints a retry message for the current step.
func (b *StepLogger) LogRetry() {
	if b.subSteps > 0 {
		fmt.Printf("%s%s   Retrying: %s...%s", LineReset, ResetText, b.currentStep, ResetText)
	} else {
		fmt.Printf("%s%sRetrying: %s...%s", LineReset, ResetText, b.currentStep, ResetText)
	}
}

// Logf prints a log message for the current step.
func (b *StepLogger) Logf(message string, args ...interface{}) {
	if b.config.Silent {
		return
	}

	b.subSteps++

	fmt.Printf("%s%s      %s%s\n", LineReset, ResetText, fmt.Sprintf(message, args...), ResetText)
}
