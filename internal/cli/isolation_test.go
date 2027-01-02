// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
)

func testTempRoot() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp"
}

// TestMain drops every REX_*, NEMO_* and OSC7577_TOKEN variable before any
// test runs, so no test can reach the server of the terminal it was started
// from (constitution: tests never touch a real server). HOME and the XDG
// directories also point into a temporary directory, so a test that forgot
// -S finds (or autostarts) a server there, never under the real home.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" {
			os.Unsetenv(k)
		}
	}
	// A go command run by a test keeps using the real build cache and
	// module path rather than filling new ones under the temporary HOME.
	if os.Getenv("GOCACHE") == "" {
		if d, err := os.UserCacheDir(); err == nil {
			os.Setenv("GOCACHE", filepath.Join(d, "go-build"))
		}
	}
	if os.Getenv("GOPATH") == "" {
		if h, err := os.UserHomeDir(); err == nil {
			os.Setenv("GOPATH", filepath.Join(h, "go"))
		}
	}
	// A short path: the default socket lives below it (104-byte limit).
	home, err := os.MkdirTemp(testTempRoot(), "nemo-cli-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "isolation:", err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		os.Setenv("USERPROFILE", home)
		os.Setenv("LOCALAPPDATA", home)
		os.Setenv("APPDATA", home)
		os.Setenv("NEMO_RUNTIME_DIR", filepath.Join(home, "run"))
	}
	os.Unsetenv("NEMO_CONFIG_DIR") // client.lua comes from the temporary home too
	for k, d := range map[string]string{"XDG_RUNTIME_DIR": "run", "XDG_STATE_HOME": "state", "XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache"} {
		os.Setenv(k, filepath.Join(home, d))
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// covers: SRV-LISTEN-001
func TestTestsUseTemporaryHome(t *testing.T) {
	if h, _ := os.UserHomeDir(); !strings.HasPrefix(h, filepath.Join(testTempRoot(), "nemo-cli-")) {
		t.Fatalf("tests run with HOME=%s", h)
	}
	if runtime.GOOS == "windows" {
		if ep := defaultEndpoint(); ep.Address == localipc.Address("") || ep.Address != localipc.Address(os.Getenv("NEMO_RUNTIME_DIR")) {
			t.Fatal("shared the account pipe")
		}
		return
	}
	if ep := defaultEndpoint(); !strings.HasPrefix(ep.Address, "/tmp/nemo-cli-") {
		t.Fatalf("the default socket is %s", ep.Address)
	}
}
