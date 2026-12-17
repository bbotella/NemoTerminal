// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// A session stays when its last window goes, and behaves as observed on the
// reference while it has none.
//
// covers: TREE-EMPTY-001, TREE-M-CLOSE-001
func TestSessionOutlivesWindows(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("e", cmdBlock("/bin/sh", "-c", sleeper))
	sid := cr.SessionID
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	drain(c)
	c.call("session.close_window", map[string]any{"session_id": sid, "window_id": cr.InitialWindows[0].WindowID}, nil)
	evs := c.until(3*time.Second, isType("block_closed"))
	got := types(slices.DeleteFunc(evs, func(e event) bool { return e.Type == "block_event" }))
	if want := []string{"window_closed", "active_window_changed", "session_view_changed", "block_closed"}; !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	for _, e := range evs {
		if e.Type == "active_window_changed" && strings.Contains(string(e.Raw), "window_id") {
			t.Errorf("active_window_changed = %s, want an empty payload", e.Raw)
		}
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	c.call("session.list", nil, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].SessionID != sid {
		t.Fatalf("sessions = %+v, want the emptied one", list.Sessions)
	}
	var view map[string]any
	c.call("session.view", map[string]any{"session_id": sid}, &view)
	if _, ok := view["windows"]; ok {
		t.Errorf("view = %v, want no windows key", view)
	}
	if _, ok := view["active_window_id"]; ok {
		t.Errorf("view = %v, want no active_window_id", view)
	}
	var res struct {
		Results []wireResolve `json:"results"`
	}
	c.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{""}, "scope": map[string]string{"session": sid}}, &res)
	if r := res.Results[0]; r.Status != "not_found" || r.Reason != "session has no windows" {
		t.Errorf("default block = %+v", r)
	}
	for _, m := range []string{"session.focus_next_window", "session.focus_previous_window", "session.focus_next_pane",
		"session.focus_previous_pane", "session.focus_direction", "session.zoom_block", "session.close_window"} {
		pe := c.callErr(m, map[string]any{"session_id": sid, "direction": "left"})
		if pe == nil || pe.Code != "conflict" || pe.Status != 409 || pe.Message != "session has no windows" {
			t.Errorf("%s = %+v, want conflict", m, pe)
		}
	}
	// A new window works, and a program exiting empties the session again.
	var nw struct {
		WindowID string `json:"window_id"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "focus": false, "layout": cmdBlock("/bin/sh", "-c", "exit 0")}, &nw)
	c.until(5*time.Second, isType("block_closed"))
	c.call("session.list", nil, &list)
	if len(list.Sessions) != 1 {
		t.Errorf("sessions after the program exited = %+v", list.Sessions)
	}
	// A session created without windows has no initial_windows.
	var raw map[string]any
	c.call("session.create", map[string]any{"label": "bare"}, &raw)
	if _, ok := raw["initial_windows"]; ok || raw["session_id"] == nil {
		t.Errorf("create without windows = %v", raw)
	}
}

// covers: TREE-M-RESOLVE-005
func TestResolveCandidates(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	var res struct {
		Results []wireResolve `json:"results"`
	}
	resolve := func(req map[string]any) wireResolve {
		t.Helper()
		res.Results = nil
		c.call("target.resolve", req, &res)
		return res.Results[0]
	}
	if r := resolve(map[string]any{"kinds": []string{"block"}, "queries": []string{""}}); r.Status != "not_found" || r.Reason == "" {
		t.Errorf("no sessions = %+v", r)
	}
	a := c.createSession("dup", cmdBlock("/bin/sh", "-c", sleeper))
	// One session: where does not name it.
	r := resolve(map[string]any{"kinds": []string{"block", "window"}, "queries": []string{"shell"}})
	if r.Status != "resolved" || r.Target["where"] != "window 1" {
		t.Errorf("one session = %+v", r)
	}
	c.createSession("dup", cmdBlock("/bin/sh", "-c", sleeper))
	c.createSession("other", cmdBlock("/bin/sh", "-c", sleeper))
	r = resolve(map[string]any{"kinds": []string{"block"}, "queries": []string{""}})
	if r.Status != "ambiguous" || !strings.Contains(r.Reason, "-s") || len(r.Candidates) != 3 || r.Candidates[0]["kind"] != "session" {
		t.Errorf("default with three sessions = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"session"}, "queries": []string{""}})
	if r.Status != "ambiguous" || strings.Contains(r.Reason, "-s") || len(r.Candidates) != 3 {
		t.Errorf("default session = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"session"}, "queries": []string{"dup"}})
	if r.Status != "ambiguous" || r.Reason != "" || len(r.Candidates) != 2 {
		t.Errorf("label dup = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"block"}, "queries": []string{"shell"}})
	if r.Status != "ambiguous" || len(r.Candidates) != 3 || r.Candidates[0]["where"] != "window 1 of dup" || r.Candidates[2]["where"] != "window 1 of other" {
		t.Errorf("block shell = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"window"}, "queries": []string{"1"}})
	if r.Status != "ambiguous" || len(r.Candidates) != 3 || r.Candidates[0]["where"] != "in dup" {
		t.Errorf("window 1 = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"window"}, "queries": []string{"1"}, "scope": map[string]string{"session": a.SessionID}})
	if r.Status != "resolved" || r.Target["where"] != nil {
		t.Errorf("scoped window = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"block"}, "queries": []string{"shell"}, "scope": map[string]string{"session": "dup"}})
	if r.Status != "ambiguous" || r.Reason != `session scope: session "dup" is ambiguous` || len(r.Candidates) != 2 {
		t.Errorf("ambiguous scope = %+v", r)
	}
	r = resolve(map[string]any{"kinds": []string{"block"}, "queries": []string{"x"}, "scope": map[string]string{"window": "1"}})
	if r.Status != "ambiguous" || len(r.Candidates) != 3 || r.Candidates[0]["kind"] != "window" {
		t.Errorf("ambiguous window scope = %+v", r)
	}
}

// wireResolve is a target.resolve result as a client reads it.
type wireResolve struct {
	Status     string           `json:"status"`
	Reason     string           `json:"reason"`
	Target     map[string]any   `json:"target"`
	Candidates []map[string]any `json:"candidates"`
}

func newBlock(c *evConn, sid, label string, opts map[string]any) string {
	c.t.Helper()
	var out struct {
		BlockID  string `json:"block_id"`
		Revision int64  `json:"revision"`
	}
	req := map[string]any{"session_id": sid, "flavor": TerminalShellFlavor, "label": label}
	if opts != nil {
		req["options"] = opts
	}
	c.call("session.new_block", req, &out)
	return out.BlockID
}

// covers: TREE-DETACHED-001, TREE-DETACHED-002
func TestDetachedBlocks(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("d", cmdBlock("/bin/sh", "-c", sleeper))
	sid := cr.SessionID
	placed := cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	drain(c)
	if pe := c.callErr("session.new_block", map[string]any{"session_id": sid}); pe == nil || pe.Code != "bad_request" {
		t.Errorf("no flavor = %+v", pe)
	}
	if pe := c.callErr("session.new_block", map[string]any{"session_id": sid, "flavor": "com.superlogical.fs"}); pe == nil || pe.Code != "not_found" ||
		pe.Message != `block flavor not found: "com.superlogical.fs"` {
		t.Errorf("unknown flavor = %+v", pe)
	}
	var out struct {
		BlockID  string `json:"block_id"`
		Revision int64  `json:"revision"`
	}
	c.call("session.new_block", map[string]any{"session_id": sid, "flavor": TerminalShellFlavor, "label": "det",
		"options": map[string]any{"command": []string{"/bin/sh", "-c", "echo hello; read x; exit 4"}}}, &out)
	det := out.BlockID
	if out.Revision != 1 {
		t.Errorf("new_block revision = %d, want the current 1", out.Revision)
	}
	evs := c.until(3*time.Second, func(e event) bool { return e.Name == "process_changed" && e.BlockID == det })
	if got := types(evs); slices.Contains(got, "session_view_changed") || !subsequence(got, []string{"block_created", "block_owner_changed", "block_event:process_changed"}) {
		t.Errorf("new_block events = %v", got)
	}
	var lb struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &lb)
	if len(lb.Blocks) != 2 || lb.Blocks[1].BlockID != det || lb.Blocks[1].Placement != "detached" || lb.Blocks[1].WindowID != "" {
		t.Errorf("list_blocks = %+v", lb.Blocks)
	}
	var res struct {
		Results []wireResolve `json:"results"`
	}
	c.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{"det", ""}}, &res)
	if r := res.Results[0]; r.Status != "resolved" || r.Target["where"] != "detached" || r.Target["window_id"] != nil {
		t.Errorf("resolve det = %+v", r)
	}
	if r := res.Results[1]; r.Status != "resolved" || r.Target["block_id"] != placed {
		t.Errorf("default block = %+v, want the placed one", r)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(c.capture(sid, det), "hello") {
		if time.Now().After(deadline) {
			t.Fatalf("detached block output = %q", c.capture(sid, det))
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, m := range []struct {
		method string
		req    map[string]any
	}{
		{"session.focus_block", map[string]any{"block_id": det}},
		{"session.zoom_block", map[string]any{"block_id": det}},
		{"session.swap_blocks", map[string]any{"block_id": det, "other_block_id": placed}},
		{"session.move_block", map[string]any{"block_id": placed, "anchor_block_id": det}},
	} {
		m.req["session_id"] = sid
		if pe := c.callErr(m.method, m.req); pe == nil || pe.Code != "not_found" || !strings.Contains(pe.Message, "not found in any window") {
			t.Errorf("%s = %+v", m.method, pe)
		}
	}
	var rev struct {
		Revision int64 `json:"revision"`
	}
	c.call("session.set_block_label", map[string]any{"session_id": sid, "block_id": det, "label": "det2"}, &rev)
	if rev.Revision != 1 {
		t.Errorf("rename revision = %d, want 1", rev.Revision)
	}
	// Exit closes it without a view change.
	drain(c)
	c.call("block.method", map[string]any{"session_id": sid, "block_id": det, "method": "write", "args": map[string]any{"data": "x\r"}}, nil)
	evs = c.until(5*time.Second, func(e event) bool { return e.Type == "block_closed" && e.field("block_id") == det })
	if got := types(evs); slices.Contains(got, "session_view_changed") {
		t.Errorf("exit events = %v", got)
	}
	// A second one is moved into the window.
	det = newBlock(c, sid, "mv", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	var mv struct {
		Created  string `json:"created_split_id"`
		Revision int64  `json:"revision"`
	}
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": det, "anchor_block_id": placed}, &mv)
	if mv.Created == "" || mv.Revision != 2 {
		t.Errorf("move = %+v", mv)
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &lb)
	if len(lb.Blocks) != 2 || lb.Blocks[1].Placement != "placed" {
		t.Errorf("after move = %+v", lb.Blocks)
	}
	// Closing a detached block keeps the revision; destroy ends the rest.
	det = newBlock(c, sid, "cl", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	var cl struct {
		Revision int64 `json:"revision"`
	}
	c.call("block.close", map[string]any{"session_id": sid, "block_id": det}, &cl)
	if cl.Revision != 2 {
		t.Errorf("close revision = %d, want 2", cl.Revision)
	}
	det = newBlock(c, sid, "last", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	pid := c.childPID(sid, det, "")
	c.call("session.destroy", map[string]any{"session_id": sid}, nil)
	waitGone(t, pid, 3*time.Second)
}

// Releasing a detached block on disconnect changes no view.
//
// covers: TREE-DETACHED-002
func TestDetachedOwnerRelease(t *testing.T) {
	ts := startServer(t, nil)
	w := dial(t, ts)
	c := dial(t, ts)
	cr := c.createSession("o", cmdBlock("/bin/sh", "-c", sleeper))
	sid := cr.SessionID
	w.call("session.attach", map[string]any{"session_id": sid}, nil)
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	newBlock(c, sid, "own", map[string]any{"command": []string{"/bin/sh", "-c", sleeper}})
	drain(w)
	c.Close()
	evs := w.until(3*time.Second, isType("client_disconnected"))
	got := types(slices.DeleteFunc(evs, func(e event) bool { return e.Type == "block_event" }))
	if !slices.Equal(got, []string{"block_owner_changed", "client_disconnected"}) {
		t.Errorf("disconnect events = %v", got)
	}
}

// covers: PERSIST-RESTORE-004, PERSIST-RESTORE-005, TREE-DETACHED-003
func TestRestoreEmptyAndDetached(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("keep", cmdBlock("/bin/sh"))
	det := newBlock(c, cr.SessionID, "det", nil)
	// The label rex.exec.session uses means nothing by itself: restored.
	named := newBlock(c, cr.SessionID, "exec.session", nil)
	// A marked block is not restored, whatever it is renamed to.
	eph := newBlock(c, cr.SessionID, "exec.session", map[string]any{"ephemeral": true})
	c.call("session.set_block_label", map[string]any{"session_id": cr.SessionID, "block_id": eph, "label": "renamed"}, nil)
	newBlock(c, cr.SessionID, "tmp", map[string]any{"ephemeral": true, "command": []string{"/bin/sh"}})
	c.call("session.close_window", map[string]any{"session_id": cr.SessionID, "window_id": cr.InitialWindows[0].WindowID}, nil)
	var bare createResp
	c.call("session.create", map[string]any{"label": "bare"}, &bare)
	time.Sleep(2 * saveDelay)
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	c2.call("session.list", nil, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].Label != "keep" || list.Sessions[1].SessionID != bare.SessionID {
		t.Fatalf("restored sessions = %+v", list.Sessions)
	}
	var lb json.RawMessage
	c2.attach(cr.SessionID)
	c2.call("session.list_blocks", map[string]any{"session_id": cr.SessionID}, &lb)
	var blocks struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	_ = json.Unmarshal(lb, &blocks)
	if len(blocks.Blocks) != 2 || blocks.Blocks[0].BlockID != det || blocks.Blocks[0].Placement != "detached" || blocks.Blocks[0].Label != "det" ||
		blocks.Blocks[1].BlockID != named || blocks.Blocks[1].Label != "exec.session" {
		t.Errorf("restored blocks = %s", lb)
	}
	var view map[string]any
	c2.call("session.view", map[string]any{"session_id": cr.SessionID}, &view)
	if _, ok := view["active_window_id"]; ok {
		t.Errorf("restored view = %v", view)
	}
}

// covers: SRV-API-003
func TestMethodDescriptions(t *testing.T) {
	var help struct {
		Methods []json.RawMessage `json:"methods"`
		Types   []struct {
			Methods []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"methods"`
		} `json:"block_types"`
	}
	if err := json.Unmarshal(helpJSON(), &help); err != nil {
		t.Fatal(err)
	}
	for _, raw := range help.Methods {
		var m struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(raw, &m)
		if m.Description == "" {
			t.Errorf("method %s has no description", m.Name)
		}
		if !strings.HasPrefix(string(raw), `{"name":`+strconvQuote(m.Name)+`,"description":`) {
			t.Errorf("method %s: description does not follow name: %.80s", m.Name, raw)
		}
	}
	for _, bt := range help.Types {
		for _, m := range bt.Methods {
			if m.Description == "" {
				t.Errorf("block method %s has no description", m.Name)
			}
		}
	}
	for n := range methodDescriptions {
		if methods[n] == nil {
			t.Errorf("description for unknown method %s", n)
		}
	}
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }
