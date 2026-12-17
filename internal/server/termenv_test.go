// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// paneVars runs a program printing the terminal-identity variables in a new
// pane and returns what it printed.
func paneVars(t *testing.T, ts *testServer, env map[string]string) string {
	t.Helper()
	c := dial(t, ts)
	script := `printf 'TP=%s|TPV=%s|LCT=%s|GH=%s|KEEP=%s|END\n' "${TERM_PROGRAM-unset}" "${TERM_PROGRAM_VERSION-unset}" "${LC_TERMINAL-unset}" "${GHOSTTY_RESOURCES_DIR-unset}" "${NEMO_PROBE_KEEP-unset}"`
	cr := c.createSession("tp", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", script},
		"exit":    map[string]any{"on_completion": false},
		"env":     env,
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	deadline := time.Now().Add(5 * time.Second)
	for {
		text := c.capture(sid, bid)
		if i := strings.Index(text, "TP="); i >= 0 && strings.Contains(text, "|END") {
			return text[i:strings.Index(text, "|END")]
		}
		if time.Now().After(deadline) {
			t.Fatalf("program output never appeared: %q", text)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// covers: TERM-ENV-002, TERM-ENV-003
func TestTermProgramDefaultAndScrub(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "OuterTerm")
	t.Setenv("TERM_PROGRAM_VERSION", "9.9")
	t.Setenv("LC_TERMINAL", "OuterTerm")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "/outer")
	t.Setenv("NEMO_PROBE_KEEP", "x") // a NEMO_ variable: dropped like the rest
	ts := startServer(t, func(c *Config) { c.Version = "1.2.3" })
	if got, want := paneVars(t, ts, nil), "TP=nemo|TPV=1.2.3|LCT=unset|GH=unset|KEEP=unset"; got != want {
		t.Errorf("pane sees %s, want %s", got, want)
	}
}

// TestTermProgramSetting runs every case with a client env that tries to set
// both variables: the client never wins, also when the setting leaves them
// out.
//
// covers: TERM-ENV-003, CFG-SET-003
func TestTermProgramSetting(t *testing.T) {
	for _, c := range []struct{ lua, want string }{
		{`rex.set("terminal.program", "rex")`, "TP=rex|TPV=unset"},
		{`rex.set("terminal.program", "rex") rex.set("terminal.program_version", "1.0.1")`, "TP=rex|TPV=1.0.1"},
		{`rex.set("terminal.program", false)`, "TP=unset|TPV=unset"},
		{`rex.set("terminal.program_version", "custom")`, "TP=nemo|TPV=custom"},
	} {
		dir := shortDir(t)
		path := filepath.Join(dir, "init.lua")
		if err := os.WriteFile(path, []byte(c.lua+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := startServer(t, func(cf *Config) { cf.ConfigPath = path; cf.Version = "1.2.3" })
		if got := paneVars(t, ts, map[string]string{"TERM_PROGRAM": "client", "TERM_PROGRAM_VERSION": "client"}); !strings.HasPrefix(got, c.want+"|") {
			t.Errorf("%s: pane sees %s, want %s", c.lua, got, c.want)
		}
	}
}

// covers: TERM-ENV-002
func TestOuterTerminalVar(t *testing.T) {
	for _, k := range []string{"TERM", "TERM_PROGRAM", "TERM_SESSION_ID", "LC_TERMINAL_VERSION", "GHOSTTY_BIN_DIR", "KITTY_WINDOW_ID",
		"WEZTERM_PANE", "ITERM_SESSION_ID", "ITERM2_X", "VTE_VERSION", "WT_SESSION", "TMUX_PANE", "ZELLIJ", "STY", "WINDOW", "WINDOWID", "COLORFGBG", "TERMINFO"} {
		if !outerTerminalVar(k) {
			t.Errorf("%s is kept", k)
		}
	}
	for _, k := range []string{"EDITOR", "PATH", "WINDOW_ZZ", "HOME", "LANG", "TERMS", "TERMINFO_DIRS"} {
		if outerTerminalVar(k) {
			t.Errorf("%s is dropped", k)
		}
	}
}
