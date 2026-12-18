// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type viewResp struct {
	Revision       int64  `json:"revision"`
	SessionID      string `json:"session_id"`
	Label          string `json:"label"`
	ActiveWindowID string `json:"active_window_id"`
	Windows        []struct {
		WindowID       string `json:"window_id"`
		Label          string `json:"label"`
		FocusedBlockID string `json:"focused_block_id"`
		Layers         []struct {
			Kind   string     `json:"kind"`
			Bounds [4]float64 `json:"bounds"`
			Layout LayoutNode `json:"layout"`
			Blocks []struct {
				BlockID     string `json:"block_id"`
				Label       string `json:"label"`
				CreatorName string `json:"creator_name"`
				Flavor      string `json:"flavor"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type resolveOut struct {
	Results []struct {
		Query  string         `json:"query"`
		Status string         `json:"status"`
		Target map[string]any `json:"target"`
	} `json:"results"`
}

const sleeper = "sleep 30"

// covers: TREE-ID-001, TREE-LABEL-001, TREE-REV-001, TREE-RECT-001, TREE-M-CREATE-001, TREE-M-LIST-001, TREE-M-ATTACH-001, TREE-M-VIEW-001, TREE-M-NEWWIN-001, TREE-M-SPLIT-001, TREE-M-RESOLVE-001, TREE-M-RESOLVE-002, TREE-M-CLOSE-001, TREE-OWNER-001, TREE-OWNER-002, TREE-M-BLOCKS-001, TERM-CLOSE-001, PROTO-EVT-003
func TestSessionTreeLifecycle(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	watcher := dial(t, ts) // a second client that sees every event

	// session.create
	cr := c.createDetached("tree", cmdBlock("/bin/sh", "-c", sleeper))
	if !proto.IsID(cr.SessionID, "session") || len(cr.InitialWindows) != 1 {
		t.Fatalf("create = %+v", cr)
	}
	sid := cr.SessionID
	w1 := cr.InitialWindows[0].WindowID
	b1 := cr.InitialWindows[0].BlockIDs[0]
	if !proto.IsID(w1, "window") || !proto.IsID(b1, "block") || cr.InitialWindows[0].Revision != 1 {
		t.Errorf("initial window = %+v", cr.InitialWindows[0])
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	c.call("session.list", nil, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].SessionID != sid || list.Sessions[0].Label != "tree" {
		t.Errorf("list = %+v", list)
	}

	// session.attach (the watcher first, so it sees c's client_connected).
	var att struct {
		ClientID string   `json:"client_id"`
		View     viewResp `json:"view"`
	}
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)
	watcher.until(2*time.Second, isType("client_connected"))
	c.call("session.attach", map[string]any{"session_id": sid}, &att)
	if att.ClientID != c.Welcome.Client.ID {
		t.Errorf("attach client_id = %q, want %q", att.ClientID, c.Welcome.Client.ID)
	}
	ev := watcher.until(2*time.Second, isType("client_connected"))
	if cc := ev[len(ev)-1]; cc.field("client_id") != c.Welcome.Client.ID || cc.field("connected_at") == "" {
		t.Errorf("client_connected = %s", cc.Raw)
	}
	v := att.View
	if v.SessionID != sid || v.Revision != 1 || v.ActiveWindowID != w1 || len(v.Windows) != 1 {
		t.Fatalf("view = %+v", v)
	}
	if want := "Window " + w1[len(w1)-8:]; v.Windows[0].Label != want {
		t.Errorf("window label = %q, want %q", v.Windows[0].Label, want)
	}
	l0 := v.Windows[0].Layers[0]
	if l0.Kind != "tiled" || l0.Bounds != [4]float64{0, 0, 1, 1} || l0.Layout.BlockID != b1 {
		t.Errorf("layer = %+v", l0)
	}
	if bl := l0.Blocks[0]; bl.Label != "shell" || bl.CreatorName != TerminalCreator || bl.Flavor != TerminalShellFlavor {
		t.Errorf("block = %+v", bl)
	}

	// session.new_window with a labelled block.
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
		Revision int64    `json:"revision"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "window_label": "second",
		"layout": &layout{Block: &blockSpec{Label: "web", Options: map[string]any{"command": []string{"/bin/sh", "-c", sleeper}}}}}, &nw)
	if nw.Revision != 2 || len(nw.BlockIDs) != 1 {
		t.Errorf("new_window = %+v", nw)
	}
	w2, b2 := nw.WindowID, nw.BlockIDs[0]
	evs := c.until(3*time.Second, func(e event) bool { return e.Type == "session_view_changed" })
	want := []string{"block_created", "block_owner_changed", "block_event:process_changed", "window_created", "active_window_changed", "session_view_changed"}
	if !subsequence(types(evs), want) {
		t.Errorf("new_window events = %v, want %v", types(evs), want)
	}
	if last := evs[len(evs)-1]; last.field("revision") != "2" {
		t.Errorf("session_view_changed = %s", last.Raw)
	}
	for _, e := range evs {
		if e.Type == "window_created" && (e.field("window_id") != w2 || e.field("label") != "second") {
			t.Errorf("window_created = %s", e.Raw)
		}
	}

	// session.new_split: new block after the anchor, ratio 0.3.
	var ns struct {
		AnchorID string   `json:"anchor_id"`
		BlockIDs []string `json:"block_ids"`
		SplitIDs []string `json:"split_ids"`
		Revision int64    `json:"revision"`
	}
	c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": b2, "direction": "horizontal",
		"side": "after", "ratio": 0.3, "layout": cmdBlock("/bin/sh", "-c", sleeper)}, &ns)
	if ns.AnchorID != b2 || len(ns.BlockIDs) != 1 || len(ns.SplitIDs) != 1 || !proto.IsID(ns.SplitIDs[0], "split") || ns.Revision != 3 {
		t.Errorf("new_split = %+v", ns)
	}
	b3 := ns.BlockIDs[0]
	c.call("session.view", map[string]any{"session_id": sid}, &v)
	if v.Revision != 3 || len(v.Windows) != 2 || v.ActiveWindowID != w2 {
		t.Fatalf("view after split = %+v", v)
	}
	lay := v.Windows[1].Layers[0].Layout
	if lay.Split == nil || lay.Split.SplitID != ns.SplitIDs[0] || lay.Split.Direction != "horizontal" || lay.Split.Ratio != 0.3 ||
		lay.Split.Before.BlockID != b2 || lay.Split.After.BlockID != b3 {
		t.Fatalf("layout = %+v", lay)
	}
	if lay.Split.Before.Rect != (rect{0, 0, 0.3, 1}) || lay.Split.After.Rect != (rect{0.3, 0, 1 * (1 - 0.3), 1}) {
		t.Errorf("rects = %v %v", lay.Split.Before.Rect, lay.Split.After.Rect)
	}

	// list_blocks places every block.
	var lb struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &lb)
	if len(lb.Blocks) != 3 {
		t.Fatalf("list_blocks = %+v", lb)
	}
	for _, b := range lb.Blocks {
		if b.Placement != "placed" || b.WindowID == "" {
			t.Errorf("block not placed: %+v", b)
		}
	}

	// target.resolve
	var res resolveOut
	c.call("target.resolve", map[string]any{"kinds": []string{"window"}, "queries": []string{"second", "SECOND", "1", w2[len(w2)-8:], w1, "nothing-here"}}, &res)
	wantRes := []struct{ status, id string }{{"resolved", w2}, {"resolved", w2}, {"resolved", w1}, {"resolved", w2}, {"resolved", w1}, {"not_found", ""}}
	for i, r := range res.Results {
		if r.Status != wantRes[i].status || (wantRes[i].id != "" && r.Target["window_id"] != wantRes[i].id) {
			t.Errorf("resolve %q = %s %v, want %s %s", r.Query, r.Status, r.Target, wantRes[i].status, wantRes[i].id)
		}
	}
	if o := res.Results[2].Target["ordinal"]; o != float64(1) {
		t.Errorf("ordinal = %v", o)
	}
	c.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{"web", "shell", "2", b3, ""}, "scope": map[string]any{"session": sid}}, &res)
	if r := res.Results[0]; r.Status != "resolved" || r.Target["block_id"] != b2 || r.Target["where"] != "window 2" || r.Target["window_id"] != w2 {
		t.Errorf("resolve web = %+v", r)
	}
	if r := res.Results[1]; r.Status != "ambiguous" {
		t.Errorf("resolve shell = %+v, want ambiguous", r)
	}
	if r := res.Results[2]; r.Status != "not_found" {
		t.Errorf("resolve block 2 = %+v, want not_found (ordinals never name blocks)", r)
	}
	if r := res.Results[3]; r.Status != "resolved" || r.Target["block_id"] != b3 {
		t.Errorf("resolve full ID = %+v", r)
	}
	if r := res.Results[4]; r.Status != "resolved" || r.Target["block_id"] != b2 {
		t.Errorf("resolve default = %+v, want the focused block of the active window", r)
	}

	// close_window w2 ends its two programs before replying.
	p2 := c.childPID(sid, b2, "")
	p3 := c.childPID(sid, b3, "")
	drain(watcher)
	var cw struct {
		WindowID string `json:"window_id"`
		Revision int64  `json:"revision"`
	}
	c.call("session.close_window", map[string]any{"session_id": sid, "window_id": w2}, &cw)
	if cw.WindowID != "" || cw.Revision != 4 {
		t.Errorf("close_window = %+v", cw)
	}
	if processExists(p2) || processExists(p3) {
		t.Errorf("close_window replied before its programs ended")
	}
	evs = watcher.until(3*time.Second, func(e event) bool { return e.Type == "block_closed" && e.field("block_id") == b3 })
	got := types(evs)
	if !subsequence(got, []string{"window_closed", "active_window_changed", "session_view_changed", "block_closed", "block_closed"}) {
		t.Errorf("close_window events = %v", got)
	}
	c.call("session.view", map[string]any{"session_id": sid}, &v)
	if len(v.Windows) != 1 || v.ActiveWindowID != w1 {
		t.Errorf("view after close_window = %+v", v)
	}

	// Owner release: c owned no block in w1 (created before attach), so
	// disconnecting c only emits client_disconnected.
	c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": b1, "direction": "vertical",
		"side": "before", "layout": cmdBlock("/bin/sh", "-c", sleeper)}, &ns)
	b4 := ns.BlockIDs[0]
	drain(watcher)
	c.Close()
	evs = watcher.until(3*time.Second, isType("client_disconnected"))
	evs = slices.DeleteFunc(evs, func(e event) bool { return e.Type == "block_event" })
	got = types(evs)
	if !slices.Equal(got, []string{"block_owner_changed", "session_view_changed", "client_disconnected"}) {
		t.Errorf("disconnect events = %v", got)
	}
	if evs[0].field("block_id") != b4 || evs[0].field("reason") != "disconnect" || evs[0].field("previous") != c.Welcome.Client.ID {
		t.Errorf("block_owner_changed = %s", evs[0].Raw)
	}

	// session.destroy from the watcher: blocks closed in reverse order.
	p1 := watcher.childPID(sid, b1, "")
	p4 := watcher.childPID(sid, b4, "")
	var out map[string]any
	watcher.call("session.destroy", map[string]any{"session_id": sid}, &out)
	if len(out) != 0 {
		t.Errorf("destroy reply = %v", out)
	}
	if processExists(p1) || processExists(p4) {
		t.Errorf("destroy replied before its programs ended")
	}
	evs = watcher.until(3*time.Second, isType("session_destroyed"))
	if evs[len(evs)-1].SessionID != sid {
		t.Errorf("session_destroyed = %s", evs[len(evs)-1].Raw)
	}
	watcher.call("session.list", nil, &list)
	if len(list.Sessions) != 0 {
		t.Errorf("sessions after destroy = %+v", list.Sessions)
	}
	if pe := watcher.callErr("session.view", map[string]any{"session_id": sid}); pe.Code != "session_not_found" || pe.Status != 404 {
		t.Errorf("view of destroyed session = %+v", pe)
	}
}

// covers: TREE-M-CLOSE-001, TERM-EXIT-001
func TestDestroyEventsToOtherClient(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	b := dial(t, ts)
	cr := a.createSession("d", &layout{Split: &splitSpec{Direction: "vertical",
		Before: cmdBlock("/bin/sh", "-c", sleeper), After: cmdBlock("/bin/sh", "-c", sleeper)}})
	ids := cr.InitialWindows[0].BlockIDs
	if len(ids) != 2 {
		t.Fatalf("create = %+v", cr)
	}
	a.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	b.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	b.until(2*time.Second, func(e event) bool {
		return e.Type == "client_connected" && e.field("client_id") == b.Welcome.Client.ID
	})
	a.call("session.destroy", map[string]any{"session_id": cr.SessionID}, nil)
	evs := b.until(3*time.Second, isType("session_destroyed"))
	var closed []string
	for _, e := range evs {
		if e.Type == "block_closed" {
			closed = append(closed, e.field("block_id"))
		}
	}
	if !slices.Equal(closed, []string{ids[1], ids[0]}) {
		t.Errorf("block_closed order = %v, want reverse creation %v", closed, []string{ids[1], ids[0]})
	}
	got := types(evs)
	i := slices.Index(got, "session_view_changed")
	j := slices.Index(got, "block_closed")
	if i < 0 || j < 0 || i > j {
		t.Errorf("destroy events = %v, want session_view_changed before block_closed", got)
	}
	if !slices.Contains(got, "client_disconnected") {
		t.Errorf("destroy events = %v, want client_disconnected for the destroying client", got)
	}
}

// The destroying client sees the same sequence, ending in session_destroyed
// (observed on the reference: kill prints nothing but receives them).
//
// covers: TREE-M-CLOSE-001
func TestDestroyEventsToDestroyer(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	cr := a.createSession("d", cmdBlock("/bin/sh", "-c", sleeper))
	a.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	a.call("session.destroy", map[string]any{"session_id": cr.SessionID}, nil)
	got := types(a.until(3*time.Second, isType("session_destroyed")))
	if !subsequence(got, []string{"client_disconnected", "session_view_changed", "block_closed", "session_destroyed"}) {
		t.Errorf("destroyer events = %v", got)
	}
}

// covers: TERM-EXIT-001, TREE-M-CLOSE-001
func TestChildExitClosesBlock(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("exit", cmdBlock("/bin/sh", "-c", sleeper))
	sid := cr.SessionID
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	var nw struct {
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "layout": cmdBlock("/bin/sh", "-c", "read x; exit 3")}, &nw)
	bid := nw.BlockIDs[0]
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write", "args": map[string]any{"data": "go\r"}}, nil)
	evs := c.until(5*time.Second, func(e event) bool { return e.Type == "block_closed" && e.field("block_id") == bid })
	var exited *event
	for i := range evs {
		if evs[i].Name == "child_exited" && evs[i].BlockID == bid {
			exited = &evs[i]
		}
	}
	if exited == nil {
		t.Fatalf("no child_exited before block_closed: %v", types(evs))
	}
	var be struct {
		Payload ExitInfo `json:"payload"`
	}
	_ = json.Unmarshal(exited.Payload, &be)
	if be.Payload.ExitCode != 3 || be.Payload.Error != "exit status 3" {
		t.Errorf("child_exited = %+v", be.Payload)
	}
	var lb struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &lb)
	if len(lb.Blocks) != 1 {
		t.Errorf("blocks after exit = %+v", lb.Blocks)
	}
}

// covers: SRV-API-001, PROTO-REQ-004
func TestNotSupportedAndUnknownFields(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	// session.create ignores unknown fields.
	var cr createResp
	c.call("session.create", map[string]any{"bogus": 1, "label": "u"}, &cr)
	if cr.SessionID == "" {
		t.Errorf("create with unknown field = %+v", cr)
	}
	// A missing method reads its session_id (TREE-ID-002) and its required
	// fields (TREE-M-REQUIRED-001) first, so it is given all of them.
	c.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	for m := range knownMethods {
		if _, ok := methods[m]; ok {
			continue
		}
		args := map[string]any{"session_id": cr.SessionID}
		for _, f := range requiredFields[m] {
			args[f] = nil
		}
		pe := c.callErr(m, args)
		if pe.Code != "not_supported" || pe.Status != 501 {
			t.Errorf("%s = %+v, want not_supported/501", m, pe)
		}
		break // one is enough to pin the behaviour
	}
}

// drain discards the events already queued on c.
func drain(c *evConn) {
	for {
		select {
		case <-c.Events():
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}
