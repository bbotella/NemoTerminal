// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/bbotella/NemoTerminal/third_party/cvt"
)

// Reading a terminal's screen to draw it (TUI-RENDER-001). The terminal
// UI keeps one Terminal per pane, fed by the pane's data stream, and draws
// from it with View.

// Cell is one cell of the screen as View gives it: its text (a grapheme,
// or "" for an empty cell and for the columns a wide character covers
// after its first), its width, style and hyperlink (its URL; only cvt
// keeps the link's parameters, such as id). Colours are kept as
// the program set them: nil for the default, an indexed colour for the
// palette, RGB otherwise, so that whoever draws can use its own palette.
type Cell = uv.Cell

// CursorShape is how the cursor is drawn.
type CursorShape int

const (
	CursorBlock CursorShape = iota
	CursorUnderline
	CursorBar
	CursorBlockHollow
)

// Cursor is where the cursor is and how it shows.
type Cursor struct {
	X, Y    int
	Visible bool // the program has not hidden it, and it is on the screen
	Shape   CursorShape
	Blink   bool
}

// Viewer is implemented by every engine.
type Viewer interface {
	// View calls f for each row of the screen that changed since the last
	// View, or for every row when all is true or when the engine cannot
	// tell (after a resize, a switch of screens, the first call). row has
	// one cell per column and is only valid during the call. It returns
	// the cursor. f must not call into the terminal.
	View(all bool, f func(y int, row []Cell)) Cursor
}

// ViewOf returns t's Viewer.
func ViewOf(t Terminal) Viewer { return t.(Viewer) }

// View implements Viewer for the cvt engine.
func (t *cvtTerm) View(all bool, f func(y int, row []Cell)) Cursor {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, h := t.e.Width(), t.e.Height()
	alt := t.e.IsAltScreen()
	if w != t.viewW || h != t.viewH || alt != t.viewAlt || !t.viewed {
		all = true
		t.viewW, t.viewH, t.viewAlt, t.viewed = w, h, alt, true
	}
	if cap(t.viewRow) < w {
		t.viewRow = make([]Cell, w)
	}
	row := t.viewRow[:w]
	touched := t.e.Touched()
	for y := 0; y < h; y++ {
		if !all && (y >= len(touched) || touched[y] == nil) {
			continue
		}
		for x := 0; x < w; x++ {
			c := t.e.CellAt(x, y)
			if c == nil {
				row[x] = uv.EmptyCell
				continue
			}
			row[x] = *c
			if cvt.IsWrittenSpace(c) {
				row[x].Link = uv.Link{}
			}
		}
		f(y, row)
	}
	t.e.ClearTouched()
	pos := t.e.CursorPosition()
	style, blink := t.e.CursorStyle()
	cur := Cursor{X: pos.X, Y: pos.Y, Visible: !t.e.CursorHidden() && pos.X < w && pos.Y < h, Blink: blink}
	switch style {
	case cvt.CursorUnderline:
		cur.Shape = CursorUnderline
	case cvt.CursorBar:
		cur.Shape = CursorBar
	}
	return cur
}
