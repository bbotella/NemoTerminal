// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"time"
)

// nemo.window.apply_layout lays a window out anew in one step: the blocks
// it names keep their programs, new ones start, and the ones it leaves
// out are an error unless close_blocks lists them.
//
// covers: TUI-TPL-003
func TestApplyLayout(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid, id := layoutFixture(t, c) // A = a | (b / c), B = d
	v := c.lview(sid)
	winA := v.Windows[0].WindowID
	childOf := func(bid string) int {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if p := c.process(sid, bid); p.Child != nil {
				return p.Child.PID
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s has no program", bid)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	pidB := childOf(id["b"])

	// c above b, then a new pane "n" beside them; a is closed.
	layout := map[string]any{"split": map[string]any{"direction": "horizontal", "ratio": 0.7,
		"before": map[string]any{"split": map[string]any{"direction": "vertical",
			"before": map[string]any{"block_id": id["c"]}, "after": map[string]any{"block_id": id["b"]}}},
		"after": map[string]any{"block": map[string]any{"flavor": TerminalShellFlavor, "label": "n",
			"options": map[string]any{"command": []string{"/bin/sh", "-c", sleeper}}}}}}
	var out struct {
		BlockIDs []string `json:"block_ids"`
		Revision int64    `json:"revision"`
	}
	c.call(ApplyLayoutMethod, map[string]any{"session_id": sid, "window_id": winA, "layout": layout, "close_blocks": []string{id["a"]}}, &out)
	if len(out.BlockIDs) != 1 || out.Revision != v.Revision+1 {
		t.Errorf("reply %+v (revision before %d)", out, v.Revision)
	}
	evs := c.eventsUntilView()
	if strings.Join(evs, " ") != "block_created session_view_changed" {
		t.Errorf("events %v", evs)
	}
	if ev := c.until(3*time.Second, isType("block_closed")); len(ev) == 0 {
		t.Error("no block_closed for a")
	}
	v = c.lview(sid)
	if got := v.layoutShape(0); got != "H(0.7 V(0.5 c, b), n)" {
		t.Errorf("layout %s", got)
	}
	if childOf(id["b"]) != pidB {
		t.Error("b's program did not stay")
	}
	if _, ok := v.labels()[id["a"]]; ok {
		t.Error("a was not closed")
	}

	// Mistakes change nothing.
	n := v.Windows[0].Layers[0].Blocks
	var idN string
	for _, b := range n {
		if b.Label == "n" {
			idN = b.BlockID
		}
	}
	for _, tc := range []struct {
		layout any
		close  []string
		want   string
	}{
		// A pane the caller did not list (as if added since it looked) is
		// refused, not closed.
		{map[string]any{"block_id": id["b"]}, []string{id["c"]}, "leaves out block " + idN},
		{map[string]any{"block_id": id["b"]}, []string{id["c"], id["b"]}, "is also placed"},
		{map[string]any{"block_id": id["b"]}, []string{id["d"]}, "close_blocks: block " + id["d"] + " is not in"},
		{map[string]any{"block_id": id["d"]}, nil, "is not in the window's tiled layout"},
		{map[string]any{"split": map[string]any{"direction": "vertical", "before": map[string]any{"block_id": id["b"]}, "after": map[string]any{"block_id": id["b"]}}}, nil, "placed twice"},
		{map[string]any{"split": map[string]any{"direction": "sideways", "before": map[string]any{"block_id": id["b"]}, "after": map[string]any{"block_id": id["c"]}}}, nil, "neither horizontal nor vertical"},
		{map[string]any{}, nil, "exactly one of block_id, block or split"},
	} {
		err := c.callErr(ApplyLayoutMethod, map[string]any{"session_id": sid, "window_id": winA, "layout": tc.layout, "close_blocks": tc.close})
		if err == nil || !strings.Contains(err.Message, tc.want) {
			t.Errorf("%v: %v, want %q", tc.layout, err, tc.want)
		}
	}
	if got := c.lview(sid).layoutShape(0); got != "H(0.7 V(0.5 c, b), n)" {
		t.Errorf("a refused layout changed it: %s", got)
	}
}
