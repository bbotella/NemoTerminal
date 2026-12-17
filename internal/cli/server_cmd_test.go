// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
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
