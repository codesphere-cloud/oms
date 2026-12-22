// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package codesphere

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/codesphere-cloud/oms/internal/installer/csapps/values/internal/images"
	"github.com/codesphere-cloud/oms/internal/installer/files"
)

const (
	// Codesphere's central OTel collector, used when telemetryExport.remoteEndpoint is unset.
	defaultCentralOtelEndpoint = "https://otel.tools.codesphere.com"
	// Created by the dc-otel-collector chart.
	centralOtelCredsSecretName = "otel-collector-central-creds"
	// otelCollectorImage is the BOM key of the in-cluster OTel collector's image.
	otelCollectorImage = "otel"
)

// Otel is where the services' telemetry goes.
type Otel struct {
	// Image is the in-cluster collector's image. Empty keeps the chart default, for packages
	// whose BOM does not list it.
	Image             string            `yaml:"image,omitempty"`
	CentralOtelExport CentralOtelExport `yaml:"centralOtelExport"`
	TelemetryExport   TelemetryExport   `yaml:"telemetryExport"`
}

// CentralOtelExport is the export to Codesphere's central collector.
type CentralOtelExport struct {
	Enabled              bool                 `yaml:"enabled"`
	TelemetryCredentials TelemetryCredentials `yaml:"telemetryCredentials"`
	OTLPHTTPEndpoint     string               `yaml:"otlpHttpEndpoint"`
}

// TelemetryCredentials names the secret with the central collector's credentials.
type TelemetryCredentials struct {
	SecretName string `yaml:"secretName"`
}

// TelemetryExport is the export to the customer's own collector.
type TelemetryExport struct {
	SpanMetrics SpanMetrics `yaml:"spanMetrics"`
	Traces      Traces      `yaml:"traces"`
}

// SpanMetrics says whether metrics are derived from spans.
type SpanMetrics struct {
	Enabled bool `yaml:"enabled"`
}

// Traces is the trace export.
type Traces struct {
	Enabled  bool   `yaml:"enabled"`
	Endpoint string `yaml:"endpoint,omitempty"`
}

func validateTelemetryExport(export *files.TelemetryExport) error {
	if export != nil && export.Traces && strings.TrimSpace(export.TraceEndpoint) == "" {
		return errors.New("telemetryExport.traceEndpoint must be set if telemetryExport.traces is true")
	}

	return nil
}

func otelValues(export *files.TelemetryExport, imgs images.Images) (Otel, error) {
	if export == nil {
		export = &files.TelemetryExport{}
	}

	image, err := otelCollectorImageValue(imgs)
	if err != nil {
		return Otel{}, err
	}

	return Otel{
		Image: image,
		CentralOtelExport: CentralOtelExport{
			Enabled:              export.RemoteExport,
			TelemetryCredentials: TelemetryCredentials{SecretName: centralOtelCredsSecretName},
			OTLPHTTPEndpoint:     cmp.Or(export.RemoteEndpoint, defaultCentralOtelEndpoint),
		},
		TelemetryExport: TelemetryExport{
			SpanMetrics: SpanMetrics{Enabled: export.SpanMetrics},
			Traces:      Traces{Enabled: export.Traces, Endpoint: export.TraceEndpoint},
		},
	}, nil
}

// otelCollectorImageValue returns the collector's image from the BOM, so an airgapped
// install pulls it from its own registry. Without it in the BOM the chart default stays.
func otelCollectorImageValue(imgs images.Images) (string, error) {
	if !imgs.Has(otelCollectorImage) {
		return "", nil
	}

	image, err := imgs.Reference(otelCollectorImage)
	if err != nil {
		return "", fmt.Errorf("failed to resolve the OTel collector image: %w", err)
	}

	return image, nil
}
