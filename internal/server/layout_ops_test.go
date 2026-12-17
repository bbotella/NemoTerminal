// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// ---- pure layout helpers ----------------------------------------------------------

func lf(label string) *Node { return &Node{Block: &Block{ID: "block:" + label, Label: label}} }

func sp(dir string, ratio float64, before, after *Node) *Node {
	n := &Node{SplitID: "split:" + before.firstLabel() + after.firstLabel(), Direction: dir, Ratio: ratio, Before: before, After: after}
	before.parent, after.parent = n, n
	return n
}

func (n *Node) firstLabel() string { return n.leaves(nil)[0].Label }

func hz(r float64, b, a *Node) *Node  { return sp("horizontal", r, b, a) }
func vsp(r float64, b, a *Node) *Node { return sp("vertical", r, b, a) }

// shape prints a tree as H(ratio before, after) / V(...) with block labels.
func shape(n *Node) string {
	if n == nil {
		return "-"
	}
	if n.Block != nil {
		return n.Block.Label
	}
	return fmt.Sprintf("%s(%v %s, %s)", strings.ToUpper(n.Direction[:1]), n.Ratio, shape(n.Before), shape(n.After))
}

// observedLayouts are the layouts on which Rex 1.0.1's directional focus was
// recorded (spec/features/017-layout-ops).
var observedLayouts = map[string]*Node{
	"g": hz(0.5, vsp(0.5, lf("l1"), lf("l2")), lf("r")),
	"h": hz(0.5, vsp(0.3, lf("l1"), lf("l2")), vsp(0.7, lf("r1"), lf("r2"))),
	"k": vsp(0.5, hz(0.3, lf("a"), lf("b")), hz(0.7, lf("c"), lf("d"))),
	"m": hz(0.2, lf("a"), hz(0.5, vsp(0.5, lf("b"), lf("c")), vsp(0.3, lf("d"), hz(0.5, lf("e"), lf("f"))))),
	"n": hz(0.33, vsp(0.6, lf("a"), lf("d")), hz(0.5, vsp(0.8, lf("b"), lf("f")), vsp(0.25, lf("c"), lf("e")))),
}

// observedFocus lists, per layout, the block focused by Rex 1.0.1 after
// focusing FROM and moving in DIR (with or without --wrap).
var observedFocus = map[string][]struct {
	from, dir string
	wrap      bool
	want      string
}{
	"g": {{"l1", "left", false, "l1"}, {"l1", "left", true, "r"}, {"l1", "right", false, "r"}, {"l1", "right", true, "r"}, {"l1", "up", false, "l1"}, {"l1", "up", true, "l2"}, {"l1", "down", false, "l2"}, {"l1", "down", true, "l2"}, {"l2", "left", false, "l2"}, {"l2", "left", true, "r"}, {"l2", "right", false, "r"}, {"l2", "right", true, "r"}, {"l2", "up", false, "l1"}, {"l2", "up", true, "l1"}, {"l2", "down", false, "l2"}, {"l2", "down", true, "l1"}, {"r", "left", false, "l1"}, {"r", "left", true, "l1"}, {"r", "right", false, "r"}, {"r", "right", true, "l1"}, {"r", "up", false, "r"}, {"r", "up", true, "l2"}, {"r", "down", false, "r"}, {"r", "down", true, "l1"}},
	"h": {{"l1", "left", false, "l1"}, {"l1", "left", true, "r1"}, {"l1", "right", false, "r1"}, {"l1", "right", true, "r1"}, {"l1", "up", false, "l1"}, {"l1", "up", true, "r2"}, {"l1", "down", false, "l2"}, {"l1", "down", true, "l2"}, {"l2", "left", false, "l2"}, {"l2", "left", true, "r1"}, {"l2", "right", false, "r1"}, {"l2", "right", true, "r1"}, {"l2", "up", false, "l1"}, {"l2", "up", true, "l1"}, {"l2", "down", false, "l2"}, {"l2", "down", true, "l1"}, {"r1", "left", false, "l1"}, {"r1", "left", true, "l1"}, {"r1", "right", false, "r1"}, {"r1", "right", true, "l1"}, {"r1", "up", false, "r1"}, {"r1", "up", true, "r2"}, {"r1", "down", false, "r2"}, {"r1", "down", true, "r2"}, {"r2", "left", false, "l2"}, {"r2", "left", true, "l2"}, {"r2", "right", false, "r2"}, {"r2", "right", true, "l2"}, {"r2", "up", false, "r1"}, {"r2", "up", true, "r1"}, {"r2", "down", false, "r2"}, {"r2", "down", true, "r1"}},
	"k": {{"a", "left", false, "a"}, {"a", "left", true, "d"}, {"a", "right", false, "b"}, {"a", "right", true, "b"}, {"a", "up", false, "a"}, {"a", "up", true, "c"}, {"a", "down", false, "c"}, {"a", "down", true, "c"}, {"b", "left", false, "a"}, {"b", "left", true, "a"}, {"b", "right", false, "b"}, {"b", "right", true, "a"}, {"b", "up", false, "b"}, {"b", "up", true, "c"}, {"b", "down", false, "c"}, {"b", "down", true, "c"}, {"c", "left", false, "c"}, {"c", "left", true, "d"}, {"c", "right", false, "d"}, {"c", "right", true, "d"}, {"c", "up", false, "a"}, {"c", "up", true, "a"}, {"c", "down", false, "c"}, {"c", "down", true, "a"}, {"d", "left", false, "c"}, {"d", "left", true, "c"}, {"d", "right", false, "d"}, {"d", "right", true, "c"}, {"d", "up", false, "b"}, {"d", "up", true, "b"}, {"d", "down", false, "d"}, {"d", "down", true, "b"}},
	"m": {{"a", "left", false, "a"}, {"a", "left", true, "f"}, {"a", "right", false, "b"}, {"a", "right", true, "b"}, {"a", "up", false, "a"}, {"a", "up", true, "c"}, {"a", "down", false, "a"}, {"a", "down", true, "b"}, {"b", "left", false, "a"}, {"b", "left", true, "a"}, {"b", "right", false, "d"}, {"b", "right", true, "d"}, {"b", "up", false, "b"}, {"b", "up", true, "c"}, {"b", "down", false, "c"}, {"b", "down", true, "c"}, {"c", "left", false, "a"}, {"c", "left", true, "a"}, {"c", "right", false, "e"}, {"c", "right", true, "e"}, {"c", "up", false, "b"}, {"c", "up", true, "b"}, {"c", "down", false, "c"}, {"c", "down", true, "b"}, {"d", "left", false, "b"}, {"d", "left", true, "b"}, {"d", "right", false, "d"}, {"d", "right", true, "b"}, {"d", "up", false, "d"}, {"d", "up", true, "c"}, {"d", "down", false, "e"}, {"d", "down", true, "e"}, {"e", "left", false, "c"}, {"e", "left", true, "c"}, {"e", "right", false, "f"}, {"e", "right", true, "f"}, {"e", "up", false, "d"}, {"e", "up", true, "d"}, {"e", "down", false, "e"}, {"e", "down", true, "d"}, {"f", "left", false, "e"}, {"f", "left", true, "e"}, {"f", "right", false, "f"}, {"f", "right", true, "c"}, {"f", "up", false, "d"}, {"f", "up", true, "d"}, {"f", "down", false, "f"}, {"f", "down", true, "d"}},
	"n": {{"a", "left", false, "a"}, {"a", "left", true, "c"}, {"a", "right", false, "b"}, {"a", "right", true, "b"}, {"a", "up", false, "a"}, {"a", "up", true, "f"}, {"a", "down", false, "d"}, {"a", "down", true, "d"}, {"d", "left", false, "d"}, {"d", "left", true, "e"}, {"d", "right", false, "f"}, {"d", "right", true, "f"}, {"d", "up", false, "a"}, {"d", "up", true, "a"}, {"d", "down", false, "d"}, {"d", "down", true, "a"}, {"b", "left", false, "a"}, {"b", "left", true, "a"}, {"b", "right", false, "c"}, {"b", "right", true, "c"}, {"b", "up", false, "b"}, {"b", "up", true, "f"}, {"b", "down", false, "f"}, {"b", "down", true, "f"}, {"f", "left", false, "d"}, {"f", "left", true, "d"}, {"f", "right", false, "e"}, {"f", "right", true, "e"}, {"f", "up", false, "b"}, {"f", "up", true, "b"}, {"f", "down", false, "f"}, {"f", "down", true, "b"}, {"c", "left", false, "b"}, {"c", "left", true, "b"}, {"c", "right", false, "c"}, {"c", "right", true, "a"}, {"c", "up", false, "c"}, {"c", "up", true, "f"}, {"c", "down", false, "e"}, {"c", "down", true, "e"}, {"e", "left", false, "b"}, {"e", "left", true, "b"}, {"e", "right", false, "e"}, {"e", "right", true, "a"}, {"e", "up", false, "c"}, {"e", "up", true, "c"}, {"e", "down", false, "e"}, {"e", "down", true, "c"}},
}

// covers: LAYOUT-FOCUS-002
func TestPickDirectionMatchesReference(t *testing.T) {
	n := 0
	for name, cases := range observedFocus {
		w := &Window{Root: observedLayouts[name]}
		panes := paneRects(w)
		for _, c := range cases {
			var f rect
			for _, p := range panes {
				if p.id == "block:"+c.from {
					f = p.r
				}
			}
			got := pickDirection(panes, "block:"+c.from, f, c.dir, c.wrap)
			if got == "" {
				got = "block:" + c.from
			}
			if got != "block:"+c.want {
				t.Errorf("%s: from %s %s wrap=%v = %s, want %s", name, c.from, c.dir, c.wrap, got, c.want)
			}
			n++
		}
	}
	if n < 150 {
		t.Fatalf("only %d cases", n)
	}
}

// covers: LAYOUT-FOCUS-003
func TestStepIndex(t *testing.T) {
	for _, c := range []struct {
		i, step, n int
		wrap       bool
		want       int
		ok         bool
	}{
		{0, 1, 3, false, 1, true}, {2, 1, 3, false, 2, false}, {2, 1, 3, true, 0, true},
		{0, -1, 3, false, 0, false}, {0, -1, 3, true, 2, true}, {0, 1, 1, true, 0, false},
	} {
		got, ok := stepIndex(c.i, c.step, c.n, c.wrap)
		if got != c.want || ok != c.ok {
			t.Errorf("stepIndex(%d,%d,%d,%v) = %d,%v want %d,%v", c.i, c.step, c.n, c.wrap, got, ok, c.want, c.ok)
		}
	}
}

// covers: LAYOUT-MOVE-001, LAYOUT-RESIZE-001
func TestTreeSurgery(t *testing.T) {
	w := &Window{Root: hz(0.5, lf("a"), vsp(0.5, lf("b"), lf("c")))}
	removed, repl := detachLeaf(w, "block:c")
	if removed != "split:bc" || repl == nil || shape(w.Root) != "H(0.5 a, b)" {
		t.Fatalf("detach c: removed %q, tree %s", removed, shape(w.Root))
	}
	created := insertBeside(w.Root.find("block:a"), &Block{ID: "block:c", Label: "c"}, "horizontal", "before", 0.3)
	if created == "" || shape(w.Root) != "H(0.5 H(0.3 c, a), b)" {
		t.Fatalf("insert c: %s", shape(w.Root))
	}
	if s := splitBetween(w.Root, "block:c", "block:b"); s != w.Root {
		t.Errorf("split between c and b = %v, want the root", s)
	}
	if s := splitBetween(w.Root, "block:c", "block:a"); s == nil || s.SplitID != created {
		t.Errorf("split between c and a = %v", s)
	}
	if s := splitBetween(w.Root, "block:b", "block:a"); s != nil {
		t.Errorf("b is after a, got split %v", s)
	}
	one := &Window{Root: lf("x")}
	if removed, _ := detachLeaf(one, "block:x"); removed != "" || one.Root != nil {
		t.Errorf("detaching the only block: %q %v", removed, one.Root)
	}
}

// covers: LAYOUT-MOVEWIN-001, LAYOUT-SESSMOVE-001
func TestReorder(t *testing.T) {
	for _, c := range []struct {
		n, i, before int
		want         []int
	}{
		{3, 2, 0, []int{2, 0, 1}}, {3, 0, -1, []int{1, 2, 0}}, {3, 1, 2, []int{0, 1, 2}}, {3, 2, -1, []int{0, 1, 2}},
	} {
		got := reorder(c.n, c.i, c.before)
		if !slices.Equal(got, c.want) {
			t.Errorf("reorder(%d,%d,%d) = %v, want %v", c.n, c.i, c.before, got, c.want)
		}
		if identity(got) != slices.Equal(c.want, []int{0, 1, 2}) {
			t.Errorf("identity(%v) wrong", got)
		}
	}
}

// ---- requests ---------------------------------------------------------------------

type lvWindow struct {
	WindowID string `json:"window_id"`
	Label    string `json:"label"`
	Focused  string `json:"focused_block_id"`
	Zoomed   string `json:"zoomed_block_id"`
	Layers   []struct {
		Layout LayoutNode `json:"layout"`
		Blocks []struct {
			BlockID string `json:"block_id"`
			Label   string `json:"label"`
		} `json:"blocks"`
	} `json:"layers"`
}

type lvView struct {
	Revision int64      `json:"revision"`
	Active   string     `json:"active_window_id"`
	Windows  []lvWindow `json:"windows"`
}

func (c *evConn) lview(sid string) lvView {
	c.t.Helper()
	var v lvView
	c.call("session.view", map[string]any{"session_id": sid}, &v)
	return v
}

// labels maps block IDs to labels across a view.
func (v lvView) labels() map[string]string {
	m := map[string]string{}
	for _, w := range v.Windows {
		for _, b := range w.Layers[0].Blocks {
			m[b.BlockID] = b.Label
		}
	}
	return m
}

// layoutShape prints a window's layout with labels.
func (v lvView) layoutShape(i int) string {
	lab := v.labels()
	var walk func(n LayoutNode) string
	walk = func(n LayoutNode) string {
		if n.Split == nil {
			return lab[n.BlockID]
		}
		return fmt.Sprintf("%s(%v %s, %s)", strings.ToUpper(n.Split.Direction[:1]), n.Split.Ratio, walk(n.Split.Before), walk(n.Split.After))
	}
	return walk(v.Windows[i].Layers[0].Layout)
}

// focus describes the active window and its focused and zoomed blocks.
func (v lvView) focus() string {
	lab := v.labels()
	for _, w := range v.Windows {
		if w.WindowID == v.Active {
			return fmt.Sprintf("%s:%s zoom=%s", w.Label, lab[w.Focused], lab[w.Zoomed])
		}
	}
	return "none"
}

func shBlock(label string) *layout {
	return &layout{Block: &blockSpec{Label: label, Options: map[string]any{"command": []string{"/bin/sh", "-c", sleeper}}}}
}

// layoutFixture creates a session "lay" with window A = a | (b / c) and
// window B = d, attaches c to it, and returns the session ID and block IDs by
// label. B is active.
func layoutFixture(t *testing.T, c *evConn) (string, map[string]string) {
	t.Helper()
	cr := c.createSession("lay", &layout{Split: &splitSpec{Direction: "horizontal",
		Before: shBlock("a"), After: &layout{Split: &splitSpec{Direction: "vertical", Before: shBlock("b"), After: shBlock("c")}}}})
	sid := cr.SessionID
	c.call("session.set_window_label", map[string]any{"session_id": sid, "window_id": cr.InitialWindows[0].WindowID, "label": "A"}, nil)
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	c.call("session.new_window", map[string]any{"session_id": sid, "window_label": "B", "layout": shBlock("d")}, nil)
	ids := map[string]string{}
	for id, l := range c.lview(sid).labels() {
		ids[l] = id
	}
	drain(c)
	return sid, ids
}

func (c *evConn) eventsUntilView() []string {
	c.t.Helper()
	var out []string
	for _, e := range c.until(3*time.Second, isType("session_view_changed")) {
		if e.Type != "block_event" && e.Type != "block_owner_changed" {
			out = append(out, e.Type)
		}
	}
	return out
}

// covers: LAYOUT-MOVE-001
func TestMoveBlockRequests(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)

	// Within a window: one revision, focus and zoom unchanged.
	c.call("session.zoom_block", map[string]any{"session_id": sid, "block_id": id["a"], "zoom": true}, nil)
	drain(c)
	var mv map[string]any
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": id["c"], "anchor_block_id": id["a"],
		"direction": "horizontal", "side": "before", "ratio": 0.3}, &mv)
	if mv["created_split_id"] == nil || mv["removed_split_id"] == nil {
		t.Errorf("move reply = %v", mv)
	}
	v := c.lview(sid)
	if got := v.layoutShape(0); got != "H(0.5 H(0.3 c, a), b)" {
		t.Errorf("layout after move = %s", got)
	}
	if got := v.focus(); got != "A:a zoom=a" {
		t.Errorf("focus after a move within the window = %s", got)
	}

	// The focused block of B, its only block, moves to A: B closes, A
	// becomes active and focuses it, the zoom on a ends.
	c.call("session.focus_window", map[string]any{"session_id": sid, "window_id": v.Windows[1].WindowID}, nil)
	drain(c)
	mv = nil
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": id["d"], "anchor_block_id": id["b"],
		"direction": "vertical", "side": "after"}, &mv)
	if _, ok := mv["removed_split_id"]; ok || mv["created_split_id"] == nil {
		t.Errorf("move reply = %v", mv)
	}
	if got, want := c.eventsUntilView(), []string{"window_closed", "active_window_changed", "session_view_changed"}; !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	v = c.lview(sid)
	if len(v.Windows) != 1 || v.layoutShape(0) != "H(0.5 H(0.3 c, a), V(0.5 b, d))" || v.focus() != "A:d zoom=" {
		t.Errorf("after moving d: %d windows, %s, %s", len(v.Windows), v.layoutShape(0), v.focus())
	}

	for _, bad := range []map[string]any{
		{"block_id": id["a"], "anchor_block_id": id["a"]},
		{"block_id": id["a"]},
		{"block_id": id["a"], "anchor_block_id": id["b"], "ratio": 1},
		{"block_id": id["a"], "anchor_block_id": id["b"], "side": "above"},
	} {
		bad["session_id"] = sid
		if pe := c.callErr("session.move_block", bad); pe.Code != "bad_request" {
			t.Errorf("%v: code %s", bad, pe.Code)
		}
	}
	if pe := c.callErr("session.move_block", map[string]any{"session_id": sid, "block_id": id["a"], "anchor_block_id": "block:01a28392-e7b5-7799-82bf-71a44315306c"}); pe.Code != "not_found" {
		t.Errorf("unknown anchor: %s", pe.Code)
	}
}

// covers: LAYOUT-SWAP-001
func TestSwapBlocksRequests(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	// Same window: focus stays on b although it moved.
	c.call("session.focus_block", map[string]any{"session_id": sid, "block_id": id["b"]}, nil)
	c.call("session.swap_blocks", map[string]any{"session_id": sid, "block_id": id["a"], "other_block_id": id["b"]}, nil)
	v := c.lview(sid)
	if v.layoutShape(0) != "H(0.5 b, V(0.5 a, c))" || v.focus() != "A:b zoom=" {
		t.Errorf("after a<->b: %s %s", v.layoutShape(0), v.focus())
	}
	// Across windows: the active window's focused block b goes to B, and
	// B becomes active with b focused; A focuses d, which took b's place.
	drain(c)
	c.call("session.swap_blocks", map[string]any{"session_id": sid, "block_id": id["b"], "other_block_id": id["d"]}, nil)
	if got, want := c.eventsUntilView(), []string{"active_window_changed", "session_view_changed"}; !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	v = c.lview(sid)
	lab := v.labels()
	if v.focus() != "B:b zoom=" || lab[v.Windows[0].Focused] != "d" {
		t.Errorf("after b<->d: %s, A focuses %s", v.focus(), lab[v.Windows[0].Focused])
	}
	if pe := c.callErr("session.swap_blocks", map[string]any{"session_id": sid, "block_id": id["a"], "other_block_id": id["a"]}); pe.Code != "bad_request" {
		t.Errorf("same block: %s", pe.Code)
	}
}

// covers: LAYOUT-RESIZE-001
func TestResizePaneRequests(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	resize := func(dir, before, after string, ratio any) map[string]any {
		return map[string]any{"session_id": sid, "direction": dir, "before_block_id": id[before], "after_block_id": id[after], "ratio": ratio}
	}
	c.call("session.resize_pane", resize("horizontal", "a", "c", 0.25), nil)
	c.call("session.resize_pane", resize("vertical", "b", "c", 0.75), nil)
	if got := c.lview(sid).layoutShape(0); got != "H(0.25 a, V(0.75 b, c))" {
		t.Errorf("after resizing: %s", got)
	}
	for name, req := range map[string]map[string]any{
		"wrong direction": resize("vertical", "a", "c", 0.5),
		"wrong order":     resize("horizontal", "c", "a", 0.5),
		"ratio":           resize("horizontal", "a", "c", 1),
		"same block":      resize("horizontal", "a", "a", 0.5),
		"two windows":     resize("horizontal", "a", "d", 0.5),
		"missing":         {"session_id": sid, "direction": "horizontal"},
	} {
		if pe := c.callErr("session.resize_pane", req); pe.Code != "bad_request" {
			t.Errorf("%s: code %s (%s)", name, pe.Code, pe.Message)
		}
	}
}

// covers: LAYOUT-FOCUS-001, LAYOUT-FOCUS-002, LAYOUT-FOCUS-003, LAYOUT-ZOOM-001
func TestFocusRequests(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	rev := func(method string, req map[string]any) int64 {
		t.Helper()
		req["session_id"] = sid
		var out struct {
			Revision int64 `json:"revision"`
		}
		c.call(method, req, &out)
		return out.Revision
	}
	r0 := c.lview(sid).Revision
	// Focusing what already has the focus changes nothing.
	if r := rev("session.focus_block", map[string]any{"block_id": id["d"]}); r != r0 {
		t.Errorf("no-op focus_block: revision %d, want %d", r, r0)
	}
	if r := rev("session.focus_window", map[string]any{"window_id": c.lview(sid).Active}); r != r0 {
		t.Errorf("no-op focus_window: revision %d, want %d", r, r0)
	}
	var fb map[string]any
	c.call("session.focus_block", map[string]any{"session_id": sid, "block_id": id["a"]}, &fb)
	if len(fb) != 1 || fb["revision"] == nil {
		t.Errorf("focus_block reply = %v, want only revision", fb)
	}
	// Zoom on an unfocused block: one revision to focus it, one to zoom.
	r1 := c.lview(sid).Revision
	if r := rev("session.zoom_block", map[string]any{"block_id": id["c"], "zoom": true}); r != r1+2 {
		t.Errorf("zoom on an unfocused block: revision %d, want %d", r, r1+2)
	}
	if r := rev("session.zoom_block", map[string]any{"block_id": id["c"], "zoom": true}); r != r1+2 {
		t.Errorf("zoom again: revision %d, want %d", r, r1+2)
	}
	// Moving the focus ends the zoom.
	if r := rev("session.focus_direction", map[string]any{"direction": "up"}); r != r1+3 {
		t.Errorf("focus up: revision %d", r)
	}
	if got := c.lview(sid).focus(); got != "A:b zoom=" {
		t.Errorf("after up: %s", got)
	}
	// At an edge nothing changes; wrap goes round.
	r2 := c.lview(sid).Revision
	if r := rev("session.focus_direction", map[string]any{"direction": "right"}); r != r2 {
		t.Errorf("right at the edge: revision %d, want %d", r, r2)
	}
	rev("session.focus_direction", map[string]any{"direction": "right", "wrap": true})
	if got := c.lview(sid).focus(); got != "A:a zoom=" {
		t.Errorf("after right --wrap: %s", got)
	}
	rev("session.focus_previous_pane", map[string]any{"wrap": true})
	if got := c.lview(sid).focus(); got != "A:c zoom=" {
		t.Errorf("after previous pane --wrap: %s", got)
	}
	rev("session.focus_next_window", map[string]any{})
	if got := c.lview(sid).focus(); got != "B:d zoom=" {
		t.Errorf("after next window: %s", got)
	}
	r3 := c.lview(sid).Revision
	if r := rev("session.focus_next_window", map[string]any{}); r != r3 {
		t.Errorf("next window at the end: revision %d, want %d", r, r3)
	}
	rev("session.focus_previous_window", map[string]any{})
	if got := c.lview(sid).focus(); got != "A:c zoom=" {
		t.Errorf("after previous window: %s", got)
	}
	if pe := c.callErr("session.focus_direction", map[string]any{"session_id": sid, "direction": "sideways"}); pe.Code != "bad_request" {
		t.Errorf("bad direction: %s", pe.Code)
	}
}

// covers: LAYOUT-HISTORY-001
func TestFocusHistoryReverse(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	for _, l := range []string{"a", "b", "c"} {
		c.call("session.focus_block", map[string]any{"session_id": sid, "block_id": id[l]}, nil)
	}
	type rev struct {
		Reversed bool   `json:"reversed"`
		Cursor   uint64 `json:"cursor"`
		BlockID  string `json:"block_id"`
	}
	back := func(req map[string]any) rev {
		var r rev
		c.call("focus_history.reverse", req, &r)
		return r
	}
	lab := c.lview(sid).labels()
	r1 := back(map[string]any{})
	if !r1.Reversed || lab[r1.BlockID] != "b" || c.lview(sid).focus() != "A:b zoom=" {
		t.Fatalf("first reverse = %+v (%s)", r1, lab[r1.BlockID])
	}
	r2 := back(map[string]any{"cursor": r1.Cursor})
	if lab[r2.BlockID] != "a" || r2.Cursor >= r1.Cursor {
		t.Fatalf("reverse from the cursor = %+v (%s)", r2, lab[r2.BlockID])
	}
	// Without a cursor, reverse goes back to where the last step came from.
	r3 := back(map[string]any{})
	if lab[r3.BlockID] != "b" {
		t.Errorf("toggle = %s", lab[r3.BlockID])
	}
	if r := back(map[string]any{"window_id": "window:none"}); r.Reversed {
		t.Errorf("filtered reverse = %+v", r)
	}
	other := dial(t, ts)
	var r rev
	other.call("focus_history.reverse", map[string]any{}, &r)
	if !r.Reversed {
		t.Errorf("same principal on another connection: %+v", r)
	}
}

// covers: LAYOUT-MOVEWIN-001, LAYOUT-SESSMOVE-001, LAYOUT-TRANSFER-001
func TestWindowAndSessionOrder(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	watcher := dial(t, ts)
	sid, _ := layoutFixture(t, c)
	v := c.lview(sid)
	a, b := v.Windows[0].WindowID, v.Windows[1].WindowID
	var out struct {
		Revision int64 `json:"revision"`
	}
	c.call("session.move_window", map[string]any{"session_id": sid, "window_id": b, "before_window_id": a}, &out)
	if v2 := c.lview(sid); v2.Windows[0].WindowID != b || v2.Active != v.Active || out.Revision != v.Revision+1 {
		t.Errorf("after move_window: first %s active %s rev %d", v2.Windows[0].Label, v2.Active, out.Revision)
	}
	c.call("session.move_window", map[string]any{"session_id": sid, "window_id": a}, &out)
	if out.Revision != v.Revision+1 {
		t.Errorf("no-op move_window bumped the revision to %d", out.Revision)
	}
	if pe := c.callErr("session.move_window", map[string]any{"session_id": sid, "window_id": a, "before_window_id": a}); pe.Code != "bad_request" {
		t.Errorf("before itself: %s", pe.Code)
	}

	// Sessions.
	two := c.createSession("two", shBlock("e")).SessionID
	watcher.call("session.attach_all", map[string]any{"event_scope": "session"}, nil)
	c.call("session.move", map[string]any{"session_id": two, "before_session_id": sid}, nil)
	evs := watcher.until(3*time.Second, isType("session_moved"))
	if e := evs[len(evs)-1]; e.field("session_id") != two || e.field("before_session_id") != sid {
		t.Errorf("session_moved = %s", e.Raw)
	}
	var list struct {
		Sessions []struct {
			ID string `json:"session_id"`
		} `json:"sessions"`
	}
	c.call("session.list", nil, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].ID != two {
		t.Errorf("order after session.move = %+v", list.Sessions)
	}
	if pe := c.callErr("session.move", map[string]any{"session_id": two, "before_session_id": two}); pe.Code != "bad_request" {
		t.Errorf("before itself: %s", pe.Code)
	}

	// Transfer window B (d) to session two, first, focused.
	c.call("session.attach", map[string]any{"session_id": two}, nil)
	drain(c)
	twoFirst := c.lview(two).Windows[0].WindowID
	var tr map[string]int64
	c.call("session.transfer_window", map[string]any{"session_id": sid, "window_id": b, "to_session_id": two,
		"before_window_id": twoFirst, "focus": true}, &tr)
	if tr["revision"] == 0 || tr["to_revision"] == 0 {
		t.Errorf("transfer reply = %v", tr)
	}
	var srcEv, dstEv []string
	for _, e := range c.until(3*time.Second, func(e event) bool { return e.SessionID == two && e.Type == "session_view_changed" }) {
		if e.Type == "block_event" || e.Type == "client_connected" {
			continue
		}
		if e.SessionID == sid {
			srcEv = append(srcEv, e.Type)
		} else {
			dstEv = append(dstEv, e.Type)
		}
	}
	if want := []string{"window_closed", "active_window_changed", "session_view_changed", "block_closed"}; !slices.Equal(srcEv, want) {
		t.Errorf("source events = %v, want %v", srcEv, want)
	}
	if want := []string{"block_created", "block_owner_changed", "window_created", "active_window_changed", "session_view_changed"}; !slices.Equal(dstEv, want) {
		t.Errorf("destination events = %v, want %v", dstEv, want)
	}
	if v := c.lview(two); len(v.Windows) != 2 || v.Windows[0].WindowID != b || v.Active != b {
		t.Errorf("destination after transfer: %+v", v)
	}
	// The block still runs and answers in its new session.
	if p := c.process(two, c.lview(two).Windows[0].Focused); p.Child == nil {
		t.Errorf("moved block has no program")
	}
	// The last window leaves: the source session stays, with no window.
	c.call("session.transfer_window", map[string]any{"session_id": sid, "window_id": a, "to_session_id": two}, nil)
	if v := c.lview(sid); len(v.Windows) != 0 || v.Active != "" {
		t.Errorf("emptied source = %+v", v)
	}
	if pe := c.callErr("session.transfer_window", map[string]any{"session_id": two, "window_id": a, "to_session_id": two}); pe.Code != "bad_request" {
		t.Errorf("same session: %s", pe.Code)
	}
}

// covers: LAYOUT-RESOLVE-001
func TestResolveWindowScopeLayout(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	var out struct {
		Results []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
			Target struct {
				BlockID string `json:"block_id"`
			} `json:"target"`
		} `json:"results"`
	}
	c.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{"", "b", "d"},
		"scope": map[string]string{"session": "lay", "window": "A"}}, &out)
	if r := out.Results; r[0].Target.BlockID != id["a"] || r[1].Target.BlockID != id["b"] || r[2].Status != "not_found" {
		t.Errorf("window scope A = %+v", r)
	}
	c.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{""},
		"scope": map[string]string{"session": sid, "window": "nosuch"}}, &out)
	if r := out.Results[0]; r.Status != "not_found" || r.Reason != `window scope: window "nosuch" not found` {
		t.Errorf("unknown window = %+v", r)
	}
	if pe := c.callErr("target.resolve", map[string]any{"kinds": []string{"window"}, "queries": []string{""},
		"scope": map[string]string{"window": "A"}}); pe.Code != "bad_request" {
		t.Errorf("window kinds with a window scope: %s", pe.Code)
	}
}

// covers: LAYOUT-MOVEWIN-001, LAYOUT-MOVE-001
func TestLayoutChangesAreSaved(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c)
	v := c.lview(sid)
	c.call("session.move_window", map[string]any{"session_id": sid, "window_id": v.Windows[1].WindowID, "before_window_id": v.Windows[0].WindowID}, nil)
	c.call("session.move_block", map[string]any{"session_id": sid, "block_id": id["c"], "anchor_block_id": id["a"], "side": "before", "ratio": 0.25}, nil)
	time.Sleep(2 * saveDelay)
	before := c.lview(sid)
	stop()
	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(sid)
	after := c2.lview(sid)
	b1, _ := json.Marshal(before.Windows)
	b2, _ := json.Marshal(after.Windows)
	if string(b1) != string(b2) {
		t.Fatalf("restored windows differ\nbefore %s\nafter  %s", b1, b2)
	}
	if after.Windows[0].Label != "B" {
		t.Errorf("window order not restored: first is %s", after.Windows[0].Label)
	}
}
