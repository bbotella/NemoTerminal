// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package apispec embeds the API schemas of spec/api so that the server's
// introspection (help.all) is generated from the spec itself (SRV-API-001).
// The JSON files are written by tools/rexschema; this file is not.
package apispec

import "embed"

// FS holds index.json, session_help.json, methods/*.json and
// blocks/*/*.json, with the blocks/*/_events.json, _keys.json and _flavors.json files that a directory
// pattern alone would leave out.
//
//go:embed index.json session_help.json methods blocks blocks/*/_events.json blocks/*/_flavors.json blocks/*/_keys.json
var FS embed.FS
