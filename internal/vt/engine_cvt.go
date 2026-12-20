// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !ghostty

package vt

// Engine names the build's default terminal engine. A build without the
// ghostty tag has only cvt.
const Engine = "cvt"

var engines = map[string]func(Options) Terminal{"cvt": newCVT}

// ErrNoNativeSnapshots: this build cannot read libghostty-vt's snapshots,
// the first message of rex.data.terminal.v1 (DATA-TERM-001).
var ErrNoNativeSnapshots = errNoNative{}

type errNoNative struct{}

func (errNoNative) Error() string {
	return "this nemo was built without libghostty-vt (the ghostty tag), which reading a Rex server's panes needs"
}

// RestoreNativeSnapshotWith needs libghostty-vt: without it, it fails.
func RestoreNativeSnapshotWith([]byte, Options) (Terminal, error) { return nil, ErrNoNativeSnapshots }
