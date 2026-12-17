// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"runtime/debug"
	"time"
)

// Build information, set with -ldflags "-X".
var (
	Version = "0.0.0-dev"
	Commit  = "unknown"
	BuiltAt = ""
)

// buildTime is the VCS time recorded by the Go toolchain, or the binary's
// modification time; built_at must be a valid RFC 3339 time (SRV-VERSION-001).
func buildTime() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, st := range bi.Settings {
			if st.Key == "vcs.time" && st.Value != "" {
				return st.Value
			}
			if st.Key == "vcs.revision" && Commit == "unknown" {
				Commit = st.Value
			}
		}
	}
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			return fi.ModTime().UTC().Format(time.RFC3339)
		}
	}
	return time.Unix(0, 0).UTC().Format(time.RFC3339)
}
