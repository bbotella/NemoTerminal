// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// covers: TREE-OWNER-006, TREE-OWNER-007, SRV-CLIENT-005
// A lost owner's block passes to the client waiting for it; when the lost
// client comes back it takes the block back, and the other client waits
// again.
func TestOwnerLostPassesAndRestores(t *testing.T) {
	ts := startServer(t, func(c *Config) { c.LostClientTTL = 5 * time.Second })
	watcher := dial(t, ts)
	sess := watcher.createSession("own", cmdBlock("/bin/sh", "-c", "sleep 600"))
	sid := sess.SessionID
	blk := sess.InitialWindows[0].BlockIDs[0]
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)

	victim, wb := dialRaw(t, ts.ep, helloWith(nil, "one", ""))
	w := parseWelcome(t, wb)
	rawCall(t, victim, "session.attach", map[string]any{"session_id": sid})
	rawCall(t, victim, "session.own_block", map[string]any{"session_id": sid})
	other, ob := dialRaw(t, ts.ep, helloWith(nil, "two", ""))
	otherID := parseWelcome(t, ob).Client.ID
	rawCall(t, other, "session.attach", map[string]any{"session_id": sid})
	rawCall(t, other, "session.own_block", map[string]any{"session_id": sid, "mode": "request"})
	watcher.drain()

	victim.ws.CloseNow()
	evs := watcher.until(3*time.Second, isType("session_view_changed"))
	owners := slices.DeleteFunc(evs, func(e event) bool { return e.Type != "block_owner_changed" })
	if len(owners) != 1 || owners[0].field("owner") != otherID || owners[0].field("previous") != w.Client.ID || owners[0].field("reason") != "lost" {
		t.Fatalf("on the drop: %v", owners)
	}

	back, _ := dialRaw(t, ts.ep, helloWith(w.Client.Token, "one", ""))
	evs = watcher.until(3*time.Second, isType("session_view_changed"))
	owners = slices.DeleteFunc(evs, func(e event) bool { return e.Type != "block_owner_changed" })
	if len(owners) != 1 || owners[0].field("owner") != w.Client.ID || owners[0].field("previous") != otherID || owners[0].field("reason") != "restore" {
		t.Fatalf("on the resume: %v", owners)
	}

	// The other client waits next in line again.
	var r struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
			Owner   string `json:"owner"`
		} `json:"blocks"`
	}
	raw := rawCall(t, back, "session.disown_block", map[string]any{"session_id": sid})
	_ = json.Unmarshal(raw, &r)
	if len(r.Blocks) != 1 || r.Blocks[0].BlockID != blk || r.Blocks[0].Owner != otherID {
		t.Fatalf("disown after resume = %s", raw)
	}
}
