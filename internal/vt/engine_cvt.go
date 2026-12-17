// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !ghostty

package vt

// Engine names the terminal engine compiled in.
const Engine = "cvt"

func newEngine(o Options) Terminal { return newCVT(o) }
