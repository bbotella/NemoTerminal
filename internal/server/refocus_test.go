// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// A window just restored has no focus history: focus leaving a floating
// block goes to the tiled zoom, the only tiled block shown.
//
// covers: TREE-LAYER-004
func TestRefocusTiledZoomWithoutHistory(t *testing.T) {
	leaf := func(id string) *Node { return &Node{Block: &Block{ID: id}} }
	mk := func() *Window {
		return &Window{LayerID: "tiled",
			Root: &Node{SplitID: "s1", Direction: "horizontal", Ratio: 0.5, Before: leaf("A"),
				After: &Node{SplitID: "s2", Direction: "horizontal", Ratio: 0.5, Before: leaf("B"), After: leaf("C")}},
			Floating: []*Layer{{ID: "f", Root: leaf("F")}},
			Focused:  "F", Zoomed: "B", last: map[string]string{}}
	}
	w := mk()
	w.refocus(w.paneBeside("F"))
	if w.Focused != "B" {
		t.Errorf("close: focus %q, want B", w.Focused)
	}
	w = mk()
	w.Floating[0].Minimized = true
	w.refocusShown()
	if w.Focused != "B" {
		t.Errorf("minimize: focus %q, want B", w.Focused)
	}
	w = mk()
	w.Zoomed = ""
	w.refocus(w.paneBeside("F"))
	if w.Focused != "C" {
		t.Errorf("no zoom: focus %q, want C", w.Focused)
	}
}
