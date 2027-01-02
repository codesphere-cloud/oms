// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"os"

	"github.com/jedib0t/go-pretty/v6/table"
)

// TableWriter is the subset of go-pretty's table.Writer used to render tables.
//
//mockery:generate: true
type TableWriter interface {
	AppendHeader(row table.Row, configs ...table.RowConfig)
	AppendRow(row table.Row, configs ...table.RowConfig)
	Render() string
}

// GetTableWriter returns a table writer with the default style that mirrors its output to stdout.
func GetTableWriter() table.Writer {
	t := table.NewWriter()
	t.SetStyle(table.StyleDefault)
	t.SetOutputMirror(os.Stdout)

	return t
}
