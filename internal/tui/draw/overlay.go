// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package draw

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/bbotella/NemoTerminal/internal/tui/layout"
)

// Helpers for overlays, which draw into the frame themselves. Every
// string goes through the same cleaning as the UI's own (see text).

// Text writes s at (x, y), styled, in at most w columns, and returns the
// columns it used; with a nil buf it only measures.
func Text(buf *uv.Buffer, x, y, w int, s string, st uv.Style) int { return text(buf, x, y, w, s, st) }

// TextWidth is the columns Text would use for s.
func TextWidth(s string) int { return textWidth(s) }

// Fill paints r with blanks in st.
func Fill(buf *uv.Buffer, r layout.Rect, st uv.Style) { fill(buf, r, st) }

// Box fills r and draws a rounded border around its edge in border, the
// title in its top edge.
func Box(buf *uv.Buffer, r layout.Rect, title string, st, border uv.Style) {
	if r.W < 2 || r.H < 2 {
		return
	}
	fill(buf, r, st)
	set := func(x, y int, s string) { buf.SetCell(x, y, &uv.Cell{Content: s, Width: 1, Style: border}) }
	for x := r.X + 1; x < r.X+r.W-1; x++ {
		set(x, r.Y, "─")
		set(x, r.Y+r.H-1, "─")
	}
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		set(r.X, y, "│")
		set(r.X+r.W-1, y, "│")
	}
	set(r.X, r.Y, "╭")
	set(r.X+r.W-1, r.Y, "╮")
	set(r.X, r.Y+r.H-1, "╰")
	set(r.X+r.W-1, r.Y+r.H-1, "╯")
	if title != "" && r.W > 4 {
		text(buf, r.X+2, r.Y, r.W-4, " "+title+" ", border)
	}
}
