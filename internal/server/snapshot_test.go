// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
)

// runServer runs a server on dir until the returned stop function is called.
func runServer(t *testing.T, dir string, restore bool) (*testServer, func()) {
	t.Helper()
	srv, err := New(Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		Version: "test", Restore: restore})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{srv: srv, dir: dir, ep: srv.Endpoint(), done: make(chan error, 1)}
	go func() { ts.done <- srv.Serve(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case <-ts.done:
		case <-time.After(8 * time.Second):
			t.Fatal("Serve did not return")
		}
	}
	t.Cleanup(stop)
	return ts, stop
}

func inspect(c *evConn, id string) map[string]any {
	var v map[string]any
	c.call("session.view", map[string]any{"session_id": id}, &v)
	if inner, ok := v["view"].(map[string]any); ok {
		v = inner
	}
	delete(v, "revision")
	delete(v, "clients")
	return v
}

// covers: PERSIST-SAVE-001, PERSIST-RESTORE-001, PERSIST-RESTORE-002
func TestRestoreTree(t *testing.T) {
	dir := shortDir(t)
	cwd, _ := filepath.EvalSymlinks(shortDir(t))
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	ratio := 0.3
	sh := func(label string) *layout {
		return &layout{Block: &blockSpec{Label: label, Options: map[string]any{
			"command": []string{"/bin/sh"}, "cwd": cwd}}}
	}
	cr := c.createSession("work", &layout{Split: &splitSpec{Direction: "horizontal", Ratio: &ratio,
		Before: sh("left"), After: sh("right")}})
	before := inspect(c, cr.SessionID)
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	after := inspect(c2, cr.SessionID)
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) != string(b2) {
		t.Fatalf("restored tree differs\nbefore %s\nafter  %s", b1, b2)
	}
	var rev struct {
		Revision int64 `json:"revision"`
	}
	c2.call("session.view", map[string]any{"session_id": cr.SessionID}, &rev)
	if rev.Revision < generationStep {
		t.Errorf("revision after restore = %d, want ≥ %d", rev.Revision, int64(generationStep))
	}
	// Restored blocks run the user's shell in the saved directory.
	right := cr.InitialWindows[0].BlockIDs[1]
	deadline := time.Now().Add(3 * time.Second)
	for {
		p := c2.process(cr.SessionID, right)
		if p.Child != nil && p.Child.Cwd == cwd {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restored block cwd = %+v, want %s", p.Child, cwd)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// covers: PERSIST-OFF-001
func TestRestoreOff(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, false)
	c := dial(t, ts)
	c.createSession("work", cmdBlock("/bin/sh"))
	stop()
	if matches, _ := filepath.Glob(filepath.Join(dir, "state", "servers", "*", "snapshot.json")); len(matches) > 0 {
		t.Fatalf("snapshot written with restore off: %v", matches)
	}
}

// covers: PERSIST-FORMAT-002
func TestNewerSnapshotKept(t *testing.T) {
	dir := shortDir(t)
	ep := "unix://" + filepath.Join(dir, "s.sock")
	snapDir := persist.Dir(filepath.Join(dir, "state"), ep)
	os.MkdirAll(snapDir, 0o700)
	newer := []byte(`{"version":99,"sessions":[]}`)
	os.WriteFile(filepath.Join(snapDir, "snapshot.json"), newer, 0o600)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	c.createSession("work", cmdBlock("/bin/sh"))
	time.Sleep(2 * saveDelay)
	stop()
	got, _ := os.ReadFile(filepath.Join(snapDir, "snapshot.json"))
	if string(got) != string(newer) {
		t.Fatalf("newer snapshot overwritten: %s", got)
	}
}
