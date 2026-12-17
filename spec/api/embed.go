// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package apispec embeds the API schemas of spec/api so that the server's
// introspection (help.all) is generated from the spec itself (SRV-API-001).
// The JSON files are written by tools/rexschema; this file is not.
package apispec

import "embed"

// FS holds index.json, methods/*.json and blocks/*/*.json.
//
//go:embed index.json methods blocks
var FS embed.FS
