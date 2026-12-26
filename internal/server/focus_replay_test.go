// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"testing"
)

// The plans below are layout walks whose outcome was checked against the
// reference (an outside compatibility campaign on the reference server).
// Blocks, windows and layers are named by creation order: blocks A, B, …;
// windows W0, W1, …; layers L0, L1, … (a window's tiled layer counts).
// These walks read session.view before the first step and after each
// action. Keep that schedule when replaying them. A view can record
// a visit even if the revision does not change. TestReturnAfterInitialSplit
// and TestReturnAfterInitialView also cover clients that skip those reads.

type replayView struct {
	Active  string `json:"active_window_id"`
	Windows []struct {
		WindowID string `json:"window_id"`
		Focused  string `json:"focused_block_id"`
		Layers   []struct {
			LayerID string `json:"layer_id"`
			Blocks  []struct {
				BlockID string `json:"block_id"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

// replayNames gives the objects of a session the names the plans use.
type replayNames struct {
	toID, toName map[string]string
	n            map[byte]int
}

func (r *replayNames) learn(v replayView) {
	name := func(kind byte, id string) {
		if id == "" || r.toName[id] != "" {
			return
		}
		var s string
		if kind == 'B' {
			s = string(rune('A' + r.n[kind]))
		} else {
			s = fmt.Sprintf("%c%d", kind, r.n[kind])
		}
		r.n[kind]++
		r.toID[s], r.toName[id] = id, s
	}
	for _, w := range v.Windows {
		name('W', w.WindowID)
		for _, l := range w.Layers {
			name('L', l.LayerID)
			for _, b := range l.Blocks {
				name('B', b.BlockID)
			}
		}
	}
}

func replayFocus(t *testing.T, plan string) (active string, focus map[string]string) {
	t.Helper()
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("replay", cmdBlock("sleep", "60"))
	sid := cr.SessionID
	r := &replayNames{toID: map[string]string{}, toName: map[string]string{}, n: map[byte]int{}}
	view := func() replayView {
		var v replayView
		c.call("session.view", map[string]any{"session_id": sid}, &v)
		return v
	}
	r.learn(view())
	var steps [][2]json.RawMessage
	if err := json.Unmarshal([]byte(plan), &steps); err != nil {
		t.Fatal(err)
	}
	for i, st := range steps {
		var op string
		var args map[string]any
		_ = json.Unmarshal(st[0], &op)
		_ = json.Unmarshal(st[1], &args)
		for _, k := range []string{"block_id", "other_block_id", "anchor_id", "anchor_block_id", "layer_id", "window_id", "before_window_id"} {
			if s, ok := args[k].(string); ok {
				if id := r.toID[s]; id != "" {
					args[k] = id
				} else {
					t.Fatalf("step %d: no %s yet", i, s)
				}
			}
		}
		if op == "new_split" || op == "new_window" {
			args["layout"] = cmdBlock("sleep", "60")
		}
		args["session_id"] = sid
		method := "session." + op
		if op == "block.close" {
			method = op
		}
		c.call(method, args, nil)
		r.learn(view())
	}
	v := view()
	focus = map[string]string{}
	for _, w := range v.Windows {
		focus[r.toName[w.WindowID]] = r.toName[w.Focused]
	}
	return r.toName[v.Active], focus
}

// covers: TREE-LAYER-004
func TestFocusReplays(t *testing.T) {
	for _, tc := range []struct {
		name, plan, window, want string
	}{{
		// Activating a window by request puts its focused block back in
		// the history, ahead of a block focused in another window and moved
		// in since.
		"window activation joins the history",
		`[["new_split",{"direction":"horizontal","side":"after","ratio":0.4,"anchor_id":"A","focus":false}],
		  ["new_split",{"direction":"horizontal","side":"before","ratio":0.25,"anchor_id":"A","focus":false}],
		  ["new_window",{"focus":true,"window_label":"Tab2"}],
		  ["new_split",{"direction":"vertical","side":"after","ratio":0.25,"anchor_id":"D","focus":true}],
		  ["focus_previous_window",{"wrap":true}],
		  ["focus_direction",{"wrap":false,"direction":"right"}],
		  ["move_block",{"direction":"horizontal","side":"before","ratio":0.5,"block_id":"D","anchor_block_id":"B"}],
		  ["detach_block",{"block_id":"B"}]]`,
		"W0", "A",
	}, {
		// Minimizing the focused block's layer with no tiled block left
		// goes to the shown block beside it.
		"minimize goes beside",
		`[["new_split",{"direction":"vertical","side":"after","ratio":0.4,"anchor_id":"A","focus":true}],
		  ["new_window",{"focus":false,"window_label":"Tab1"}],
		  ["float_block",{"block_id":"A","bounds":[0.1,0.1,0.8,0.8]}],
		  ["new_split",{"direction":"horizontal","side":"after","ratio":0.75,"anchor_id":"A","focus":false}],
		  ["float_block",{"block_id":"B","bounds":[0,0.2,0.4,0.6]}],
		  ["focus_previous_window",{"wrap":true}],
		  ["set_layer_state",{"layer_id":"L3","state":"minimized","focus":false}]]`,
		"W0", "D",
	}, {
		// Focus that falls back to a hidden layer's block does not make it
		// the layer's remembered block: showing the layer focuses its
		// first block.
		"hidden-layer fallback is not remembered",
		`[["new_split",{"direction":"vertical","side":"after","ratio":0.25,"anchor_id":"A","focus":true}],
		  ["new_window",{"focus":false,"window_label":"Tab1"}],
		  ["float_block",{"block_id":"A","bounds":[0.6,0.2,0.4,0.6]}],
		  ["new_split",{"direction":"horizontal","side":"before","ratio":0.4,"anchor_id":"A","focus":false}],
		  ["float_block",{"block_id":"B","bounds":[0.1,0.1,0.8,0.8]}],
		  ["set_layer_state",{"layer_id":"L2","state":"minimized","focus":false}],
		  ["move_block",{"direction":"horizontal","side":"before","ratio":0.25,"block_id":"B","anchor_block_id":"C"}],
		  ["set_layer_state",{"layer_id":"L2","state":"normal","focus":true}]]`,
		"W0", "D",
	}, {
		// Focus handed to the block beside a moved one is not remembered
		// by its layer either.
		"move-beside is not remembered",
		`[["new_split",{"direction":"vertical","side":"after","ratio":0.4,"anchor_id":"A","focus":true}],
		  ["new_window",{"focus":false,"window_label":"Tab1"}],
		  ["float_block",{"block_id":"C","bounds":[0,0.2,0.4,0.6]}],
		  ["new_split",{"direction":"vertical","side":"before","ratio":0.5,"anchor_id":"C","focus":true}],
		  ["set_layer_state",{"layer_id":"L2","state":"normal","focus":true}],
		  ["move_block",{"direction":"horizontal","side":"after","ratio":0.75,"block_id":"D","anchor_block_id":"B"}],
		  ["move_block",{"direction":"vertical","side":"after","ratio":0.75,"block_id":"D","anchor_block_id":"C"}],
		  ["set_layer_state",{"layer_id":"L2","state":"normal","focus":true}]]`,
		"W1", "D",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			_, focus := replayFocus(t, tc.plan)
			if got := focus[tc.window]; got != tc.want {
				t.Fatalf("%s focus = %s, want %s (all: %v)", tc.window, got, tc.want, focus)
			}
		})
	}
}
