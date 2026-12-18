// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"runtime/debug"
	"strings"
	"time"
)

// Build information, set with -ldflags "-X".
var (
	Version = "0.0.0-dev"
	Commit  = "unknown"
	BuiltAt = ""
)

func init() { Version = resolveVersion(Version) }

// resolveVersion is the version set at link time, or else the module
// version the Go toolchain recorded (a "go install …@v0.1.0" build reports
// 0.1.0), or else the development default. Versions carry no leading "v",
// as the reference's do.
func resolveVersion(linked string) string {
	if linked != "0.0.0-dev" {
		return strings.TrimPrefix(linked, "v")
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			return strings.TrimPrefix(v, "v")
		}
	}
	return linked
}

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
