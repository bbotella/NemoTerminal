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

const (
	sessA = "session:01a28ad0-6538-7ce4-9a44-9cac449a0630"
	sessB = "session:01a28ad0-6538-7ce4-9a44-25804f14907c"
	termA = "block:01a28ad0-6584-7c9e-bc0e-8d439d8d8c29"
)

func target(t *testing.T, link string) string {
	t.Helper()
	got, err := os.Readlink(link)
	if err != nil {
		return ""
	}
	return got
}

// covers: FWD-AGENT-001, FWD-AGENT-002, FWD-AGENT-003
func TestAgentLinksWithAmbient(t *testing.T) {
	run := t.TempDir()
	a, err := newAgentLinks(run, "unix:///x/s.sock", "/agents/mine")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(run, "agent", "859a1701"); a.dir != want {
		// The first 8 hex digits of the endpoint's SHA-256.
		t.Fatalf("dir %s, want %s", a.dir, want)
	}
	if fi, err := os.Stat(a.dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(a.dir, "ambient")); string(b) != "/agents/mine" {
		t.Fatalf("ambient holds %q", b)
	}
	sock := a.terminal(termA, sessA)
	if sock != filepath.Join(a.dir, "t-8d439d8d8c29") {
		t.Fatalf("terminal socket %s", sock)
	}
	sLink := filepath.Join(a.dir, "s-9cac449a0630")
	if got := target(t, sock); got != sLink {
		t.Fatalf("t- leads to %s", got)
	}
	if got := target(t, sLink); got != "/agents/mine" {
		t.Fatalf("s- leads to %s", got)
	}
	a.tunnelOpened(sessA)
	if got := target(t, sLink); got != filepath.Join(a.dir, "f-9cac449a0630") {
		t.Fatalf("with a tunnel s- leads to %s", got)
	}
	a.tunnelClosed(sessA)
	if got := target(t, sLink); got != "/agents/mine" {
		t.Fatalf("after the tunnel s- leads to %s", got)
	}
	a.terminalMoved(termA, sessB)
	if got := target(t, sock); got != filepath.Join(a.dir, "s-25804f14907c") {
		t.Fatalf("moved t- leads to %s", got)
	}
	a.sessionGone(sessB)
	if _, err := os.Lstat(filepath.Join(a.dir, "s-25804f14907c")); !os.IsNotExist(err) {
		t.Fatalf("a destroyed session keeps its link: %v", err)
	}
	a.terminalGone(termA)
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("a closed terminal keeps its link: %v", err)
	}
	a.remove()
	if _, err := os.Stat(a.dir); !os.IsNotExist(err) {
		t.Fatalf("the directory outlives the server: %v", err)
	}
}

// covers: FWD-AGENT-001, FWD-AGENT-002
func TestAgentLinksWithoutAmbient(t *testing.T) {
	run := t.TempDir()
	dir := agentDir(run, "unix:///x/s.sock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// What an earlier run left goes; anything else stays.
	for _, n := range []string{"s-old", "t-old", "ambient", "keep"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// An agent reached through this server's own links counts as none.
	a, err := newAgentLinks(run, "unix:///x/s.sock", filepath.Join(dir, "t-123456789012"))
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "keep" {
		t.Fatalf("after start the directory holds %v", names)
	}
	sock := a.terminal(termA, sessA)
	sLink := filepath.Join(dir, "s-9cac449a0630")
	if got := target(t, sock); got != sLink {
		t.Fatalf("t- leads to %s", got)
	}
	if _, err := os.Lstat(sLink); !os.IsNotExist(err) {
		t.Fatalf("without an agent the session has a link: %v", err)
	}
	a.tunnelOpened(sessA)
	if got := target(t, sLink); got != filepath.Join(dir, "f-9cac449a0630") {
		t.Fatalf("with a tunnel s- leads to %s", got)
	}
	a.tunnelClosed(sessA)
	if _, err := os.Lstat(sLink); !os.IsNotExist(err) {
		t.Fatalf("after the tunnel the session keeps a link: %v", err)
	}
}

// A link where the agent directory goes is refused, not followed.
func TestAgentDirNotALink(t *testing.T) {
	run := t.TempDir()
	dir := agentDir(run, "unix:///x/s.sock")
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := newAgentLinks(run, "unix:///x/s.sock", "/agents/mine"); err == nil {
		t.Fatal("a link for the agent directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "ambient")); !os.IsNotExist(err) {
		t.Fatalf("wrote through the link: %v", err)
	}
}

// A pane's SSH_AUTH_SOCK is its own link, unless its client gave one.
//
// covers: FWD-AGENT-001, TERM-ENV-001
func TestPaneAgentSocket(t *testing.T) {
	run, err := os.MkdirTemp("/tmp", "na-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("SSH_AUTH_SOCK", "/outer/agent")
	ts := startServer(t, func(c *Config) { c.RuntimeDir, c.AmbientAgent = run, "/agents/mine" })
	c := dial(t, ts)
	for _, tc := range []struct {
		env  map[string]string
		want func(string) bool
	}{
		{nil, func(s string) bool {
			return strings.HasPrefix(s, filepath.Join(run, "agent")+"/") && target(t, target(t, s)) == "/agents/mine"
		}},
		{map[string]string{"SSH_AUTH_SOCK": "/given"}, func(s string) bool { return s == "/given" }},
	} {
		cr := c.createSession("ag", &layout{Block: &blockSpec{Options: map[string]any{
			"command": []string{"/bin/sh", "-c", `printf 'SOCK=%s|END\n' "$SSH_AUTH_SOCK"`},
			"exit":    map[string]any{"on_completion": false},
			"env":     tc.env,
		}}})
		sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
		deadline := time.Now().Add(5 * time.Second)
		for {
			text := c.capture(sid, bid)
			if i := strings.Index(text, "SOCK="); i >= 0 && strings.Contains(text[i:], "|END") {
				got := text[i+len("SOCK=") : i+strings.Index(text[i:], "|END")]
				if !tc.want(got) {
					t.Errorf("env %v: SSH_AUTH_SOCK=%s", tc.env, got)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("program output never appeared: %q", text)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
