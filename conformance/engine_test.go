// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !ghostty

package conformance

// nemoBuildFlags are the extra flags the nemo under test is built with: the
// suite run with -tags ghostty tests a nemo built with it too.
var nemoBuildFlags []string
