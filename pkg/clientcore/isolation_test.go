// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"os"
	"strings"
	"testing"
)

// TestMain drops every REX_*, NEMO_* and OSC7577_TOKEN variable before any
// test runs, so no test can reach the server of the terminal it was started
// from (constitution: tests never touch a real server).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "-T" && os.Getenv("TEST_STDIO_ROLE") != "" && os.Getenv("NEMO_RUNTIME_DIR") != "" {
		os.Exit(runStdioFixture())
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" {
			os.Unsetenv(k)
		}
	}
	os.Exit(m.Run())
}
