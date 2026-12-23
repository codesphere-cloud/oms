// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

// Package prompt asks the operator questions on stdin. A prompter can be non-interactive,
// in which case every question is answered with its default instead of being asked, which is
// what unattended runs (CI, --yes style flags) use.
package prompt

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// Prompter asks the operator a question and returns their answer, falling back to the
// default whenever there is none: an empty line, a closed stdin, or a prompter that was
// created non-interactive.
//
//mockery:generate: true
type Prompter interface {
	String(prompt, defaultValue string) string
	Int(prompt string, defaultValue int) int
	StringSlice(prompt string, defaultValue []string) []string
	Bool(prompt string, defaultValue bool) bool
	Choice(prompt string, choices []string, defaultValue string) string
}

// StdinPrompter is the Prompter that asks on stdin.
type StdinPrompter struct {
	reader      *bufio.Reader
	interactive bool
	// ctx is the command context. It is checked before every question, because an answer
	// that is already buffered never reaches the interrupt-aware reader below the buffer.
	ctx    context.Context
	exiter Exiter
}

// NewPrompter returns a prompter reading from stdin. A non-interactive one never asks
// and answers every question with its default. An interrupt while it waits for an answer
// ends the process, as nothing is in progress that could be cancelled cleanly. So does a
// question asked after ctx was already cancelled, so an earlier interrupt is not lost.
func NewPrompter(ctx context.Context, interactive bool) *StdinPrompter {
	return &StdinPrompter{
		reader:      bufio.NewReader(&interruptReader{ctx: ctx, reader: os.Stdin, exiter: OSExiter{}}),
		interactive: interactive,
		ctx:         ctx,
		exiter:      OSExiter{},
	}
}

// exitIfInterrupted ends the process when the command was cancelled before a question is
// asked, so buffered answers (for example pasted ones) are not consumed after an interrupt.
func (p *StdinPrompter) exitIfInterrupted() {
	if p.ctx == nil || p.ctx.Err() == nil {
		return
	}

	log.Println("Interrupted")
	p.exiter.Exit(InterruptExitCode)
}

// String asks for a line of text.
func (p *StdinPrompter) String(prompt, defaultValue string) string {
	if !p.interactive {
		return defaultValue
	}

	input, _ := p.readString(prompt, defaultValue)

	return cmp.Or(input, defaultValue)
}

// ReadValidated parses an answer and retries invalid input. EOF can accept the
// initial default, but cannot accept a default after an invalid answer.
func ReadValidated[T any](p *StdinPrompter, question, defaultValue string, parse func(string) (T, error)) (T, error) {
	if !p.interactive {
		return parse(defaultValue)
	}

	var (
		zero     T
		parseErr error
	)

	for {
		input, err := p.readString(question, defaultValue)

		eof := errors.Is(err, io.EOF)
		if err != nil && !eof {
			return zero, fmt.Errorf("read answer: %w", err)
		}

		if eof && input == "" && parseErr != nil {
			return zero, parseErr
		}

		answer, validationErr := parse(cmp.Or(input, defaultValue))
		if validationErr == nil || eof {
			return answer, validationErr
		}

		log.Print(validationErr)
		parseErr = validationErr
	}
}

func (p *StdinPrompter) readString(question, defaultValue string) (string, error) {
	p.exitIfInterrupted()

	if defaultValue != "" {
		log.Printf("%s (default: %s): ", question, defaultValue)
	} else {
		log.Printf("%s: ", question)
	}

	input, err := p.reader.ReadString('\n')
	if err != nil {
		return strings.TrimSpace(input), fmt.Errorf("read input: %w", err)
	}

	return strings.TrimSpace(input), nil
}

// Secret asks for a line without echo on a terminal. Piped input uses the same
// buffered reader as the other questions.
func (p *StdinPrompter) Secret(question string) (string, error) {
	if !p.interactive {
		return "", nil
	}

	p.exitIfInterrupted()
	log.Printf("%s: ", question)

	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return p.readBufferedSecret()
	}

	return p.readTerminalSecret(fd)
}

func (p *StdinPrompter) readBufferedSecret() (string, error) {
	line, err := p.reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read secret: %w", err)
	}

	if line, ok := strings.CutSuffix(line, "\n"); ok {
		return strings.TrimSuffix(line, "\r"), nil
	}

	return line, nil
}

func (p *StdinPrompter) readTerminalSecret(fd int) (string, error) {
	// A previous prompt may have read ahead. Consume any buffered part of the
	// secret before reading the rest from the terminal with echo disabled.
	buffered, _ := p.reader.Peek(p.reader.Buffered())
	if bytes.IndexByte(buffered, '\n') >= 0 {
		return p.readBufferedSecret()
	}

	prefix := string(buffered)
	_, _ = p.reader.Discard(len(buffered))

	secret, err := ReadPassword(p.ctx, OSTerminal{}, fd)
	_, _ = fmt.Fprintln(os.Stderr)

	if err != nil {
		return "", err
	}

	return prefix + string(secret), nil
}

// Int asks for a number, falling back to the default when the answer is not one.
func (p *StdinPrompter) Int(prompt string, defaultValue int) int {
	if !p.interactive {
		return defaultValue
	}

	p.exitIfInterrupted()

	log.Printf("%s (default: %d): ", prompt, defaultValue)

	input, _ := p.reader.ReadString('\n')
	input = strings.TrimSpace(input)

	if input == "" {
		return defaultValue
	}

	value, err := strconv.Atoi(input)
	if err != nil {
		log.Printf("Invalid number, using default: %d\n", defaultValue)
		return defaultValue
	}

	return value
}

// StringSlice asks for a comma-separated list.
func (p *StdinPrompter) StringSlice(prompt string, defaultValue []string) []string {
	if !p.interactive {
		return defaultValue
	}

	p.exitIfInterrupted()

	defaultStr := strings.Join(defaultValue, ", ")
	if defaultStr != "" {
		log.Printf("%s (default: %s): ", prompt, defaultStr)
	} else {
		log.Printf("%s: ", prompt)
	}

	input, _ := p.reader.ReadString('\n')
	input = strings.TrimSpace(input)

	if input == "" {
		return defaultValue
	}

	parts := strings.Split(input, ",")

	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}

	if len(result) == 0 {
		return defaultValue
	}

	return result
}

// ReadYesNo asks for confirmation and retries answers other than yes or no.
func (p *StdinPrompter) ReadYesNo(question string, defaultValue bool) (bool, error) {
	defaultAnswer := "no"
	if defaultValue {
		defaultAnswer = "yes"
	}

	return ReadValidated(p, question+" (yes/no)", defaultAnswer, parseYesNo)
}

func parseYesNo(answer string) (bool, error) {
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return false, fmt.Errorf("enter yes or no")
	}
}

// Bool asks a yes/no question. A blank answer uses the default. Only "y" and "yes" are affirmative.
func (p *StdinPrompter) Bool(prompt string, defaultValue bool) bool {
	if !p.interactive {
		return defaultValue
	}

	p.exitIfInterrupted()

	defaultStr := "n"
	if defaultValue {
		defaultStr = "y"
	}

	log.Printf("%s (y/n, default: %s): ", prompt, defaultStr)

	input, _ := p.reader.ReadString('\n')
	input = strings.TrimSpace(input)

	if input == "" {
		return defaultValue
	}

	answer, _ := parseYesNo(input)

	return answer
}

// Choice asks for one of the given options, falling back to the default when the answer
// is not among them.
func (p *StdinPrompter) Choice(prompt string, choices []string, defaultValue string) string {
	if !p.interactive {
		return defaultValue
	}

	p.exitIfInterrupted()

	log.Printf("%s [%s] (default: %s): ", prompt, strings.Join(choices, "/"), defaultValue)

	input, _ := p.reader.ReadString('\n')
	input = strings.TrimSpace(strings.ToLower(input))

	if input == "" {
		return defaultValue
	}

	for _, choice := range choices {
		if strings.ToLower(choice) == input {
			return choice
		}
	}

	log.Printf("Invalid choice, using default: %s\n", defaultValue)

	return defaultValue
}
