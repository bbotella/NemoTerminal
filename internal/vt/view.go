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

// Scroller reads a terminal's rows, the scrollback's and then the
// screen's, as one list, the oldest first. Every engine implements it.
type Scroller interface {
	// Lines is how many rows there are: the scrollback's (none on the
	// alternate screen), then the screen's.
	Lines() int
	// ViewAt calls f for up to h rows from row top, y counting from 0.
	// row has one cell per column and is only valid during the call. It
	// does not change what View reports as changed.
	ViewAt(top, h int, f func(y int, row []Cell))
}

// ScrollerOf returns t's Scroller.
func ScrollerOf(t Terminal) Scroller { return t.(Scroller) }

// Lines implements Scroller for the cvt engine.
func (t *cvtTerm) Lines() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.e.Height()
	if !t.e.IsAltScreen() {
		n += t.e.Scrollback().Snapshot().Len()
	}
	return n
}

// ViewAt implements Scroller for the cvt engine.
func (t *cvtTerm) ViewAt(top, h int, f func(y int, row []Cell)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, sh := t.e.Width(), t.e.Height()
	var sb *cvt.ScrollbackSnapshot
	first := 0
	if !t.e.IsAltScreen() {
		sb = t.e.Scrollback().Snapshot()
		first = sb.Len()
	}
	row := make([]Cell, w)
	var line uv.Line
	for y := 0; y < h; y++ {
		i := top + y
		if i < 0 || i >= first+sh {
			break
		}
		for x := range row {
			row[x] = uv.EmptyCell
		}
		if i < first {
			line = sb.AppendLine(line[:0], i)
			for x := 0; x < w && x < len(line); x++ {
				row[x] = line[x]
				if cvt.IsWrittenSpace(&row[x]) {
					row[x].Link = uv.Link{}
				}
			}
		} else {
			for x := 0; x < w; x++ {
				if c := t.e.CellAt(x, i-first); c != nil {
					row[x] = *c
					if cvt.IsWrittenSpace(c) {
						row[x].Link = uv.Link{}
					}
				}
			}
		}
		f(y, row)
	}
}
