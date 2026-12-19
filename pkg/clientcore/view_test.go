// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"strings"
	"testing"
)

const viewJSON = `{"session_id":"s1","label":"work","revision":7,"active_window_id":"w2",
"windows":[
 {"window_id":"w1","label":"","focused_block_id":"b1","zoomed_block_id":null,"layers":[
  {"layer_id":"l1","kind":"tiled","bounds":[0,0,1,1],"blocks":[{"block_id":"b1"}],
   "layout":{"block_id":"b1","rect":[0,0,1,1]}}]},
 {"window_id":"w2","label":"build","focused_block_id":"b3","zoomed_block_id":"b3","tiled_zoomed_block_id":"b3","layers":[
  {"layer_id":"l2","kind":"tiled","bounds":[0,0,1,1],"blocks":[{"block_id":"b2","flavor":"f","label":"left"},{"block_id":"b3"}],
   "layout":{"rect":[0,0,1,1],"split":{"split_id":"sp","direction":"horizontal","ratio":0.25,
     "before":{"block_id":"b2","rect":[0,0,0.25,1]},"after":{"block_id":"b3","rect":[0.25,0,0.75,1]}}}},
  {"layer_id":"l3","kind":"floating","state":"shown","bounds":[0.1,0.2,0.5,0.4],"blocks":[{"block_id":"b4"}],
   "layout":{"block_id":"b4","rect":[0,0,1,1]}}]}]}`

// covers: TUI-LAYOUT-002 TUI-LAYOUT-003
func TestParseView(t *testing.T) {
	v, err := ParseView([]byte(viewJSON))
	if err != nil {
		t.Fatal(err)
	}
	if v.SessionID != "s1" || v.Label != "work" || v.Revision != 7 || v.ActiveWindowID != "w2" || len(v.Windows) != 2 {
		t.Fatalf("view header: %+v", v)
	}
	w, ok := v.Window("w2")
	if !ok || w.Label != "build" || w.ZoomedBlockID != "b3" || w.TiledZoomedBlockID != "b3" || len(w.Layers) != 2 {
		t.Fatalf("window w2: %+v", w)
	}
	if _, ok := v.Window("nope"); ok {
		t.Error("Window found a window the view lacks")
	}
	root := w.Tiled()
	if root == nil || root.Split == nil || root.Split.SplitID != "sp" || root.Split.Ratio != 0.25 {
		t.Fatalf("tiled layout: %+v", root)
	}
	if got := root.Split.After.Rect; len(got) != 4 || got[0] != 0.25 || got[2] != 0.75 {
		t.Errorf("after rect = %v", got)
	}
	fl := w.Layers[1]
	if fl.Kind != "floating" || fl.State != "shown" || fl.Bounds[1] != 0.2 || fl.Layout.BlockID != "b4" {
		t.Errorf("floating layer: %+v", fl)
	}
	if b := w.Layers[0].Blocks[0]; b.BlockID != "b2" || b.Label != "left" || b.Flavor != "f" {
		t.Errorf("layer block: %+v", b)
	}
}

// covers: TUI-LAYOUT-002
func TestNodeTree(t *testing.T) {
	v, _ := ParseView([]byte(viewJSON))
	w, _ := v.Window("w2")
	root := w.Tiled()
	if got := strings.Join(root.Leaves(nil), ","); got != "b2,b3" {
		t.Errorf("Leaves = %s", got)
	}
	if root.FirstLeaf() != "b2" || root.LastLeaf() != "b3" || !root.Has("b3") || root.Has("b4") {
		t.Error("FirstLeaf, LastLeaf or Has wrong")
	}
	var b strings.Builder
	root.Shape(&b)
	if b.String() != "(horizontal b2 b3)" {
		t.Errorf("Shape = %s", b.String())
	}
	if got := root.Only(func(id string) bool { return id == "b3" }); got == nil || got.BlockID != "b3" {
		t.Errorf("Only(b3) = %+v", got)
	}
	if got := root.Only(func(string) bool { return false }); got != nil {
		t.Errorf("Only(none) = %+v", got)
	}
	var none *Node
	if none.FirstLeaf() != "" || none.Leaves(nil) != nil {
		t.Error("nil node is not empty")
	}
}
