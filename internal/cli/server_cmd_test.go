// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
	"github.com/bbotella/NemoTerminal/internal/server"
)

// covers: PERSIST-DISCARD-001
func TestServerStopDiscard(t *testing.T) {
	for _, k := range []string{"NEMO_SERVER", "REX_SERVER", "NEMO_SESSION", "REX_SESSION", "NEMO_BLOCK", "REX_BLOCK", "NEMO_CLIENT", "REX_CLIENT"} {
		t.Setenv(k, "")
	}
	dir, err := os.MkdirTemp("/tmp", "nd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	sock, state := filepath.Join(dir, "s.sock"), filepath.Join(dir, "state")
	srv, err := server.New(server.Config{Listen: sock, StateDir: state, Version: "test", Restore: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background()) }()
	if code, _, errs := nemo(t, "-S", sock, "new", "keep"); code != 0 {
		t.Fatalf("new: %d %s", code, errs)
	}
	snapDir := persist.Dir(state, "unix://"+sock)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if s, _ := persist.Load(snapDir); s != nil && len(s.Sessions) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no snapshot written")
		}
		time.Sleep(50 * time.Millisecond)
	}
	code, out, errs := nemo(t, "-S", sock, "server", "stop", "--discard", "--state-dir", state)
	if code != 0 {
		t.Fatalf("stop --discard: %d %q %q", code, out, errs)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if s, err := persist.Load(snapDir); s != nil || err != nil {
		t.Fatalf("saved sessions still there: %+v %v", s, err)
	}
	// With no server running, --discard still deletes.
	if err := persist.Save(snapDir, &persist.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := nemo(t, "-S", sock, "server", "stop", "--discard", "--state-dir", state); code != 0 {
		t.Fatalf("stop --discard without server: %d %s", code, errs)
	}
	if s, _ := persist.Load(snapDir); s != nil {
		t.Fatal("saved sessions kept when no server runs")
	}
}

// covers: OPS-ENV-001
func TestNemoEnvWinsOverRex(t *testing.T) {
	t.Setenv("NEMO_STATE_DIR", "/nemo/state")
	t.Setenv("REX_STATE_DIR", "/rex/state")
	if got := env("STATE_DIR"); got != "/nemo/state" {
		t.Errorf("env(STATE_DIR) = %q, want the NEMO_ value", got)
	}
	t.Setenv("NEMO_STATE_DIR", "")
	if got := env("STATE_DIR"); got != "/rex/state" {
		t.Errorf("env(STATE_DIR) = %q, want the REX_ fallback", got)
	}
}

// covers: CLI-SKILL-017
func TestClientEnvNotADefault(t *testing.T) {
	t.Setenv("NEMO_CLIENT", "client:bogus")
	t.Setenv("REX_CLIENT", "client:bogus")
	// Never reach a real server: a socket path in an empty directory.
	dir := t.TempDir()
	for _, k := range []string{"REX_SERVER", "REX_RUNTIME_DIR", "REX_STATE_DIR", "REX_BLOCK", "REX_SESSION"} {
		t.Setenv(k, "")
	}
	t.Setenv("NEMO_RUNTIME_DIR", dir)
	t.Setenv("NEMO_STATE_DIR", dir)
	g := &globals{server: "unix://" + filepath.Join(dir, "none.sock"), timeout: time.Second}
	cmd := newActionsCmd(g)
	cmd.SetArgs(nil)
	var out, errb strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	// Without a server the command fails to connect, but it must not fail
	// with the "client actions" refusal that only -C may trigger.
	_ = cmd.Execute()
	if strings.Contains(errb.String()+out.String(), "client actions are not available") {
		t.Errorf("NEMO_CLIENT/REX_CLIENT treated as -C: %s", errb.String())
	}
}
