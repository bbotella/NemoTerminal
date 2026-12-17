// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package difftest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultSockets are the sockets of the user's real servers. Tests and tools
// must never use them (validation.md §1).
func DefaultSockets() []string {
	home, _ := os.UserHomeDir()
	out := []string{
		filepath.Join(home, "Library", "Application Support", "rex", "server.sock"),
		filepath.Join(home, "Library", "Application Support", "nemo", "server.sock"),
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		out = append(out, filepath.Join(d, "rex", "server.sock"), filepath.Join(d, "nemo", "server.sock"))
	}
	return out
}

// CheckIsolated refuses a socket path that is (or resolves to) one of the
// user's real server sockets.
func CheckIsolated(path string) error {
	path = strings.TrimPrefix(path, "unix://")
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(r, filepath.Base(abs))
	}
	for _, d := range DefaultSockets() {
		dd := d
		if r, err := filepath.EvalSymlinks(filepath.Dir(d)); err == nil {
			dd = filepath.Join(r, filepath.Base(d))
		}
		if abs == dd || abs == d {
			return fmt.Errorf("refusing to use %s: it is a real server socket (validation.md §1)", path)
		}
	}
	return nil
}

// CleanEnv returns the environment without REX_* and NEMO_* variables, so a
// test can only reach the server it names.
func CleanEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "REX_") || strings.HasPrefix(kv, "NEMO_") || strings.HasPrefix(kv, "OSC7577_TOKEN=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
