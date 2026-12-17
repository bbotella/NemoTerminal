// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// covers: TERM-SHELL-001, TERM-SPAWN-001
func TestSpawnArgs(t *testing.T) {
	no, yes := false, true
	t.Setenv("SHELL", "/bin/sh")
	cases := []struct {
		name string
		opts TerminalOptions
		path string
		argv []string
		err  string
	}{
		{"login shell", TerminalOptions{}, "/bin/sh", []string{"-sh"}, ""},
		{"plain shell", TerminalOptions{Login: &no}, "/bin/sh", []string{"sh"}, ""},
		{"other shell", TerminalOptions{Shell: "/bin/bash"}, "/bin/bash", []string{"-bash"}, ""},
		{"command", TerminalOptions{Command: []string{"echo", "hi"}}, "/bin/sh",
			[]string{"sh", "-l", "-c", `exec "$@"`, "nemo-run", "echo", "hi"}, ""},
		{"interactive", TerminalOptions{Command: []string{"echo"}, Shell: "/bin/bash", Interactive: true}, "/bin/bash",
			[]string{"bash", "-l", "-i", "-c", `exec "$@"`, "nemo-run", "echo"}, ""},
		{"no login", TerminalOptions{Command: []string{"echo"}, Login: &no}, "/bin/sh",
			[]string{"sh", "-c", `exec "$@"`, "nemo-run", "echo"}, ""},
		{"direct", TerminalOptions{Command: []string{"sh", "-c", "x"}, Shell: "none", Login: &no}, "/bin/sh",
			[]string{"/bin/sh", "-c", "x"}, ""},
		{"direct login", TerminalOptions{Command: []string{"sh"}, Shell: "none", Login: &yes}, "/bin/sh",
			[]string{"-sh"}, ""},
		{"missing shell path", TerminalOptions{Command: []string{"sh"}, Shell: "/nonexistent/shell"}, "/bin/sh",
			[]string{"/bin/sh"}, ""},
		{"unknown shell", TerminalOptions{Command: []string{"sh"}, Shell: "nemo-no-such-shell"}, "", nil,
			`executable "nemo-no-such-shell" not found in PATH`},
		{"unknown command", TerminalOptions{Command: []string{"nemo-no-such-cmd"}, Shell: "none"}, "", nil,
			`executable "nemo-no-such-cmd" not found in PATH`},
		{"interactive without command", TerminalOptions{Interactive: true}, "", nil, "interactive"},
		{"interactive direct", TerminalOptions{Command: []string{"sh"}, Shell: "none", Interactive: true}, "", nil, "interactive"},
	}
	for _, tc := range cases {
		path, argv, _, err := spawnArgs(tc.opts)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if real, _ := filepath.EvalSymlinks(path); path != tc.path && real != tc.path {
			t.Errorf("%s: path = %s, want %s", tc.name, path, tc.path)
		}
		if !slices.Equal(argv, tc.argv) {
			t.Errorf("%s: argv = %q, want %q", tc.name, argv, tc.argv)
		}
	}
}

// A command started through the login shell sees what the shell's login
// files set, and keeps the shell's process.
//
// covers: TERM-SHELL-001
func TestCommandThroughLoginShell(t *testing.T) {
	home := shortDir(t)
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("export NEMO_TEST_PROFILE=read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, nil)
	c := dial(t, ts)
	probe := `echo "profile=$NEMO_TEST_PROFILE"; read x`
	opts := func(extra map[string]any) *layout {
		o := map[string]any{"command": []string{"sh", "-c", probe}, "env": map[string]string{"HOME": home}}
		for k, v := range extra {
			o[k] = v
		}
		return &layout{Block: &blockSpec{Options: o}}
	}
	cr := c.createSession("sh", opts(nil))
	direct := c.createSession("direct", opts(map[string]any{"shell": "none", "login": false}))
	wait := func(sid, bid, want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(c.capture(sid, bid), want) {
			if time.Now().After(deadline) {
				t.Fatalf("screen = %q, want %q", c.capture(sid, bid), want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(cr.SessionID, cr.InitialWindows[0].BlockIDs[0], "profile=read")
	wait(direct.SessionID, direct.InitialWindows[0].BlockIDs[0], "profile=")
	if got := c.capture(direct.SessionID, direct.InitialWindows[0].BlockIDs[0]); strings.Contains(got, "read") {
		t.Errorf("direct start read the profile: %q", got)
	}
	if p := c.process(cr.SessionID, cr.InitialWindows[0].BlockIDs[0]); p.Child == nil || p.Child.Argv0 != "sh" {
		t.Errorf("child = %+v, want the command in the shell's place", p.Child)
	}
	if pe := c.callErr("session.new_window", map[string]any{"session_id": cr.SessionID,
		"layout": opts(map[string]any{"interactive": true, "shell": "none"})}); pe == nil || pe.Code != "bad_request" {
		t.Errorf("interactive with shell none = %+v", pe)
	}
}
