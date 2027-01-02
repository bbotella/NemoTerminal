// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/internal/vt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// attachFixture is a session with two windows (blocks a and b split in the
// first, c alone in the second) and a detached block d, plus a second
// session s2 with one window. It is made by a connection of its own.
type attachFixture struct {
	sid, w1, w2, a, b, c, d string
	s2, s2w, s2b            string
}

func newAttachFixture(t *testing.T, ts *testServer) attachFixture {
	t.Helper()
	own := dial(t, ts)
	var f attachFixture
	cr := own.createSession("one", cmdBlock("sleep", "60"))
	f.sid, f.w1, f.a = cr.SessionID, cr.InitialWindows[0].WindowID, cr.InitialWindows[0].BlockIDs[0]
	var sp struct {
		BlockIDs []string `json:"block_ids"`
	}
	own.call("session.new_split", map[string]any{"session_id": f.sid, "anchor_id": f.a, "direction": "horizontal",
		"side": "after", "layout": cmdBlock("sleep", "60")}, &sp)
	f.b = sp.BlockIDs[0]
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	own.call("session.new_window", map[string]any{"session_id": f.sid, "layout": cmdBlock("sleep", "60"), "focus": false}, &nw)
	f.w2, f.c = nw.WindowID, nw.BlockIDs[0]
	var nb struct {
		BlockID string `json:"block_id"`
	}
	own.call("session.new_block", map[string]any{"session_id": f.sid, "flavor": TerminalShellFlavor,
		"options": map[string]any{"command": []string{"sleep", "60"}}}, &nb)
	f.d = nb.BlockID
	cr2 := own.createSession("two", cmdBlock("sleep", "60"))
	f.s2, f.s2w, f.s2b = cr2.SessionID, cr2.InitialWindows[0].WindowID, cr2.InitialWindows[0].BlockIDs[0]
	return f
}

// notAttached reports whether err is the refusal of TREE-ATTACH-001 for sid.
func notAttached(err *proto.Error, sid string) bool {
	return err != nil && err.Code == "conflict" && err.Status == 409 &&
		err.Message == "stream is not attached to session "+sid
}

// callAny sends a request and returns its error, if any.
func (c *evConn) callAny(method string, payload any) *proto.Error {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res json.RawMessage
	err := c.Call(ctx, method, payload, &res)
	if err == nil {
		return nil
	}
	pe, ok := err.(*proto.Error)
	if !ok {
		c.t.Fatalf("%s: %v", method, err)
	}
	return pe
}

// covers: TREE-ATTACH-001
func TestAttachRequired(t *testing.T) {
	ts := startServer(t, nil)
	f := newAttachFixture(t, ts)
	sh := cmdBlock("sleep", "60")
	// In an order that keeps each request valid when the caller is attached.
	cases := []struct {
		method  string
		payload map[string]any
	}{
		{"session.view", map[string]any{"session_id": f.sid}},
		{"session.list_clients", map[string]any{"session_id": f.sid}},
		{"session.list_blocks", map[string]any{"session_id": f.sid}},
		{"session.describe_block", map[string]any{"session_id": f.sid, "block_id": f.a}},
		{"session.help", map[string]any{"session_id": f.sid}},
		{"block.method", map[string]any{"session_id": f.sid, "block_id": f.a, "method": "size"}},
		{TerminalCreator + ".clear", map[string]any{"session_id": f.sid, "block_id": f.a}},
		{"block.event", map[string]any{"session_id": f.sid, "block_id": f.a, "event": map[string]any{"type": "x"}}},
		{"data.connect", map[string]any{"session_id": f.sid, "block_id": f.a, "data_ref_id": "r1"}},
		{"client.key", map[string]any{"session_id": f.sid, "key": map[string]any{"key": "a", "action": "press"}}},
		{"focus_history.reverse", map[string]any{"session_id": f.sid}},
		{"session.new_window", map[string]any{"session_id": f.sid, "layout": sh, "focus": false}},
		{"session.new_split", map[string]any{"session_id": f.sid, "anchor_id": f.a, "direction": "vertical", "side": "after", "layout": sh}},
		{"session.new_block", map[string]any{"session_id": f.sid, "flavor": TerminalShellFlavor}},
		{"session.new_layer", map[string]any{"session_id": f.sid, "window_id": f.w1, "bounds": []float64{0, 0, 1, 1}, "layout": sh}},
		{"session.float_block", map[string]any{"session_id": f.sid, "block_id": f.a, "bounds": []float64{0, 0, 1, 1}}},
		{"session.own_block", map[string]any{"session_id": f.sid, "block_ids": []string{f.a}}},
		{"session.disown_block", map[string]any{"session_id": f.sid, "block_ids": []string{f.a}}},
		{"session.detach_block", map[string]any{"session_id": f.sid, "block_id": f.a}},
		{"session.close_layer", map[string]any{"session_id": f.sid, "layer_id": "layer:x"}},
		{"session.raise_layer", map[string]any{"session_id": f.sid, "layer_id": "layer:x"}},
		{"session.lower_layer", map[string]any{"session_id": f.sid, "layer_id": "layer:x"}},
		{"session.resize_layer", map[string]any{"session_id": f.sid, "layer_id": "layer:x", "bounds": []float64{0, 0, 1, 1}}},
		{"session.set_layer_state", map[string]any{"session_id": f.sid, "layer_id": "layer:x", "state": "normal"}},
		{"session.focus_window", map[string]any{"session_id": f.sid, "window_id": f.w2}},
		{"session.focus_block", map[string]any{"session_id": f.sid, "block_id": f.b}},
		{"session.focus_direction", map[string]any{"session_id": f.sid, "direction": "left"}},
		{"session.focus_next_pane", map[string]any{"session_id": f.sid}},
		{"session.focus_previous_pane", map[string]any{"session_id": f.sid}},
		{"session.focus_next_window", map[string]any{"session_id": f.sid}},
		{"session.focus_previous_window", map[string]any{"session_id": f.sid}},
		{"session.zoom_block", map[string]any{"session_id": f.sid, "block_id": f.a}},
		{"session.set_label", map[string]any{"session_id": f.sid, "label": "x"}},
		{"session.set_window_label", map[string]any{"session_id": f.sid, "window_id": f.w1, "label": "x"}},
		{"session.set_block_label", map[string]any{"session_id": f.sid, "block_id": f.a, "label": "x"}},
		{"session.swap_blocks", map[string]any{"session_id": f.sid, "block_id": f.a, "other_block_id": f.b}},
		{"session.resize_pane", map[string]any{"session_id": f.sid, "before_block_id": f.b, "after_block_id": f.a, "direction": "horizontal", "ratio": 0.3}},
		{"session.move_window", map[string]any{"session_id": f.sid, "window_id": f.w2, "before_window_id": f.w1}},
		{"session.move", map[string]any{"session_id": f.sid, "before_session_id": f.s2}},
		{"session.move_block", map[string]any{"session_id": f.sid, "block_id": f.d, "anchor_block_id": f.a}},
		{"block.close", map[string]any{"session_id": f.sid, "block_id": f.b}},
		{"session.transfer_window", map[string]any{"session_id": f.sid, "window_id": f.w2, "to_session_id": f.s2}},
		{"session.close_window", map[string]any{"session_id": f.sid, "window_id": f.w1}},
		{"session.destroy", map[string]any{"session_id": f.sid}},
	}
	out := dial(t, ts)
	for _, tc := range cases {
		if err := out.callAny(tc.method, tc.payload); !notAttached(err, f.sid) {
			t.Errorf("%s not attached: %v, want the attach conflict", tc.method, err)
		}
	}
	// Nothing changed meanwhile.
	in := dial(t, ts)
	in.attach(f.sid)
	var v viewResp
	in.call("session.view", map[string]any{"session_id": f.sid}, &v)
	if v.Label != "one" || len(v.Windows) != 2 {
		t.Fatalf("view after refused requests = %+v", v)
	}
	for _, tc := range cases {
		if err := in.callAny(tc.method, tc.payload); err != nil && err.Code == "conflict" && strings.Contains(err.Message, "not attached") {
			t.Errorf("%s attached: %v", tc.method, err)
		}
	}
	// Methods that need no attachment.
	for _, tc := range []struct {
		method  string
		payload map[string]any
	}{
		{"session.list", nil},
		{"target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{""}, "scope": map[string]any{"session": f.s2}}},
		{"client.list", map[string]any{"session_id": f.s2}},
		{"focus_history.reverse", map[string]any{}},
		{"block_creator.list", nil},
		{"session.attach", map[string]any{"session_id": f.s2}},
	} {
		if err := out.callAny(tc.method, tc.payload); err != nil {
			t.Errorf("%s not attached: %v", tc.method, err)
		}
	}
}

// covers: TREE-ATTACH-002
func TestAttachCheckOrder(t *testing.T) {
	ts := startServer(t, nil)
	f := newAttachFixture(t, ts)
	c := dial(t, ts)
	const missing = "session:01900000-0000-7000-8000-000000000000"
	if err := c.callAny("session.new_split", map[string]any{"session_id": missing, "anchor_id": f.a, "direction": "diagonal"}); err == nil ||
		err.Code != "session_not_found" || err.Status != 404 || err.Message != "session "+missing+" not found" {
		t.Errorf("missing session: %v", err)
	}
	if err := c.callAny("session.set_label", map[string]any{"session_id": 7, "label": "x"}); err == nil || err.Code != "bad_request" {
		t.Errorf("unreadable session_id: %v", err)
	}
	for _, tc := range []struct {
		method  string
		payload map[string]any
	}{
		{"session.new_split", map[string]any{"session_id": f.sid, "anchor_id": f.a, "direction": "diagonal", "side": "after"}},
		{"session.new_split", map[string]any{"session_id": f.sid, "anchor_id": f.a, "direction": "vertical", "side": "after", "ratio": 2}},
		{"session.focus_block", map[string]any{"session_id": f.sid, "block_id": "block:01900000-0000-7000-8000-000000000000"}},
		{"session.focus_block", map[string]any{"session_id": f.sid}},
		{"session.set_label", map[string]any{"session_id": f.sid, "label": 5}},
		{"session.new_block", map[string]any{"session_id": f.sid}},
		{"session.close_window", map[string]any{"session_id": f.sid, "window_id": "window:01900000-0000-7000-8000-000000000000"}},
		{"session.focus_direction", map[string]any{"session_id": f.sid, "direction": "sideways"}},
		{"block.method", map[string]any{"session_id": f.sid, "block_id": f.a, "method": "nope"}},
		{"session.transfer_window", map[string]any{"session_id": f.sid, "window_id": f.w2, "to_session_id": missing}},
	} {
		if err := c.callAny(tc.method, tc.payload); !notAttached(err, f.sid) {
			t.Errorf("%s %v not attached: %v, want the attach conflict", tc.method, tc.payload, err)
		}
	}
	// Attached, the same mistakes are reported for themselves.
	c.attach(f.sid)
	if err := c.callAny("session.new_split", map[string]any{"session_id": f.sid, "anchor_id": f.a, "direction": "diagonal", "side": "after"}); err == nil || err.Code != "bad_request" {
		t.Errorf("bad direction attached: %v", err)
	}
}

// covers: TREE-ATTACH-003
func TestAttachScope(t *testing.T) {
	ts := startServer(t, nil)
	x := dial(t, ts)
	// Creating does not attach.
	cr := x.createDetached("mine", cmdBlock("sleep", "60"))
	if err := x.callAny("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "y"}); !notAttached(err, cr.SessionID) {
		t.Errorf("creator before attaching: %v", err)
	}
	var clients struct {
		Clients []any `json:"clients"`
	}
	x.attach(cr.SessionID)
	x.call("session.list_clients", map[string]any{"session_id": cr.SessionID}, &clients)
	if len(clients.Clients) != 1 {
		t.Errorf("clients after one attach = %v", clients.Clients)
	}
	x.attach(cr.SessionID) // again: still one client
	x.call("session.list_clients", map[string]any{"session_id": cr.SessionID}, &clients)
	if len(clients.Clients) != 1 {
		t.Errorf("clients after attaching twice = %v", clients.Clients)
	}
	x.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "y"}, nil)
	// Another connection of the same user is not attached.
	y := dial(t, ts)
	if err := y.callAny("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "z"}); !notAttached(err, cr.SessionID) {
		t.Errorf("second connection: %v", err)
	}
	// Attached to the other session only: a transfer from it into this one,
	// and moving it before this one, need no attachment here.
	other := y.createSession("other", cmdBlock("sleep", "60"))
	y.call("session.transfer_window", map[string]any{"session_id": other.SessionID,
		"window_id": other.InitialWindows[0].WindowID, "to_session_id": cr.SessionID}, nil)
	y.call("session.move", map[string]any{"session_id": other.SessionID, "before_session_id": cr.SessionID}, nil)
	if err := y.callAny("session.move", map[string]any{"session_id": cr.SessionID, "before_session_id": other.SessionID}); !notAttached(err, cr.SessionID) {
		t.Errorf("moving the session not attached to: %v", err)
	}
	// session.attach_all, either scope, attaches to every session, later
	// ones too.
	for _, scope := range []string{"session", "all"} {
		w := dial(t, ts)
		w.call("session.attach_all", map[string]any{"event_scope": scope}, nil)
		w.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "w-" + scope}, nil)
		later := x.createDetached("later-"+scope, nil)
		w.call("session.set_label", map[string]any{"session_id": later.SessionID, "label": "seen-" + scope}, nil)
	}
	// A destroyed session is not found, for its client too.
	x.call("session.destroy", map[string]any{"session_id": cr.SessionID}, nil)
	if err := x.callAny("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "z"}); err == nil || err.Code != "session_not_found" {
		t.Errorf("after destroy: %v", err)
	}
}

const attachLua = `
rex.action{ name = "label", title = "Label", run = function(ctx, args)
  local r, err = rex.call("session.set_label", { session_id = args.sid, label = "from-action" })
  return { ok = r ~= nil, err = err }
end }
rex.action{ name = "make", title = "Make", run = function(ctx)
  local r = rex.call("session.create", { label = "made" })
  local _, err = rex.call("session.set_label", { session_id = r.session_id, label = "changed" })
  return { err = err }
end }
`

// covers: TREE-ATTACH-004
func TestAttachActions(t *testing.T) {
	ts, _ := startConfigServer(t, attachLua)
	own := dial(t, ts)
	cr := own.createSession("act", cmdBlock("sleep", "60"))
	sid := cr.SessionID
	c := dial(t, ts)
	// Named for a session: checked before the action is looked up.
	for _, name := range []string{"label", "nope"} {
		if err := c.callAny("client.action", map[string]any{"action": name, "session_id": sid}); !notAttached(err, sid) {
			t.Errorf("action %q for a session not attached to: %v", name, err)
		}
	}
	if err := c.callAny("client.action", map[string]any{"action": "foo.bar", "session_id": sid}); err == nil || err.Code != "not_found" {
		t.Errorf("client action foo.bar: %v", err)
	}
	if err := c.callAny("client.action", map[string]any{"action": TerminalCreator + ".nope", "session_id": sid}); err == nil || err.Code != "not_found" {
		t.Errorf("unknown block action: %v", err)
	}
	if err := c.callAny("client.action", map[string]any{"action": TerminalCreator + ".clear", "session_id": sid}); !notAttached(err, sid) {
		t.Errorf("block action not attached: %v", err)
	}
	// A server action can reach another session without subscribing its caller.
	type res struct {
		Result struct {
			OK  bool   `json:"ok"`
			Err string `json:"err"`
		} `json:"result"`
	}
	var r res
	c.call("client.action", map[string]any{"action": "label", "args": map[string]any{"sid": sid}}, &r)
	if !r.Result.OK || r.Result.Err != "" {
		t.Errorf("action not attached: %+v", r)
	}
	r = res{}
	c.call("client.action", map[string]any{"action": "make"}, &r)
	if r.Result.Err != "" {
		t.Errorf("action changing the session it made: %+v", r)
	}
	if err := c.callAny("session.view", o("session_id", sid)); !notAttached(err, sid) {
		t.Fatalf("action subscribed caller: %v", err)
	}
	c.attach(sid)
	r = res{}
	c.call("client.action", map[string]any{"action": "label", "args": map[string]any{"sid": sid}}, &r)
	if !r.Result.OK {
		t.Errorf("action attached: %+v", r)
	}
	c.call("client.action", map[string]any{"action": TerminalCreator + ".clear", "session_id": sid}, nil)
}

// lowerCap sets a limit for one test; call it before starting the server.
func lowerCap(t *testing.T, p *int, v int) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// covers: TREE-CAP-001
func TestSessionCap(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	var first string
	for i := 0; i < 64; i++ {
		cr := c.createDetached(fmt.Sprint("s", i), nil)
		if i == 0 {
			first = cr.SessionID
		}
	}
	want := "server already has its maximum of 64 sessions; destroy one before creating another"
	if err := c.callAny("session.create", map[string]any{"label": "over"}); err == nil || err.Code != "conflict" || err.Status != 409 || err.Message != want {
		t.Fatalf("65th session: %v", err)
	}
	c.attach(first)
	c.call("session.destroy", map[string]any{"session_id": first}, nil)
	c.createDetached("again", nil)
	// Restoring is not limited: sessions beyond 64 come back.
	ts.srv.mu.Lock()
	for i := 0; i < 3; i++ {
		ts.srv.sessions = append(ts.srv.sessions, &Session{ID: proto.NewID("session"), Label: fmt.Sprint("extra", i),
			clients: map[*conn]bool{}, created: time.Now()})
	}
	ts.srv.mu.Unlock()
	stop()
	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	var list struct {
		Sessions []any `json:"sessions"`
	}
	c2.call("session.list", nil, &list)
	if len(list.Sessions) != 67 {
		t.Fatalf("restored %d sessions, want 67", len(list.Sessions))
	}
	if err := c2.callAny("session.create", nil); err == nil || err.Message != want {
		t.Errorf("create after restoring 67: %v", err)
	}
}

// chainLayout is a layout of n blocks.
func chainLayout(n int) *layout {
	if n == 1 {
		return cmdBlock("sleep", "60")
	}
	return &layout{Split: &splitSpec{Direction: "horizontal", Before: cmdBlock("sleep", "60"), After: chainLayout(n - 1)}}
}

// covers: TREE-CAP-002, TREE-CAP-003
func TestWindowAndPaneCaps(t *testing.T) {
	// The full limits, where nothing is started before the refusal.
	ts := startServer(t, nil)
	c := dial(t, ts)
	var wins []any
	for i := 0; i < 65; i++ {
		wins = append(wins, map[string]any{"layout": cmdBlock("sleep", "60")})
	}
	err := c.callAny("session.create", map[string]any{"label": "w", "initial_windows": wins})
	if err == nil || err.Code != "conflict" || err.Message != "initial_windows[64]: limit reached: the session already has its maximum of 64 windows; close one before opening another" {
		t.Errorf("65 initial windows: %v", err)
	}
	err = c.callAny("session.create", map[string]any{"label": "p", "initial_windows": []any{map[string]any{"layout": chainLayout(65)}}})
	if err == nil || err.Code != "conflict" || !strings.HasPrefix(err.Message, "initial_windows[0]: limit reached: window window:") ||
		!strings.HasSuffix(err.Message, " would have 65 panes, more than its maximum of 64; close a pane or use another window") {
		t.Errorf("65 panes: %v", err)
	}
	var list struct {
		Sessions []any `json:"sessions"`
	}
	c.call("session.list", nil, &list)
	if len(list.Sessions) != 0 {
		t.Errorf("refused creations left %d sessions", len(list.Sessions))
	}
	cr := c.createSession("one", cmdBlock("sleep", "60"))
	err = c.callAny("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": chainLayout(65)})
	if err == nil || !strings.HasSuffix(err.Message, " would have 65 panes, more than its maximum of 64; close a pane or use another window") {
		t.Errorf("new window of 65 panes: %v", err)
	}
}

// covers: TREE-CAP-002, TREE-CAP-003
func TestCapsOnChanges(t *testing.T) {
	lowerCap(t, &maxWindows, 2)
	lowerCap(t, &maxPanes, 3)
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("full", chainLayout(2))
	sid, w1 := cr.SessionID, cr.InitialWindows[0].WindowID
	a := cr.InitialWindows[0].BlockIDs[0]
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "layout": cmdBlock("sleep", "60"), "focus": false}, &nw)
	err := c.callAny("session.new_window", map[string]any{"session_id": sid, "layout": cmdBlock("sleep", "60")})
	if err == nil || err.Code != "conflict" || err.Message != "limit reached: the session already has its maximum of 2 windows; close one before opening another" {
		t.Errorf("third window: %v", err)
	}
	src := c.createSession("src", cmdBlock("sleep", "60"))
	err = c.callAny("session.transfer_window", map[string]any{"session_id": src.SessionID, "window_id": src.InitialWindows[0].WindowID, "to_session_id": sid})
	if err == nil || err.Message != "limit reached: the session already has its maximum of 2 windows; close one before moving another in" {
		t.Errorf("transfer into a full session: %v", err)
	}
	paneErr := func(n int) string {
		return fmt.Sprintf("limit reached: window %s would have %d panes, more than its maximum of 3; close a pane or use another window", w1, n)
	}
	if err := c.callAny("session.new_split", map[string]any{"session_id": sid, "anchor_id": a, "direction": "vertical", "side": "after", "layout": chainLayout(2)}); err == nil || err.Message != paneErr(4) {
		t.Errorf("split of two into two panes: %v", err)
	}
	c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": a, "direction": "vertical", "side": "after", "layout": cmdBlock("sleep", "60")}, nil)
	if err := c.callAny("session.new_split", map[string]any{"session_id": sid, "anchor_id": a, "direction": "vertical", "side": "after", "layout": cmdBlock("sleep", "60")}); err == nil || err.Message != paneErr(4) {
		t.Errorf("fourth pane: %v", err)
	}
	if err := c.callAny("session.move_block", map[string]any{"session_id": sid, "block_id": nw.BlockIDs[0], "anchor_block_id": a}); err == nil || err.Message != paneErr(4) {
		t.Errorf("block moved in from another window: %v", err)
	}
	var nb struct {
		BlockID string `json:"block_id"`
	}
	c.call("session.new_block", map[string]any{"session_id": sid, "flavor": TerminalShellFlavor, "options": map[string]any{"command": []string{"sleep", "60"}}}, &nb)
	if err := c.callAny("session.move_block", map[string]any{"session_id": sid, "block_id": nb.BlockID, "anchor_block_id": a}); err == nil || err.Message != paneErr(4) {
		t.Errorf("detached block moved into a full window: %v", err)
	}
	var v viewResp
	c.call("session.view", map[string]any{"session_id": sid}, &v)
	blocks := v.Windows[0].Layers[0].Blocks
	if len(blocks) != 3 {
		t.Fatalf("full window holds %d blocks", len(blocks))
	}
	// Moves within the window and swaps across windows are allowed.
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": blocks[2].BlockID, "anchor_block_id": blocks[0].BlockID, "side": "before"}, nil)
	c.call("session.swap_blocks", map[string]any{"session_id": sid, "block_id": nw.BlockIDs[0], "other_block_id": a}, nil)
}

// TestLimitsFromConfig checks that the limits.* settings replace the
// default limits, upward and downward, and that the refusals name them.
//
// covers: CFG-SET-004, TREE-CAP-001, TREE-CAP-002, TREE-CAP-003
func TestLimitsFromConfig(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "init.lua")
	src := "rex.set(\"limits.sessions\", 70)\nrex.set(\"limits.windows\", 2)\nrex.set(\"limits.panes\", 1)\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, func(c *Config) { c.ConfigPath = path })
	c := dial(t, ts)
	// 70 sessions, past the default of 64.
	var first string
	for i := 0; i < 70; i++ {
		cr := c.createDetached(fmt.Sprint("s", i), nil)
		if i == 0 {
			first = cr.SessionID
		}
	}
	if err := c.callAny("session.create", map[string]any{"label": "over"}); err == nil ||
		err.Message != "server already has its maximum of 70 sessions; destroy one before creating another" {
		t.Fatalf("71st session: %v", err)
	}
	c.attach(first)
	c.call("session.destroy", map[string]any{"session_id": first}, nil)
	// Two windows, one pane each.
	cr := c.createSession("w", cmdBlock("sleep", "60"))
	if err := c.callAny("session.new_split", map[string]any{"session_id": cr.SessionID,
		"anchor_id": cr.InitialWindows[0].BlockIDs[0], "direction": "horizontal", "side": "after",
		"layout": cmdBlock("sleep", "60")}); err == nil || !strings.Contains(err.Message, "more than its maximum of 1;") {
		t.Errorf("second pane: %v", err)
	}
	c.call("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": cmdBlock("sleep", "60")}, nil)
	if err := c.callAny("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": cmdBlock("sleep", "60")}); err == nil ||
		!strings.Contains(err.Message, "maximum of 2 windows") {
		t.Errorf("third window: %v", err)
	}
}

// TestEngineFromConfig checks that terminal.engine picks the engine of new
// panes.
//
// covers: CFG-SET-005
func TestEngineFromConfig(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(path, []byte(`rex.set("terminal.engine", "cvt")`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, func(c *Config) { c.ConfigPath = path })
	c := dial(t, ts)
	cr := c.createSession("e", cmdBlock("sleep", "60"))
	ts.srv.mu.Lock()
	_, b, _, perr := ts.srv.lookupBlock(blockReq{SessionID: cr.SessionID, BlockID: cr.InitialWindows[0].BlockIDs[0]})
	ts.srv.mu.Unlock()
	if perr != nil || b.term == nil {
		t.Fatal("no terminal for the block")
	}
	if got := vt.EngineOf(b.term.vt); got != "cvt" {
		t.Errorf("engine %q, want cvt", got)
	}
}

// TestEngineListsAgree checks that internal/lua, which may not import
// internal/vt, knows the same engines (CFG-SET-005).
func TestEngineListsAgree(t *testing.T) {
	if fmt.Sprint(nlua.KnownEngines) != fmt.Sprint(vt.KnownEngines) {
		t.Errorf("lua knows %v, vt %v", nlua.KnownEngines, vt.KnownEngines)
	}
}

// covers: TERM-WRITE-001
func TestWriteReportsBytes(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("w", cmdBlock("sleep", "60"))
	c.attach(cr.SessionID)
	var res map[string]any
	c.call("block.method", map[string]any{"session_id": cr.SessionID, "block_id": cr.InitialWindows[0].BlockIDs[0],
		"method": "write", "args": map[string]any{"data": "echo hi"}}, &res)
	if len(res) != 1 || res["bytes_written"] != float64(7) {
		t.Errorf("write returned %v, want {\"bytes_written\":7}", res)
	}
}
