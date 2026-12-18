// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"
)

// covers: TREE-UNDO-001 TREE-UNDO-003
func TestUndoCloseExpires(t *testing.T) {
	old := undoHold
	undoHold = 300 * time.Millisecond
	t.Cleanup(func() { undoHold = old })
	ts := startServer(t, nil)
	c := dial(t, ts)
	l := &layout{Split: &splitSpec{Direction: "horizontal", Before: cmdBlock("/bin/sleep", "60"), After: cmdBlock("/bin/sleep", "60")}}
	cr := c.createSession("u", l)
	sid := cr.SessionID
	b := cr.InitialWindows[0].BlockIDs[1]
	pid := c.childPID(sid, b, "sleep")
	c.call("block.close", map[string]any{"session_id": sid, "block_id": b, "undoable": true}, nil)
	// Held, the program keeps running and nothing says it closed.
	time.Sleep(100 * time.Millisecond)
	if !processExists(pid) {
		t.Fatal("a held block's program ended")
	}
	evs := c.until(2*time.Second, func(e event) bool { return e.Type == "block_closed" })
	if n := len(evs); n == 0 || evs[n-1].field("block_id") != b {
		t.Fatalf("no block_closed for %s when the hold ended: %v", b, types(evs))
	}
	waitGone(t, pid, 5*time.Second)
	if pe := c.callErr("client.undo_close", map[string]any{}); pe == nil || pe.Message != "nothing to undo" {
		t.Errorf("undo after the hold = %v", pe)
	}
}

// covers: TREE-UNDO-003
func TestUndoCloseFreedOnDisconnect(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	l := &layout{Split: &splitSpec{Direction: "horizontal", Before: cmdBlock("/bin/sleep", "60"), After: cmdBlock("/bin/sleep", "60")}}
	cr := c.createSession("u", l)
	sid := cr.SessionID
	b := cr.InitialWindows[0].BlockIDs[1]
	pid := c.childPID(sid, b, "sleep")
	d := dial(t, ts)
	d.attach(sid)
	d.call("block.close", map[string]any{"session_id": sid, "block_id": b, "undoable": true}, nil)
	d.Close()
	waitGone(t, pid, 5*time.Second)
}
