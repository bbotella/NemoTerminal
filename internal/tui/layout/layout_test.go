// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package layout

import (
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

func leaf(id string) *clientcore.Node { return &clientcore.Node{BlockID: id} }

func split(dir string, ratio float64, a, b *clientcore.Node) *clientcore.Node {
	return &clientcore.Node{Split: &clientcore.Split{Direction: dir, Ratio: ratio, Before: a, After: b}}
}

func view(w clientcore.ViewWindow) *clientcore.View {
	w.WindowID = "window:1"
	return &clientcore.View{ActiveWindowID: "window:1", Windows: []clientcore.ViewWindow{w}}
}

func tiled(n *clientcore.Node, layers ...clientcore.ViewLayer) []clientcore.ViewLayer {
	return append([]clientcore.ViewLayer{{Kind: "tiled", Layout: n}}, layers...)
}

func rects(l Layout) map[string]Rect {
	out := map[string]Rect{}
	for _, p := range l.Panes {
		out[p.BlockID] = p.Rect
	}
	return out
}

// covers: TUI-LAYOUT-002
func TestTiled(t *testing.T) {
	// a | (b over c), a getting 30% of the width.
	v := view(clientcore.ViewWindow{Focused: "c", Layers: tiled(split("horizontal", 0.3, leaf("a"), split("vertical", 0.5, leaf("b"), leaf("c"))))})
	l := Compute(v, Options{Width: 81, Height: 26})
	if l.TooSmall || l.TabBar != (Rect{0, 0, 81, 1}) || l.Status != (Rect{0, 25, 81, 1}) || !l.Sidebar.Empty() {
		t.Fatalf("frame: %+v", l)
	}
	if l.Window != (Rect{0, 1, 81, 24}) {
		t.Fatalf("window %+v", l.Window)
	}
	want := map[string]Rect{"a": {0, 1, 24, 24}, "b": {25, 1, 56, 12}, "c": {25, 14, 56, 11}}
	if got := rects(l); len(got) != 3 || got["a"] != want["a"] || got["b"] != want["b"] || got["c"] != want["c"] {
		t.Errorf("panes %+v, want %+v", got, want)
	}
	wantDiv := []Divider{
		{X: 24, Y: 1, Len: 24, Vertical: true, Direction: "horizontal", Before: "a", After: "b", Start: 0, Size: 81},
		{X: 25, Y: 13, Len: 56, Direction: "vertical", Before: "b", After: "c", Start: 1, Size: 24},
	}
	if len(l.Dividers) != 2 || l.Dividers[0] != wantDiv[0] || l.Dividers[1] != wantDiv[1] {
		t.Errorf("dividers %+v", l.Dividers)
	}
	// Dragging a divider to where it is gives a ratio that puts it there.
	for _, d := range l.Dividers {
		p := d.X
		if !d.Vertical {
			p = d.Y
		}
		r := d.Ratio(p)
		if a, _ := share(d.Size, r); d.Start+a != p {
			t.Errorf("ratio %v puts %+v at %d", r, d, d.Start+a)
		}
		if !d.On(d.X, d.Y) || d.On(d.X+1, d.Y+1) {
			t.Errorf("On is wrong for %+v", d)
		}
	}
	// Each side keeps a cell.
	if r := l.Dividers[0].Ratio(-5); r != 1.0/80 {
		t.Errorf("past the start: %v", r)
	}
	if r := l.Dividers[0].Ratio(500); r != 79.0/80 {
		t.Errorf("past the end: %v", r)
	}
	if p, _ := l.Pane("c"); !p.Focused {
		t.Error("c is not marked focused")
	}
	if p, ok := l.At(30, 20); !ok || p.BlockID != "c" {
		t.Errorf("At(30, 20) = %v %v", p.BlockID, ok)
	}
	if _, ok := l.At(24, 5); ok {
		t.Error("a divider cell is in a pane")
	}
}

// covers: TUI-LAYOUT-002
func TestTinySplit(t *testing.T) {
	// Too narrow for both sides: the first takes all, the second is not
	// shown (and gets no size to be resized to).
	v := view(clientcore.ViewWindow{Layers: tiled(split("horizontal", 0.5, leaf("a"), split("horizontal", 0.5, leaf("b"), leaf("c"))))})
	l := Compute(v, Options{Width: 22, Height: 6, NoTabBar: true, NoStatusBar: true, MinWidth: 1, MinHeight: 1})
	got := rects(l)
	if got["a"].W+got["b"].W+got["c"].W+len(l.Dividers) != 22 {
		t.Errorf("widths do not add up: %+v %+v", got, l.Dividers)
	}
	l = Compute(view(clientcore.ViewWindow{Layers: tiled(split("horizontal", 0.5, leaf("a"), leaf("b")))}), Options{Width: 2, Height: 3, NoTabBar: true, NoStatusBar: true, MinWidth: 1, MinHeight: 1})
	if got := rects(l); got["a"] != (Rect{0, 0, 2, 3}) || len(l.Panes) != 1 || len(l.Dividers) != 0 {
		t.Errorf("2 columns: %+v %+v", got, l.Dividers)
	}
}

// covers: TUI-LAYOUT-002
func TestZoom(t *testing.T) {
	v := view(clientcore.ViewWindow{Focused: "b", ZoomedBlockID: "b", Layers: tiled(split("horizontal", 0.5, leaf("a"), leaf("b")))})
	l := Compute(v, Options{Width: 80, Height: 24})
	if l.Zoomed != "b" || len(l.Panes) != 1 || l.Panes[0].Rect != l.Window || len(l.Dividers) != 0 {
		t.Errorf("zoomed layout: %+v", l)
	}
}

// covers: TUI-LAYOUT-003
func TestFloating(t *testing.T) {
	v := view(clientcore.ViewWindow{Focused: "f2", Layers: tiled(leaf("a"),
		clientcore.ViewLayer{LayerID: "layer:1", Kind: "floating", Bounds: []float64{0.1, 0.1, 0.5, 0.5}, Layout: leaf("f1")},
		clientcore.ViewLayer{LayerID: "layer:2", Kind: "floating", State: "minimized", Bounds: []float64{0, 0, 0.2, 0.2}, Layout: leaf("hidden")},
		clientcore.ViewLayer{LayerID: "layer:3", Kind: "floating", Bounds: []float64{0.75, 0.5, 0.5, 0.5}, Layout: split("vertical", 0.5, leaf("f2"), leaf("f3"))},
	)})
	l := Compute(v, Options{Width: 100, Height: 42, NoTabBar: true, NoStatusBar: true})
	order := []string{}
	for _, p := range l.Panes {
		order = append(order, p.BlockID)
	}
	if len(order) != 4 || order[0] != "a" || order[1] != "f1" || order[2] != "f2" || order[3] != "f3" {
		t.Fatalf("drawing order %v", order)
	}
	if len(l.Frames) != 2 || l.Frames[0].Rect != (Rect{10, 4, 50, 21}) || l.Frames[0].Focused || !l.Frames[1].Focused {
		t.Errorf("frames %+v", l.Frames)
	}
	f1, _ := l.Pane("f1")
	if f1.Rect != (Rect{11, 5, 48, 19}) || f1.Layer != 1 || f1.Clipped {
		t.Errorf("f1 %+v", f1)
	}
	// The third layer runs past the window's right edge: clipped.
	f2, _ := l.Pane("f2")
	if !f2.Clipped || f2.Visible.X+f2.Visible.W != 100 || f2.Rect.X+f2.Rect.W <= 100 || f2.Layer != 2 {
		t.Errorf("f2 %+v", f2)
	}
	if fr := l.Frames[1]; fr.Visible.X+fr.Visible.W != 100 {
		t.Errorf("clipped frame %+v", fr)
	}
	// The frontmost pane wins.
	if p, _ := l.At(20, 10); p.BlockID != "f1" {
		t.Errorf("At(20, 10) = %s", p.BlockID)
	}
	if p, _ := l.At(5, 2); p.BlockID != "a" {
		t.Errorf("At(5, 2) = %s", p.BlockID)
	}
}

// covers: TUI-LAYOUT-005
func TestSidebar(t *testing.T) {
	v := view(clientcore.ViewWindow{Layers: tiled(leaf("a"))})
	l := Compute(v, Options{Width: 120, Height: 30, Sidebar: true})
	if l.Sidebar != (Rect{0, 1, 24, 28}) || l.Window != (Rect{24, 1, 96, 28}) {
		t.Errorf("left sidebar %+v, window %+v", l.Sidebar, l.Window)
	}
	l = Compute(v, Options{Width: 120, Height: 30, Sidebar: true, SidebarRight: true, SidebarWidth: 30})
	if l.Sidebar != (Rect{90, 1, 30, 28}) || l.Window != (Rect{0, 1, 90, 28}) {
		t.Errorf("right sidebar %+v, window %+v", l.Sidebar, l.Window)
	}
	// Narrower than the set width: hidden.
	l = Compute(v, Options{Width: 99, Height: 30, Sidebar: true})
	if !l.Sidebar.Empty() || l.Window.W != 99 {
		t.Errorf("narrow: sidebar %+v, window %+v", l.Sidebar, l.Window)
	}
}

// covers: TUI-RENDER-003
func TestTooSmall(t *testing.T) {
	v := view(clientcore.ViewWindow{Layers: tiled(leaf("a"))})
	for _, sz := range [][2]int{{19, 24}, {80, 4}, {0, 0}} {
		if l := Compute(v, Options{Width: sz[0], Height: sz[1]}); !l.TooSmall || len(l.Panes) != 0 {
			t.Errorf("%dx%d: %+v", sz[0], sz[1], l)
		}
	}
	if l := Compute(v, Options{Width: 20, Height: 5}); l.TooSmall || len(l.Panes) != 1 {
		t.Errorf("20x5: %+v", l)
	}
	if l := Compute(nil, Options{Width: 80, Height: 24}); l.TooSmall || len(l.Panes) != 0 || l.Window.Empty() {
		t.Errorf("no view: %+v", l)
	}
}

// covers: TREE-LAYER-006
func TestTiledZoomUnderFloating(t *testing.T) {
	v := view(clientcore.ViewWindow{Focused: "c", TiledZoomedBlockID: "a", Layers: append(
		tiled(split("horizontal", 0.5, leaf("a"), leaf("b"))),
		clientcore.ViewLayer{LayerID: "layer:f", Kind: "floating", Bounds: []float64{0.5, 0.5, 0.5, 0.5}, Layout: leaf("c")})})
	l := Compute(v, Options{Width: 40, Height: 20})
	if len(l.Panes) != 2 || l.Panes[0].BlockID != "a" || l.Panes[0].Rect != l.Window || l.Panes[1].BlockID != "c" || !l.Panes[1].Focused {
		t.Fatalf("panes = %+v", l.Panes)
	}
}
