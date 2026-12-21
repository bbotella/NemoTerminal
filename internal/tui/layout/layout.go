// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package layout turns a session view and the outer terminal's size into
// rectangles: the tab bar, the status bar, the sidebar, each pane's grid,
// the dividers between tiled panes and the frames of floating layers
// (TUI-LAYOUT-001..005, TUI-RENDER-003). It draws nothing.
package layout

import (
	"math"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Rect is a rectangle of cells. A zero-sized one is absent.
type Rect struct{ X, Y, W, H int }

// Empty reports whether r has no cells.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Contains reports whether cell (x, y) is in r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

// Intersect is the part of r inside o.
func (r Rect) Intersect(o Rect) Rect {
	x0, y0 := max(r.X, o.X), max(r.Y, o.Y)
	x1, y1 := min(r.X+r.W, o.X+o.W), min(r.Y+r.H, o.Y+o.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// Options says what to lay out around the panes.
type Options struct {
	Width, Height int // the outer terminal
	// Sidebar asks for the sidebar; it still hides while Width is below
	// SidebarMinWidth (TUI-LAYOUT-005).
	Sidebar         bool
	SidebarWidth    int  // default 24, its edge column included
	SidebarMinWidth int  // default 100
	SidebarRight    bool // on the right instead of the left
	NoTabBar        bool
	NoStatusBar     bool
	// MinWidth and MinHeight: below them only a message shows
	// (TUI-RENDER-003); default 20×5.
	MinWidth, MinHeight int
}

func (o *Options) defaults() {
	if o.SidebarWidth <= 0 {
		o.SidebarWidth = 24
	}
	if o.SidebarMinWidth <= 0 {
		o.SidebarMinWidth = 100
	}
	if o.MinWidth <= 0 {
		o.MinWidth = 20
	}
	if o.MinHeight <= 0 {
		o.MinHeight = 5
	}
}

// Pane is where one block's grid goes.
type Pane struct {
	BlockID string
	Rect    Rect // the grid; the pane is resized to its size
	// Layer is 0 for the tiled layer, else the floating layer's place
	// from the back, counting from 1.
	Layer   int
	Focused bool
	// Clipped: the layer runs past the window, so part of the grid is not
	// shown; Visible is the part that is.
	Clipped bool
	Visible Rect
}

// Divider is a one-cell line between tiled panes: a column when
// Vertical, else a row.
type Divider struct {
	X, Y, Len int
	Vertical  bool
	Layer     int
	// The split it divides, as session.resize_pane names it: its
	// direction, a block on each side, and the cells it shares along its
	// direction (from Start, Size of them, the divider's included).
	Direction     string
	Before, After string
	Start, Size   int
}

// Ratio is the split ratio that puts the divider at p, a column for a
// vertical divider and a row for a horizontal one; each side keeps at
// least one cell.
func (d Divider) Ratio(p int) float64 {
	avail := d.Size - 1
	if avail < 2 {
		return 0.5
	}
	before := min(max(p-d.Start, 1), avail-1)
	return float64(before) / float64(avail)
}

// On reports whether the cell (x, y) is on the divider.
func (d Divider) On(x, y int) bool {
	if d.Vertical {
		return x == d.X && y >= d.Y && y < d.Y+d.Len
	}
	return y == d.Y && x >= d.X && x < d.X+d.Len
}

// Frame is the border around a floating layer, its label on top.
type Frame struct {
	LayerID string
	Layer   int
	Rect    Rect // the border's outer edge, which may run past the window
	Visible Rect // the part inside the window
	Focused bool // it holds the focused pane
}

// Layout is everything placed for one frame.
type Layout struct {
	// TooSmall: the terminal is below the minimum size and nothing else
	// is placed.
	TooSmall bool
	TabBar   Rect
	Status   Rect
	Sidebar  Rect // empty when hidden
	Window   Rect // where the active window's panes go
	WindowID string
	// Zoomed is the block that fills the window, or "".
	Zoomed string
	// Panes in drawing order: tiled first, then floating layers back to
	// front.
	Panes    []Pane
	Dividers []Divider
	Frames   []Frame
}

// Pane returns where block id is, if it is shown.
func (l *Layout) Pane(id string) (Pane, bool) {
	for _, p := range l.Panes {
		if p.BlockID == id {
			return p, true
		}
	}
	return Pane{}, false
}

// At returns the frontmost pane whose visible grid holds cell (x, y).
func (l *Layout) At(x, y int) (Pane, bool) {
	for i := len(l.Panes) - 1; i >= 0; i-- {
		if l.Panes[i].Visible.Contains(x, y) {
			return l.Panes[i], true
		}
	}
	return Pane{}, false
}

// Compute lays out the active window of v. v may be nil (no session yet).
func Compute(v *clientcore.View, o Options) Layout {
	o.defaults()
	var l Layout
	if o.Width < o.MinWidth || o.Height < o.MinHeight {
		l.TooSmall = true
		return l
	}
	area := Rect{0, 0, o.Width, o.Height}
	if !o.NoTabBar {
		l.TabBar = Rect{0, 0, o.Width, 1}
		area.Y++
		area.H--
	}
	if !o.NoStatusBar {
		l.Status = Rect{0, o.Height - 1, o.Width, 1}
		area.H--
	}
	if o.Sidebar && o.Width >= o.SidebarMinWidth && o.SidebarWidth < area.W {
		l.Sidebar = Rect{area.X, area.Y, o.SidebarWidth, area.H}
		if o.SidebarRight {
			l.Sidebar.X = area.X + area.W - o.SidebarWidth
		} else {
			area.X += o.SidebarWidth
		}
		area.W -= o.SidebarWidth
	}
	l.Window = area
	if v == nil {
		return l
	}
	w, ok := v.Window(v.ActiveWindowID)
	if !ok {
		return l
	}
	l.WindowID = w.WindowID
	if w.ZoomedBlockID != "" {
		l.Zoomed = w.ZoomedBlockID
		l.Panes = []Pane{{BlockID: w.ZoomedBlockID, Rect: area, Visible: area, Focused: true}}
		return l
	}
	// With focus on a floating block over a tiled zoom, the zoomed block
	// fills the tiled layer, under the floating ones (TREE-LAYER-006).
	layer := 0
	for _, ly := range w.Layers {
		if ly.Kind == "tiled" || ly.Kind == "" {
			if z := w.TiledZoomedBlockID; z != "" {
				l.Panes = append(l.Panes, Pane{BlockID: z, Rect: area, Visible: area, Focused: z == w.Focused})
				continue
			}
			l.tile(ly.Layout, area, 0, w.Focused)
			continue
		}
		if ly.Kind != "floating" || ly.State == "minimized" || len(ly.Bounds) != 4 {
			continue
		}
		layer++
		outer := scale(ly.Bounds, area)
		f := Frame{LayerID: ly.LayerID, Layer: layer, Rect: outer, Visible: outer.Intersect(area), Focused: ly.Layout.Has(w.Focused)}
		l.Frames = append(l.Frames, f)
		inner := Rect{outer.X + 1, outer.Y + 1, outer.W - 2, outer.H - 2}
		start := len(l.Panes)
		l.tile(ly.Layout, inner, layer, w.Focused)
		for i := start; i < len(l.Panes); i++ {
			p := &l.Panes[i]
			p.Visible = p.Rect.Intersect(area)
			p.Clipped = p.Visible != p.Rect
		}
	}
	return l
}

// scale places bounds [x, y, w, h], fractions of the window, in cells. A
// floating layer gets at least room for its border and one cell.
func scale(b []float64, area Rect) Rect {
	x := area.X + int(math.Round(b[0]*float64(area.W)))
	y := area.Y + int(math.Round(b[1]*float64(area.H)))
	w := max(int(math.Round(b[2]*float64(area.W))), 3)
	h := max(int(math.Round(b[3]*float64(area.H))), 3)
	return Rect{x, y, w, h}
}

// tile places a layout tree in r, a one-cell divider between the two sides
// of each split.
func (l *Layout) tile(n *clientcore.Node, r Rect, layer int, focused string) {
	switch {
	case n == nil || r.Empty():
	case n.Split == nil:
		l.Panes = append(l.Panes, Pane{BlockID: n.BlockID, Rect: r, Visible: r, Layer: layer, Focused: n.BlockID == focused})
	case n.Split.Direction == "horizontal": // side by side
		a, b := share(r.W, n.Split.Ratio)
		l.tile(n.Split.Before, Rect{r.X, r.Y, a, r.H}, layer, focused)
		if b > 0 {
			l.Dividers = append(l.Dividers, Divider{X: r.X + a, Y: r.Y, Len: r.H, Vertical: true, Layer: layer,
				Direction: n.Split.Direction, Before: n.Split.Before.FirstLeaf(), After: n.Split.After.FirstLeaf(), Start: r.X, Size: r.W})
		}
		l.tile(n.Split.After, Rect{r.X + a + 1, r.Y, b, r.H}, layer, focused)
	default: // stacked
		a, b := share(r.H, n.Split.Ratio)
		l.tile(n.Split.Before, Rect{r.X, r.Y, r.W, a}, layer, focused)
		if b > 0 {
			l.Dividers = append(l.Dividers, Divider{X: r.X, Y: r.Y + a, Len: r.W, Layer: layer,
				Direction: n.Split.Direction, Before: n.Split.Before.FirstLeaf(), After: n.Split.After.FirstLeaf(), Start: r.Y, Size: r.H})
		}
		l.tile(n.Split.After, Rect{r.X, r.Y + a + 1, r.W, b}, layer, focused)
	}
}

// share splits n cells, less one for the divider, by ratio, each side
// keeping at least one cell when there is room.
func share(n int, ratio float64) (before, after int) {
	avail := n - 1
	if avail < 2 {
		return n, 0
	}
	if ratio <= 0 || ratio >= 1 || math.IsNaN(ratio) {
		ratio = 0.5
	}
	before = min(max(int(math.Round(float64(avail)*ratio)), 1), avail-1)
	return before, avail - before
}
