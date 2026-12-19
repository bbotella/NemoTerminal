// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"image/color"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"go.mitchellh.com/libghostty"
)

// ghosttyView is what View keeps between calls: libghostty-vt's render
// state, which tracks the rows that changed, and its iterators.
type ghosttyView struct {
	rs   *libghostty.RenderState
	ri   *libghostty.RenderStateRowIterator
	rc   *libghostty.RenderStateRowCells
	t    *libghostty.Terminal // the terminal rs last read; rebuild replaces g.t
	row  []Cell
	text []byte
}

func (v *ghosttyView) close() {
	if v.rs != nil {
		v.rc.Close()
		v.ri.Close()
		v.rs.Close()
		v.rs = nil
	}
}

// View implements Viewer for the libghostty-vt engine.
func (g *ghosttyTerm) View(all bool, f func(y int, row []Cell)) Cursor {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return Cursor{}
	}
	v := &g.view
	if v.rs == nil {
		rs, err := libghostty.NewRenderState()
		if err != nil {
			return Cursor{}
		}
		ri, err := libghostty.NewRenderStateRowIterator()
		if err != nil {
			rs.Close()
			return Cursor{}
		}
		rc, err := libghostty.NewRenderStateRowCells()
		if err != nil {
			ri.Close()
			rs.Close()
			return Cursor{}
		}
		v.rs, v.ri, v.rc = rs, ri, rc
	}
	if v.t != g.t {
		all = true
		v.t = g.t
	}
	if err := v.rs.Update(g.t); err != nil {
		return Cursor{}
	}
	if d, err := v.rs.Dirty(); err != nil || d == libghostty.RenderStateDirtyFull {
		all = true
	}
	if err := v.rs.RowIterator(v.ri); err != nil {
		return Cursor{}
	}
	for y := 0; v.ri.Next(); y++ {
		dirty, _ := v.ri.Dirty()
		if all || dirty {
			v.readRow(y)
			f(y, v.row)
			_ = v.ri.SetDirty(false)
		}
	}
	_ = v.rs.SetDirty(libghostty.RenderStateDirtyFalse)

	var cur Cursor
	c, err := v.rs.Cursor()
	if err != nil {
		return cur
	}
	cur.X, cur.Y = int(c.ViewportX), int(c.ViewportY)
	cur.Visible = c.Visible && c.ViewportHasValue
	cur.Blink = c.Blinking
	switch c.VisualStyle {
	case libghostty.CursorStyleUnderline:
		cur.Shape = CursorUnderline
	case libghostty.CursorStyleBar:
		cur.Shape = CursorBar
	case libghostty.CursorStyleBlockHollow:
		cur.Shape = CursorBlockHollow
	}
	return cur
}

// readRow fills v.row from the row v.ri is on, row y of the viewport.
func (v *ghosttyView) readRow(y int) {
	v.row = v.row[:0]
	if err := v.ri.Cells(v.rc); err != nil {
		return
	}
	for x := 0; v.rc.Next(); x++ {
		c := uv.EmptyCell
		if raw, err := v.rc.Raw(); err == nil {
			switch w, _ := raw.Wide(); w {
			case libghostty.CellWideSpacerTail:
				c = Cell{}
			case libghostty.CellWideWide:
				c.Width = 2
			}
			if link, _ := raw.HasHyperlink(); link {
				// The render state has no links: the terminal, read
				// right after the update, has.
				if ref, err := v.t.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)}); err == nil {
					c.Link.URL, _ = ref.HyperlinkURI()
				}
			}
		}
		if c.Width != 0 {
			v.text, _ = v.rc.AppendGraphemes(v.text[:0])
			if len(v.text) > 0 {
				c.Content = string(v.text)
			}
		}
		if st, err := v.rc.Style(); err == nil && !st.IsDefault() {
			c.Style = cellStyle(st)
		}
		v.row = append(v.row, c)
	}
}

// cellStyle turns a libghostty-vt style into a cell style, keeping colours
// as the program set them.
func cellStyle(st *libghostty.Style) uv.Style {
	s := uv.Style{Fg: styleColor(st.FgColor()), Bg: styleColor(st.BgColor()), UnderlineColor: styleColor(st.UnderlineColor())}
	for _, a := range []struct {
		on  bool
		bit uint8
	}{
		{st.Bold(), uv.AttrBold}, {st.Faint(), uv.AttrFaint}, {st.Italic(), uv.AttrItalic},
		{st.Blink(), uv.AttrBlink}, {st.Inverse(), uv.AttrReverse}, {st.Invisible(), uv.AttrConceal},
		{st.Strikethrough(), uv.AttrStrikethrough},
	} {
		if a.on {
			s.Attrs |= a.bit
		}
	}
	switch st.Underline() {
	case libghostty.UnderlineNone:
	case libghostty.UnderlineDouble:
		s.Underline = uv.UnderlineDouble
	case libghostty.UnderlineCurly:
		s.Underline = uv.UnderlineCurly
	case libghostty.UnderlineDotted:
		s.Underline = uv.UnderlineDotted
	case libghostty.UnderlineDashed:
		s.Underline = uv.UnderlineDashed
	default:
		s.Underline = uv.UnderlineSingle
	}
	return s
}

func styleColor(c libghostty.StyleColor) color.Color {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		if c.Palette < 16 {
			return ansi.BasicColor(c.Palette)
		}
		return ansi.IndexedColor(c.Palette)
	case libghostty.StyleColorRGB:
		return color.RGBA{R: c.RGB.R, G: c.RGB.G, B: c.RGB.B, A: 0xff}
	}
	return nil
}

// Lines implements Scroller for the libghostty-vt engine.
func (g *ghosttyTerm) Lines() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0
	}
	n, _ := g.t.TotalRows()
	return int(n)
}

// ViewAt implements Scroller for the libghostty-vt engine: it reads the
// rows through a render state of its own, with the viewport scrolled to
// top, and scrolls it back to the bottom after.
func (g *ghosttyTerm) ViewAt(top, h int, f func(y int, row []Cell)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	v := &g.scrollView
	if v.rs == nil {
		rs, err := libghostty.NewRenderState()
		if err != nil {
			return
		}
		ri, err := libghostty.NewRenderStateRowIterator()
		if err != nil {
			rs.Close()
			return
		}
		rc, err := libghostty.NewRenderStateRowCells()
		if err != nil {
			ri.Close()
			rs.Close()
			return
		}
		v.rs, v.ri, v.rc = rs, ri, rc
	}
	v.t = g.t
	rows, _ := g.t.Rows()
	total, _ := g.t.TotalRows()
	// The viewport shows rows from its top: past the last full screen,
	// read from the last screen's top and skip.
	start := min(max(top, 0), max(int(total)-int(rows), 0))
	skip := max(top, 0) - start
	if err := g.t.ScrollViewportRow(uint(start)); err != nil {
		return
	}
	defer g.t.ScrollViewportBottom()
	if err := v.rs.Update(g.t); err != nil {
		return
	}
	if err := v.rs.RowIterator(v.ri); err != nil {
		return
	}
	for y := 0; v.ri.Next() && y-skip < h; y++ {
		if y < skip {
			continue
		}
		v.readRow(y)
		f(y-skip, v.row)
	}
}
