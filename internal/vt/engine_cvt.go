// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !ghostty

package vt

// Engine names the build's default terminal engine. A build without the
// ghostty tag has only cvt.
const Engine = "cvt"

var engines = map[string]func(Options) Terminal{"cvt": newCVT}
