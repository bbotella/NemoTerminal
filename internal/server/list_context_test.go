// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"testing"
)

func splitBlock(t *testing.T, c *evConn, sid, anchor, label string) string {
	t.Helper()
	var out struct {
		BlockIDs []string `json:"block_ids"`
	}
	blk := cmdBlock("/bin/sh", "-c", sleeper).Block
	blk.Label = label
	c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor, "direction": "horizontal",
		"side": "after", "layout": map[string]any{"block": blk}}, &out)
	return out.BlockIDs[0]
}

func newWin(t *testing.T, c *evConn, sid, label string) (string, string) {
	t.Helper()
	var out struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "window_label": label,
		"layout": map[string]any{"block": cmdBlock("/bin/sh", "-c", sleeper).Block}}, &out)
	return out.WindowID, out.BlockIDs[0]
}

func listedBlocks(t *testing.T, c *evConn, sid string) []string {
	t.Helper()
	var out struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &out)
	var ids []string
	for _, b := range out.Blocks {
		ids = append(ids, b.BlockID)
	}
	return ids
}

func sameIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// covers: TREE-M-BLOCKS-001
func TestListBlocksCreationOrder(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("one", cmdBlock("/bin/sh", "-c", sleeper))
	sid, first := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	_, w2b := newWin(t, c, sid, "w2")
	s1 := splitBlock(t, c, sid, first, "s1")
	det := newBlock(c, sid, "det", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	s2 := splitBlock(t, c, sid, first, "s2")
	want := []string{first, w2b, s1, det, s2}
	if got := listedBlocks(t, c, sid); !sameIDs(got, want) {
		t.Fatalf("created: %v, want %v", got, want)
	}
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": s2, "anchor_block_id": w2b}, nil)
	c.call("session.swap_blocks", map[string]any{"session_id": sid, "block_id": s1, "other_block_id": w2b}, nil)
	if got := listedBlocks(t, c, sid); !sameIDs(got, want) {
		t.Fatalf("after move and swap: %v, want %v", got, want)
	}

	// A transferred window's blocks take their places by creation time.
	two := c.createSession("two", cmdBlock("/bin/sh", "-c", sleeper))
	var view struct {
		Windows []struct {
			WindowID string `json:"window_id"`
		} `json:"windows"`
	}
	c.call("session.view", map[string]any{"session_id": sid}, &view)
	c.call("session.transfer_window", map[string]any{"session_id": sid, "window_id": view.Windows[0].WindowID,
		"to_session_id": two.SessionID}, nil)
	got := listedBlocks(t, c, two.SessionID)
	if len(got) < 2 || got[len(got)-1] != two.InitialWindows[0].BlockIDs[0] {
		t.Fatalf("after transfer: %v, want the destination's own block last", got)
	}
}

// covers: TREE-OWNER-003
func TestOwnerInBlockObjects(t *testing.T) {
	ts := startServer(t, nil)
	c, app := dial(t, ts), dial(t, ts)
	cr := c.createSession("own", cmdBlock("/bin/sh", "-c", sleeper))
	sid := cr.SessionID
	app.call("session.attach", map[string]any{"session_id": sid}, nil)
	_, owned := newWin(t, app, sid, "owned")

	var list struct {
		Blocks []map[string]json.RawMessage `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &list)
	for _, b := range list.Blocks {
		var id string
		_ = json.Unmarshal(b["block_id"], &id)
		_, has := b["owner"]
		if id == owned {
			var o string
			_ = json.Unmarshal(b["owner"], &o)
			if o != app.Welcome.Client.ID {
				t.Errorf("owned block owner = %q, want %s", o, app.Welcome.Client.ID)
			}
		} else if has {
			t.Errorf("unowned block %s has an owner", id)
		}
	}
	raw, err := c.CallRaw(t.Context(), "session.describe_block", map[string]any{"session_id": sid, "block_id": owned})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Block json.RawMessage `json:"block"`
		API   struct {
			Methods map[string]struct {
				Description string `json:"description"`
			} `json:"methods"`
			Events map[string]json.RawMessage `json:"events"`
		} `json:"api"`
	}
	_ = json.Unmarshal(raw, &d)
	var keys []string
	dec := json.NewDecoder(bytes.NewReader(d.Block))
	dec.Token()
	for dec.More() {
		k, _ := dec.Token()
		keys = append(keys, k.(string))
		var v json.RawMessage
		_ = dec.Decode(&v)
	}
	if len(keys) == 0 || keys[len(keys)-1] != "owner" {
		t.Errorf("describe_block keys = %v, want owner last", keys)
	}
	if d.API.Methods["write"].Description == "" || len(d.API.Events) == 0 {
		t.Errorf("describe_block api lacks descriptions or events: %d events", len(d.API.Events))
	}
	var view struct {
		Windows []struct {
			Layers []struct {
				Blocks []struct {
					BlockID string `json:"block_id"`
					Owner   string `json:"owner"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	c.call("session.view", map[string]any{"session_id": sid}, &view)
	found := false
	for _, w := range view.Windows {
		for _, b := range w.Layers[0].Blocks {
			if b.BlockID == owned {
				found = b.Owner == app.Welcome.Client.ID
			}
		}
	}
	if !found {
		t.Error("the view does not show the owner")
	}
}

// covers: TREE-M-RESOLVE-006
func TestResolveContext(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	a := c.createSession("a", cmdBlock("/bin/sh", "-c", sleeper))
	a1 := a.InitialWindows[0].BlockIDs[0]
	_, a2 := newWin(t, c, a.SessionID, "w2")
	det := newBlock(c, a.SessionID, "det", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	b := c.createSession("b", cmdBlock("/bin/sh", "-c", sleeper))
	b1 := b.InitialWindows[0].BlockIDs[0]
	stale := "block:01a283e5-0000-7000-8000-000000000000"

	res := func(kind, q string, ctx, scope map[string]any) map[string]any {
		t.Helper()
		req := map[string]any{"kinds": []string{kind}, "queries": []string{q}, "context": ctx}
		if scope != nil {
			req["scope"] = scope
		}
		var out resolveReply
		c.call("target.resolve", req, &out)
		r := out.Results[0]
		m := map[string]any{"status": r.Status}
		for k, v := range r.Target {
			m[k] = v
		}
		return m
	}
	ctxB := map[string]any{"block_id": a1}
	cases := []struct {
		name, kind, q string
		ctx, scope    map[string]any
		status, key   string
		want          any
	}{
		{"session from block", "session", "", map[string]any{"block_id": b1}, nil, "resolved", "session_id", b.SessionID},
		{"stale block ignored", "session", "", map[string]any{"block_id": stale}, nil, "ambiguous", "", nil},
		{"stale block, live session", "session", "", map[string]any{"block_id": stale, "session_id": b.SessionID}, nil, "resolved", "session_id", b.SessionID},
		{"block wins over session", "session", "", map[string]any{"block_id": a1, "session_id": b.SessionID}, nil, "resolved", "session_id", a.SessionID},
		{"window of the block", "window", "", ctxB, nil, "resolved", "label", "Window " + a.InitialWindows[0].WindowID[len(a.InitialWindows[0].WindowID)-8:]},
		{"the block itself", "block", "", ctxB, nil, "resolved", "block_id", a1},
		{"detached block", "block", "", map[string]any{"block_id": det}, nil, "resolved", "where", "detached"},
		{"detached: active window", "window", "", map[string]any{"block_id": det}, nil, "resolved", "label", "w2"},
		{"session: focused block", "block", "", map[string]any{"session_id": a.SessionID}, nil, "resolved", "block_id", a2},
		{"scoped queries", "window", "1", map[string]any{"block_id": b1}, nil, "resolved", "session_id", b.SessionID},
		{"other session's block", "block", a2, map[string]any{"block_id": b1}, nil, "not_found", "", nil},
		{"session queries unscoped", "session", "a", map[string]any{"block_id": b1}, nil, "resolved", "session_id", a.SessionID},
		{"explicit scope wins", "block", "", ctxB, map[string]any{"session": "b"}, "resolved", "block_id", b1},
		{"window scope elsewhere", "block", "", ctxB, map[string]any{"window": "w2"}, "resolved", "block_id", a2},
	}
	for _, tc := range cases {
		got := res(tc.kind, tc.q, tc.ctx, tc.scope)
		if got["status"] != tc.status || (tc.key != "" && got[tc.key] != tc.want) {
			t.Errorf("%s: %v, want %s with %s=%v", tc.name, got, tc.status, tc.key, tc.want)
		}
		if tc.status == "resolved" && tc.kind == "block" && tc.scope == nil {
			if w, _ := got["where"].(string); len(w) > 9 && w[len(w)-4:] == " of a" {
				t.Errorf("%s: where %q names the session", tc.name, w)
			}
		}
	}
	for _, bad := range []map[string]any{{"block_id": ""}, {"block_id": "a2"}, {"session_id": "a"}} {
		if pe := c.callErr("target.resolve", map[string]any{"kinds": []string{"session"}, "queries": []string{""}, "context": bad}); pe.Code != "bad_request" {
			t.Errorf("context %v: %v, want bad_request", bad, pe)
		}
	}
}
