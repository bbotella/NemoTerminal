// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"
)

// covers: TREE-PREVIEW-001
func TestPreviewHistoryAndTimedUndo(t *testing.T) {
	c := dial(t, startServer(t, nil))
	cr := c.createSession("past", &layout{Split: &splitSpec{
		Direction: "horizontal",
		Before:    cmdBlock("/bin/sleep", "60"),
		After:     cmdBlock("/bin/sleep", "60"),
	}})
	sid, ids := cr.SessionID, cr.InitialWindows[0].BlockIDs
	for _, b := range ids {
		c.call("session.focus_block", o("session_id", sid, "block_id", b), nil)
	}
	var r struct {
		Block    string `json:"block_id"`
		Cursor   uint64
		Reversed bool
	}
	c.call("server.focus_history.reverse", o("session_id", sid), &r)
	if !r.Reversed || r.Cursor == 0 || r.Block != ids[0] {
		t.Fatalf("history: %+v", r)
	}
	c.call("block.close", o("session_id", sid, "block_id", ids[1], "undoable_for_secs", 2), nil)
	c.call("client.undo_close", o(), nil)
	if (undoOptions{Seconds: 10000}).duration() != 600*time.Second {
		t.Fatal("unbounded close")
	}
}

// covers: TREE-PREVIEW-001
func TestPreviewAdjacent(t *testing.T) {
	panes := []paneRect{{"top", rect{0, 0, .5, .5}, -1}, {"low", rect{0, .5, .5, .5}, -1}, {"far", rect{.75, 0, .25, 1}, -1}}
	from := rect{.5, 0, .25, 1}
	if v := adjacent(panes, "s", from, "left", false, []paneVisit{{block: "low"}}); v != "low" {
		t.Errorf("last neighbor %q", v)
	}
	if v := adjacent(panes, "s", rect{.25, 0, .25, 1}, "right", false, nil); v != "far" {
		t.Errorf("floating fallback %q", v)
	}
}
