// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Formats the terminal can be rendered in (TERM-FORMAT-001).
const (
	FormatText = "text"
	FormatHTML = "html"
	FormatVT   = "vt"
)

// Extra selects state that the vt format adds around the screen
// (TERM-FORMAT-007).
type Extra uint16

// The vt format's extras.
const (
	ExtraCharsets Extra = 1 << iota
	ExtraCursor
	ExtraHyperlink
	ExtraKeyboard
	ExtraKittyKeyboard
	ExtraModes
	ExtraPalette
	ExtraProtection
	ExtraPwd
	ExtraScrollingRegion
	ExtraStyle
	ExtraTabstops
)

// ExtraNames maps the format request's extra_* options to their bits.
var ExtraNames = map[string]Extra{
	"extra_charsets":         ExtraCharsets,
	"extra_cursor":           ExtraCursor,
	"extra_hyperlink":        ExtraHyperlink,
	"extra_keyboard":         ExtraKeyboard,
	"extra_kitty_keyboard":   ExtraKittyKeyboard,
	"extra_modes":            ExtraModes,
	"extra_palette":          ExtraPalette,
	"extra_protection":       ExtraProtection,
	"extra_pwd":              ExtraPwd,
	"extra_scrolling_region": ExtraScrollingRegion,
	"extra_style":            ExtraStyle,
	"extra_tabstops":         ExtraTabstops,
}

// FormatOptions select how Format renders the terminal.
type FormatOptions struct {
	Format string // text (the default), html or vt
	Trim   bool   // text only: drop the spaces that end each line
	Unwrap bool   // join rows the terminal soft-wrapped
	Extras Extra  // vt only
	Pwd    string // the reported directory, for ExtraPwd
}

// row is one row of the scrollback or the screen, copied out of the
// emulator.
type row struct {
	cells []uv.Cell
	wrap  cvt.Wrap
}

// rows copies the scrollback (main screen only) and the screen. Called with
// t.mu held.
func (t *cvtTerm) rows() []row {
	width := t.e.Width()
	var out []row
	if !t.e.IsAltScreen() {
		sb := t.e.Scrollback()
		for i := 0; i < sb.Len(); i++ {
			line := sb.Line(i)
			cells := make([]uv.Cell, len(line))
			copy(cells, line)
			out = append(out, row{cells, sb.Wrap(i)})
		}
	}
	for y := 0; y < t.e.Height(); y++ {
		cells := make([]uv.Cell, width)
		for x := 0; x < width; x++ {
			if c := t.e.CellAt(x, y); c != nil {
				cells[x] = *c
			} else {
				cells[x] = uv.EmptyCell
			}
		}
		out = append(out, row{cells, t.e.LineWrap(y)})
	}
	return out
}

// textEnd is the column after the last cell a program wrote in r: blank
// cells after it are not part of the text (TERM-FORMAT-004).
func textEnd(r row) int {
	n := len(r.cells)
	for n > 0 {
		c := &r.cells[n-1]
		if cvt.IsText(c) || (c.Content == "" && c.Width == 0 && n >= 2 && cvt.IsText(&r.cells[n-2])) {
			break
		}
		n--
	}
	return n
}

// styledEnd is textEnd, extended over blank cells that still show a style,
// such as a background left by an erase. The vt format repaints those.
func styledEnd(r row) int {
	n := len(r.cells)
	for n > 0 {
		c := &r.cells[n-1]
		if cvt.IsText(c) || !c.Style.IsZero() || c.Content == "" {
			break
		}
		n--
	}
	return max(n, textEnd(r))
}

// span is the part of one row that a line of output shows.
type span struct {
	cells []uv.Cell
}

// lines groups rows into the lines of output. Under unwrap, rows joined by
// soft wraps form one line, and every row but the last contributes all its
// columns (TERM-FORMAT-003). end gives the cells a row shows otherwise.
func lines(rows []row, width int, unwrap bool, end func(row) int) [][]span {
	var out [][]span
	var cur []span
	for i, r := range rows {
		joined := unwrap && r.wrap != cvt.NoWrap && i+1 < len(rows)
		n := end(r)
		if joined {
			// A scrollback row may already be stored without the spacer.
			n = width
			if r.wrap == cvt.SoftWrapSpacer {
				n--
			}
			n = max(0, min(n, len(r.cells)))
		}
		cur = append(cur, span{r.cells[:min(n, len(r.cells))]})
		if joined {
			continue
		}
		out = append(out, cur)
		cur = nil
	}
	return out
}

// blankLine reports whether a line holds no text.
func blankLine(l []span) bool {
	for _, s := range l {
		for i := range s.cells {
			if cvt.IsText(&s.cells[i]) {
				return false
			}
		}
	}
	return true
}

// Format implements TERM-FORMAT-001, TERM-FORMAT-005 and TERM-FORMAT-006.
func (t *cvtTerm) Format(o FormatOptions) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	width := t.e.Width()
	rows := t.rows()
	switch o.Format {
	case FormatHTML:
		ls := lines(rows, width, o.Unwrap, textEnd)
		ls = dropBlankTail(ls)
		return t.html(ls)
	case FormatVT:
		ls := lines(rows, width, o.Unwrap, styledEnd)
		return t.vtFormat(ls, o)
	}
	ls := dropBlankTail(lines(rows, width, o.Unwrap, textEnd))
	var b strings.Builder
	for i, l := range ls {
		if i > 0 {
			b.WriteByte('\n')
		}
		var lb strings.Builder
		for _, s := range l {
			for j := range s.cells {
				c := &s.cells[j]
				switch {
				case c.Content == "" && c.Width == 0:
					// The second half of a wide character.
				case cvt.IsText(c):
					lb.WriteString(c.Content)
				default:
					lb.WriteByte(' ')
				}
			}
		}
		line := lb.String()
		if o.Trim {
			line = strings.TrimRight(line, " ")
		}
		b.WriteString(line)
	}
	return b.String()
}

// dropBlankTail removes the lines without text at the end.
func dropBlankTail(ls [][]span) [][]span {
	for len(ls) > 0 && blankLine(ls[len(ls)-1]) {
		ls = ls[:len(ls)-1]
	}
	return ls
}

// ---- html (TERM-FORMAT-005) ----------------------------------------------

func (t *cvtTerm) html(ls [][]span) string {
	var b strings.Builder
	b.WriteString(`<div style="font-family: monospace; white-space: pre;">`)
	for i, l := range ls {
		if i > 0 {
			b.WriteByte('\n')
		}
		open := false
		var cur uv.Style
		for _, s := range l {
			for j := range s.cells {
				c := &s.cells[j]
				if c.Content == "" && c.Width == 0 {
					continue
				}
				st := c.Style
				if !st.Equal(&cur) || (!open && !st.IsZero()) {
					if open {
						b.WriteString("</div>")
						open = false
					}
					if !st.IsZero() {
						b.WriteString(`<div style="display: inline;`)
						b.WriteString(htmlStyle(st))
						b.WriteString(`">`)
						open = true
					}
					cur = st
				}
				if cvt.IsText(c) {
					htmlEscape(&b, c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
		}
		if open {
			b.WriteString("</div>")
		}
	}
	b.WriteString("</div>")
	return b.String()
}

func htmlEscape(b *strings.Builder, s string) {
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\'':
			b.WriteString("&#39;")
		case r < 0x80:
			b.WriteRune(r)
		default:
			fmt.Fprintf(b, "&#%d;", r)
		}
	}
}

func htmlColor(c color.Color) string {
	if i, ok := paletteIndex(c); ok {
		return fmt.Sprintf("var(--vt-palette-%d)", i)
	}
	r, g, bl := rgb8(c)
	return fmt.Sprintf("rgb(%d, %d, %d)", r, g, bl)
}

// htmlStyle renders a style as CSS declarations, in a fixed order.
func htmlStyle(s uv.Style) string {
	var b strings.Builder
	if s.Fg != nil {
		b.WriteString("color: " + htmlColor(s.Fg) + ";")
	}
	if s.Bg != nil {
		b.WriteString("background-color: " + htmlColor(s.Bg) + ";")
	}
	if s.UnderlineColor != nil {
		b.WriteString("text-decoration-color: " + htmlColor(s.UnderlineColor) + ";")
	}
	var deco []string
	if s.Underline != uv.UnderlineNone {
		deco = append(deco, "underline")
	}
	if s.Attrs&uv.AttrStrikethrough != 0 {
		deco = append(deco, "line-through")
	}
	if s.Attrs&(uv.AttrBlink|uv.AttrRapidBlink) != 0 {
		deco = append(deco, "blink")
	}
	if len(deco) > 0 {
		b.WriteString("text-decoration-line: " + strings.Join(deco, " ") + ";")
	}
	if s.Underline != uv.UnderlineNone {
		style := "solid"
		switch s.Underline {
		case uv.UnderlineDouble:
			style = "double"
		case uv.UnderlineCurly:
			style = "wavy"
		case uv.UnderlineDotted:
			style = "dotted"
		case uv.UnderlineDashed:
			style = "dashed"
		}
		b.WriteString("text-decoration-style: " + style + ";")
	}
	if s.Attrs&uv.AttrBold != 0 {
		b.WriteString("font-weight: bold;")
	}
	if s.Attrs&uv.AttrItalic != 0 {
		b.WriteString("font-style: italic;")
	}
	if s.Attrs&uv.AttrFaint != 0 {
		b.WriteString("opacity: 0.5;")
	}
	if s.Attrs&uv.AttrConceal != 0 {
		b.WriteString("visibility: hidden;")
	}
	if s.Attrs&uv.AttrReverse != 0 {
		b.WriteString("filter: invert(100%);")
	}
	return b.String()
}

// paletteIndex returns the palette entry a color names, if it names one.
func paletteIndex(c color.Color) (int, bool) {
	switch v := c.(type) {
	case ansi.BasicColor:
		return int(v), true
	case ansi.IndexedColor:
		return int(v), true
	}
	return 0, false
}

func rgb8(c color.Color) (uint8, uint8, uint8) {
	r, g, b, _ := c.RGBA()
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
}

// ---- vt (TERM-FORMAT-006, TERM-FORMAT-007) -------------------------------

// sgr renders a style as SGR sequences: a reset, then one sequence per
// attribute and color.
func sgr(s uv.Style) string {
	var b strings.Builder
	b.WriteString("\x1b[0m")
	if s.IsZero() {
		return b.String()
	}
	for _, a := range []struct {
		bit  uint8
		code string
	}{
		{uv.AttrBold, "1"}, {uv.AttrFaint, "2"}, {uv.AttrItalic, "3"}, {uv.AttrBlink, "5"},
		{uv.AttrRapidBlink, "6"}, {uv.AttrReverse, "7"}, {uv.AttrConceal, "8"}, {uv.AttrStrikethrough, "9"},
	} {
		if s.Attrs&a.bit != 0 {
			b.WriteString("\x1b[" + a.code + "m")
		}
	}
	switch s.Underline {
	case uv.UnderlineNone:
	case uv.UnderlineSingle:
		b.WriteString("\x1b[4m")
	default:
		fmt.Fprintf(&b, "\x1b[4:%dm", int(s.Underline))
	}
	for _, c := range []struct {
		c    color.Color
		base int
	}{{s.Fg, 38}, {s.Bg, 48}, {s.UnderlineColor, 58}} {
		if c.c == nil {
			continue
		}
		if i, ok := paletteIndex(c.c); ok {
			fmt.Fprintf(&b, "\x1b[%d;5;%dm", c.base, i)
		} else {
			r, g, bl := rgb8(c.c)
			fmt.Fprintf(&b, "\x1b[%d;2;%d;%d;%dm", c.base, r, g, bl)
		}
	}
	return b.String()
}

func osc8(l uv.Link) string {
	return "\x1b]8;" + l.Params + ";" + l.URL + "\x1b\\"
}

// vtLine renders the cells of one line: text as it is, runs of blank cells
// as cursor moves, erased with their background when they have one.
func vtLine(b *strings.Builder, l []span) {
	var cur uv.Style
	var link uv.Link
	var cells []uv.Cell
	for _, s := range l {
		cells = append(cells, s.cells...)
	}
	for i := 0; i < len(cells); {
		c := &cells[i]
		if c.Content == "" && c.Width == 0 {
			i++
			continue
		}
		if !cvt.IsText(c) {
			j := i
			for j < len(cells) && !cvt.IsText(&cells[j]) && cells[j].Content != "" && cells[j].Style.Equal(&c.Style) {
				j++
			}
			n := j - i
			if !c.Style.IsZero() {
				if !c.Style.Equal(&cur) {
					b.WriteString(sgr(c.Style))
					cur = c.Style
				}
				fmt.Fprintf(b, "\x1b[%dX", n)
			}
			fmt.Fprintf(b, "\x1b[%dC", n)
			i = j
			continue
		}
		if l := cvt.CellLink(c); l != link {
			b.WriteString(osc8(l))
			link = l
		}
		if !c.Style.Equal(&cur) {
			b.WriteString(sgr(c.Style))
			cur = c.Style
		}
		b.WriteString(c.Content)
		i++
	}
	if !cur.IsZero() {
		b.WriteString("\x1b[0m")
	}
	if link != (uv.Link{}) {
		b.WriteString(osc8(uv.Link{}))
	}
}

func (t *cvtTerm) vtFormat(ls [][]span, o FormatOptions) string {
	var b strings.Builder
	x := o.Extras
	if x&ExtraPalette != 0 {
		for i := 0; i < 256; i++ {
			r, g, bl := rgb8(t.paletteColor(i))
			fmt.Fprintf(&b, "\x1b]4;%d;rgb:%02x/%02x/%02x\x1b\\", i, r, g, bl)
		}
	}
	if x&ExtraModes != 0 {
		for _, m := range modeTable {
			set := t.modeSet(m)
			if set == m.def {
				continue
			}
			p := "?"
			if m.ansi {
				p = ""
			}
			hl := "l"
			if set {
				hl = "h"
			}
			fmt.Fprintf(&b, "\x1b[%s%d%s", p, m.number, hl)
		}
	}
	if x&ExtraTabstops != 0 {
		b.WriteString("\x1b[3g")
		for _, col := range t.e.TabStops() {
			if col == 0 {
				continue // the first column is always a stop
			}
			fmt.Fprintf(&b, "\x1b[%dG\x1bH", col+1)
		}
		b.WriteString("\x1b[H")
	}
	for i, l := range ls {
		if i > 0 {
			b.WriteString("\r\n")
		}
		vtLine(&b, l)
	}
	if x&ExtraScrollingRegion != 0 {
		if top, bottom := t.e.ScrollRegion(); top != 0 || bottom != t.e.Height()-1 {
			fmt.Fprintf(&b, "\x1b[%d;%dr", top+1, bottom+1)
		}
	}
	if x&ExtraPwd != 0 && o.Pwd != "" {
		b.WriteString("\x1b]7;" + o.Pwd + "\x1b\\")
	}
	if x&ExtraCursor != 0 {
		p := t.e.CursorPosition()
		fmt.Fprintf(&b, "\x1b[%d;%dH", p.Y+1, p.X+1)
	}
	if x&ExtraStyle != 0 {
		b.WriteString(sgr(t.e.CursorPen()))
	}
	if x&ExtraHyperlink != 0 {
		if l := t.e.CursorLink(); l.URL != "" {
			b.WriteString(osc8(l))
		}
	}
	if x&ExtraCharsets != 0 {
		g, gl, _ := t.e.Charsets()
		if g != [4]byte{'B', 'B', 'B', 'B'} || gl != 0 {
			b.WriteString("\x1b(" + string(g[0]) + "\x1b)" + string(g[1]))
			if g[2] != 'B' {
				b.WriteString("\x1b*" + string(g[2]))
			}
			if g[3] != 'B' {
				b.WriteString("\x1b+" + string(g[3]))
			}
			if gl == 1 {
				b.WriteByte(0x0e)
			}
		}
	}
	return b.String()
}

// snapshotRows renders the screen for a client that attaches
// (DATA-TERM-002): each row placed absolutely, so a full-width row cannot
// wrap into the next one. Called with t.mu held.
func (t *cvtTerm) snapshotRows(b *strings.Builder) {
	width := t.e.Width()
	for y := 0; y < t.e.Height(); y++ {
		cells := make([]uv.Cell, width)
		for x := 0; x < width; x++ {
			if c := t.e.CellAt(x, y); c != nil {
				cells[x] = *c
			} else {
				cells[x] = uv.EmptyCell
			}
		}
		r := row{cells: cells}
		n := styledEnd(r)
		if n == 0 {
			continue
		}
		b.WriteString("\x1b[" + strconv.Itoa(y+1) + ";1H")
		vtLine(b, []span{{cells[:n]}})
	}
}

// ClearSequence returns the bytes that clear the terminal as the clear
// method does (TERM-CLEAR-001): the rows above the cursor's are dropped,
// without going to the scrollback, so the cursor's row becomes the top one;
// then the scrollback is erased. The alternate screen is left alone (nil).
func (t *cvtTerm) ClearSequence() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.e.IsAltScreen() {
		return nil
	}
	p := t.e.CursorPosition()
	var b strings.Builder
	if p.Y > 0 {
		top, bottom := t.e.ScrollRegion()
		full := top == 0 && bottom == t.e.Height()-1
		if !full {
			b.WriteString("\x1b[r")
		}
		fmt.Fprintf(&b, "\x1b[H\x1b[%dM", p.Y)
		if !full {
			fmt.Fprintf(&b, "\x1b[%d;%dr", top+1, bottom+1)
		}
	}
	fmt.Fprintf(&b, "\x1b[1;%dH\x1b[3J", p.X+1)
	return []byte(b.String())
}
