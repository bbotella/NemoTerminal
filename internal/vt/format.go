// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"errors"
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"github.com/bbotella/NemoTerminal/third_party/cvt"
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

// MaxFormatBytes is the most Format renders when FormatOptions.Limit is 0
// (TERM-FORMAT-008).
const MaxFormatBytes = 64 << 20

// ErrTooLarge is returned by Format when the output would pass its limit.
var ErrTooLarge = errors.New("the rendered terminal is larger than the limit")

// FormatOptions select how Format renders the terminal.
type FormatOptions struct {
	Area   *Area
	Format string // text (the default), html or vt
	Trim   bool   // text: drop the spaces that end each line; vt: drop blank rows at the end
	Unwrap bool   // join rows the terminal soft-wrapped
	Extras Extra  // vt only
	Pwd    string // the reported directory, for ExtraPwd
	// Limit is the most bytes the output may take; past it Format stops and
	// fails with ErrTooLarge. 0 means MaxFormatBytes.
	Limit int
}

// rows are the rows Format renders: the scrollback's (main screen only),
// then the screen's. The scrollback's are a snapshot that shares the
// emulator's packed lines, which never change (cvt.ScrollbackSnapshot), and
// each is unpacked only when it is read, into memory the next read reuses,
// so that rendering a long scrollback never holds more than one of its rows
// unpacked; a row whose text is all the output needs is not unpacked at all
// (rowView). The screen's are copies.
type rows struct {
	area   *cellRange
	sb     *cvt.ScrollbackSnapshot
	screen [][]uv.Cell
	wraps  []cvt.Wrap // the screen's
	buf    []uv.Cell
}

// len returns the number of rows.
func (r *rows) len() int {
	if r.area != nil {
		return r.area.end.y - r.area.start.y + 1
	}
	n := len(r.screen)
	if r.sb != nil {
		n += r.sb.Len()
	}
	return n
}

// first returns the number of scrollback rows.
func (r *rows) first() int {
	if r.sb == nil {
		return 0
	}
	return r.sb.Len()
}

// wrap returns how row i continues onto the next one.
func (r *rows) wrap(i int) cvt.Wrap {
	if r.area != nil {
		if r.area.rectangle {
			return cvt.NoWrap
		}
		i += r.area.start.y
	}
	f := r.first()
	if i < f {
		return r.sb.Wrap(i)
	}
	return r.wraps[i-f]
}

// cells returns the cells of row i, valid until the next call.
func (r *rows) cells(i int) []uv.Cell {
	if r.area != nil {
		i += r.area.start.y
	}
	var cells []uv.Cell
	f := r.first()
	if i < f {
		r.buf = r.sb.AppendLine(r.buf[:0], i)
		cells = r.buf
	} else {
		cells = r.screen[i-f]
	}
	lo, hi := r.area.sliceRange(i, len(cells))
	return cells[lo:hi]
}

// text returns the text of row i when it is a scrollback row whose cells
// all hold one byte and are one column wide (cvt.ScrollbackSnapshot.Text):
// one byte per cell, NUL for an empty cell. styled reports whether some
// cell has a style or a hyperlink.
func (r *rows) text(i int) (text string, styled, ok bool) {
	if r.area != nil {
		i += r.area.start.y
	}
	if i < r.first() {
		text, styled, ok = r.sb.Text(i)
		lo, hi := r.area.sliceRange(i, len(text))
		return text[lo:hi], styled, ok
	}
	return "", false, false
}

// capture is what Format reads from the emulator while holding its lock;
// the rendering happens after the lock is let go (TERM-FORMAT-008).
type capture struct {
	width int
	rows  rows
	// head and tail are the vt extras before and after the rows.
	head, tail string
}

// capture snapshots the scrollback (main screen only), copies the screen
// and renders the vt extras. Called with t.mu held.
func (t *cvtTerm) capture(o FormatOptions) capture {
	c := capture{width: t.e.Width()}
	if !t.e.IsAltScreen() {
		c.rows.sb = t.e.Scrollback().Snapshot()
	}
	h := t.e.Height()
	c.rows.screen = make([][]uv.Cell, h)
	c.rows.wraps = make([]cvt.Wrap, h)
	for y := 0; y < h; y++ {
		c.rows.screen[y] = t.screenRow(y)
		c.rows.wraps[y] = t.e.LineWrap(y)
	}
	if o.Format == FormatVT {
		c.head, c.tail = t.vtExtras(o)
	}
	return c
}

// screenRow copies row y of the screen. Called with t.mu held.
func (t *cvtTerm) screenRow(y int) []uv.Cell {
	width := t.e.Width()
	cells := make([]uv.Cell, width)
	for x := 0; x < width; x++ {
		if c := t.e.CellAt(x, y); c != nil {
			cells[x] = *c
		} else {
			cells[x] = uv.EmptyCell
		}
	}
	return cells
}

// textEnd is the column after the last cell a program wrote in cells: blank
// cells after it are not part of the text (TERM-FORMAT-004).
func textEnd(cells []uv.Cell) int {
	n := len(cells)
	for n > 0 {
		c := &cells[n-1]
		if cvt.IsText(c) || (c.Content == "" && c.Width == 0 && n >= 2 && cvt.IsText(&cells[n-2])) {
			break
		}
		n--
	}
	return n
}

// styledEnd is textEnd, extended over blank cells that still show a style,
// such as a background left by an erase. The vt format repaints those.
func styledEnd(cells []uv.Cell) int {
	n := len(cells)
	for n > 0 {
		c := &cells[n-1]
		if cvt.IsText(c) || !c.Style.IsZero() || c.Content == "" {
			break
		}
		n--
	}
	return max(n, textEnd(cells))
}

// layout says how rows become lines of output. Under unwrap, rows joined by
// soft wraps form one line, and every row but the last contributes all its
// columns (TERM-FORMAT-003). end gives the cells a row shows otherwise. Only
// the first n rows are shown.
type layout struct {
	rows   *rows
	n      int
	width  int
	unwrap bool
	end    func([]uv.Cell) int
	// styled is set when the output shows styles and hyperlinks.
	styled bool
}

func newLayout(r *rows, width int, unwrap bool, end func([]uv.Cell) int, styled bool) layout {
	return layout{r, r.len(), width, unwrap, end, styled}
}

// joined reports whether row i continues on the next row of the same line.
func (l layout) joined(i int) bool {
	return l.unwrap && l.rows.wrap(i) != cvt.NoWrap && i+1 < l.n
}

// shown returns the number of cells of row i, n long, that are shown when
// the row continues on the next.
func (l layout) shown(i, n int) int {
	// A scrollback row may already be stored without the spacer.
	w := l.width
	if l.rows.wrap(i) == cvt.SoftWrapSpacer {
		w--
	}
	return max(0, min(w, n))
}

// cells returns the cells row i shows, valid until the next call.
func (l layout) cells(i int) []uv.Cell {
	cells := l.rows.cells(i)
	if !l.joined(i) {
		return cells[:l.end(cells)]
	}
	return cells[:l.shown(i, len(cells))]
}

// rowView is what a row shows: its cells, or its text when that is all the
// output needs (rows.text: the row has no style or hyperlink, or the output
// shows none), which saves unpacking it.
type rowView struct {
	cells []uv.Cell
	text  string
	plain bool
}

// view returns what row i shows. Its cells are valid until the next call.
func (l layout) view(i int) rowView {
	t, styled, ok := l.rows.text(i)
	if !ok || (styled && l.styled) {
		return rowView{cells: l.cells(i)}
	}
	if l.joined(i) {
		return rowView{text: t[:l.shown(i, len(t))], plain: true}
	}
	// Empty cells are not text, nor styled when the output shows styles:
	// both ends are the last text.
	return rowView{text: strings.TrimRight(t, "\x00"), plain: true}
}

// line reads the rows of one line of output in turn.
type line struct {
	l          layout
	next, last int
}

// row returns what the next row of the line shows, valid until the next
// call, or false after the last row.
func (ln *line) row() (rowView, bool) {
	if ln.next > ln.last {
		return rowView{}, false
	}
	ln.next++
	return ln.l.view(ln.next - 1), true
}

// cellRow is row, as cells.
func (ln *line) cellRow() ([]uv.Cell, bool) {
	if ln.next > ln.last {
		return nil, false
	}
	ln.next++
	return ln.l.cells(ln.next - 1), true
}

// plain reports whether every row of the line has its text in view.
func (ln *line) plain() bool {
	for i := ln.next; i <= ln.last; i++ {
		if _, styled, ok := ln.l.rows.text(i); !ok || (styled && ln.l.styled) {
			return false
		}
	}
	return true
}

// each calls f with each line in turn, until f returns false.
func (l layout) each(f func(ln *line) bool) {
	ln := &line{l: l}
	for i := 0; i < l.n; {
		j := i
		for l.joined(j) {
			j++
		}
		ln.next, ln.last = i, j
		if !f(ln) {
			return
		}
		i = j + 1
	}
}

// dropBlankTail leaves out the lines without text at the end; with styled,
// a blank cell that shows a style (an erase's background) counts as text.
func (l layout) dropBlankTail(styled bool) layout {
	// Unless styled, only which cells are text matters, not their styles.
	tl := l
	tl.styled = styled
	for i := l.n - 1; i >= 0; {
		start := i
		for start > 0 && l.joined(start-1) {
			start--
		}
		for k := start; k <= i; k++ {
			v := tl.view(k)
			if v.plain {
				// Every byte but a NUL is text.
				if strings.Trim(v.text, "\x00") != "" {
					l.n = i + 1
					return l
				}
				continue
			}
			for j := range v.cells {
				if cvt.IsText(&v.cells[j]) || (styled && !v.cells[j].Style.IsZero()) {
					l.n = i + 1
					return l
				}
			}
		}
		i = start - 1
	}
	l.n = 0
	return l
}

// Format implements TERM-FORMAT-001, TERM-FORMAT-005, TERM-FORMAT-006 and
// TERM-FORMAT-008: the emulator is read under its lock, and the lines are
// rendered one at a time after it is let go, straight into the output,
// which stops at the limit.
func (t *cvtTerm) Format(o FormatOptions) (string, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = MaxFormatBytes
	}
	t.mu.Lock()
	c := t.capture(o)
	var err error
	if o.Area != nil {
		pos := t.e.CursorPosition()
		c.rows.area, err = o.Area.resolve(c.width, len(c.rows.screen), c.rows.first(), pos.X, pos.Y)
	}
	t.mu.Unlock()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var ok bool
	switch o.Format {
	case FormatHTML:
		l := newLayout(&c.rows, c.width, o.Unwrap, textEnd, true).dropBlankTail(false)
		ok = renderHTML(&b, l, limit)
	case FormatVT:
		b.WriteString(c.head)
		l := newLayout(&c.rows, c.width, o.Unwrap, styledEnd, true)
		if o.Trim {
			l = l.dropBlankTail(true) // empty rows at the end are left out (TERM-FORMAT-006)
		}
		ok = renderVT(&b, l, limit)
		b.WriteString(c.tail)
	default:
		l := newLayout(&c.rows, c.width, o.Unwrap, textEnd, false).dropBlankTail(false)
		ok = renderText(&b, l, o.Trim, limit)
	}
	if !ok || b.Len() > limit {
		return "", ErrTooLarge
	}
	return b.String(), nil
}

// renderText writes the text format: each line's written cells as they
// are and its blank cells as spaces; with trim, the spaces that end a line
// are left out. It returns false once the output passes limit.
func renderText(b *strings.Builder, l layout, trim bool, limit int) bool {
	first, ok := true, true
	l.each(func(ln *line) bool {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		// spaces holds back the spaces that may end the line.
		spaces := 0
		for v, more := ln.row(); more; v, more = ln.row() {
			if v.plain {
				spaces = plainText(b, v.text, trim, spaces)
				if !fits(b, limit) {
					ok = false
					return false
				}
				continue
			}
			cells := v.cells
			for j := range cells {
				c := &cells[j]
				s := " "
				switch {
				case c.Content == "" && c.Width == 0:
					// The second half of a wide character.
					continue
				case cvt.IsText(c):
					s = c.Content
				}
				if !trim {
					b.WriteString(s)
					continue
				}
				kept := strings.TrimRight(s, " ")
				if kept == "" {
					spaces += len(s)
					continue
				}
				writeSpaces(b, spaces)
				b.WriteString(kept)
				spaces = len(s) - len(kept)
			}
			if !fits(b, limit) {
				ok = false
				return false
			}
		}
		return true
	})
	return ok
}

// plainText is renderText for the text of a plain row: an empty cell (NUL)
// is a space. With trim, spaces holds back the spaces that may end the
// line; the new count is returned.
func plainText(b *strings.Builder, text string, trim bool, spaces int) int {
	if !trim {
		for text != "" {
			k := strings.IndexByte(text, 0)
			if k < 0 {
				b.WriteString(text)
				break
			}
			b.WriteString(text[:k])
			b.WriteByte(' ')
			text = text[k+1:]
		}
		return 0
	}
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case 0, ' ':
			spaces++
		default:
			writeSpaces(b, spaces)
			spaces = 0
			b.WriteByte(c)
		}
	}
	return spaces
}

// growSlack is the room the output keeps ahead of what is written.
const growSlack = 64 << 10

// fits reports whether the output is still within limit. It also grows the
// builder before it fills: Grow doubles it, where appending to a large
// buffer grows it by a quarter at a time and allocates several times the
// output in all.
func fits(b *strings.Builder, limit int) bool {
	if b.Len() > limit {
		return false
	}
	if b.Cap()-b.Len() < growSlack {
		b.Grow(growSlack)
	}
	return true
}

func writeSpaces(b *strings.Builder, n int) {
	for ; n > 0; n-- {
		b.WriteByte(' ')
	}
}

// ---- html (TERM-FORMAT-005) ----------------------------------------------

// renderHTML writes the html format. It returns false once the output
// passes limit.
func renderHTML(b *strings.Builder, l layout, limit int) bool {
	b.WriteString(`<div style="font-family: monospace; white-space: pre;">`)
	first, ok := true, true
	l.each(func(ln *line) bool {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		open := false
		var cur uv.Style
		for v, more := ln.row(); more; v, more = ln.row() {
			if v.plain {
				// No style: what a styled row before left open ends.
				var zero uv.Style
				if v.text != "" && !zero.Equal(&cur) {
					if open {
						b.WriteString("</div>")
						open = false
					}
					cur = zero
				}
				plainHTML(b, v.text)
				if !fits(b, limit) {
					ok = false
					return false
				}
				continue
			}
			cells := v.cells
			for j := range cells {
				c := &cells[j]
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
						writeHTMLStyle(b, st)
						b.WriteString(`">`)
						open = true
					}
					cur = st
				}
				if cvt.IsText(c) {
					htmlEscape(b, c.Content)
				} else {
					b.WriteByte(' ')
				}
			}
			if !fits(b, limit) {
				ok = false
				return false
			}
		}
		if open {
			b.WriteString("</div>")
		}
		return true
	})
	b.WriteString("</div>")
	return ok
}

// plainHTML is renderHTML for the text of a plain row, whose cells hold
// one byte each: an empty cell (NUL) is a space, and a byte that is not
// ASCII, which is a cell of its own, is not valid UTF-8.
func plainHTML(b *strings.Builder, text string) {
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == 0:
			b.WriteByte(' ')
		case c >= 0x80:
			b.WriteString("&#65533;")
		case c == '&', c == '<', c == '>', c == '"', c == '\'':
			htmlEscape(b, text[i:i+1])
		default:
			b.WriteByte(c)
		}
	}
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
			b.WriteString("&#")
			writeInt(b, int(r))
			b.WriteByte(';')
		}
	}
}

// writeInt writes n in decimal without allocating.
func writeInt(b *strings.Builder, n int) {
	var buf [20]byte
	b.Write(strconv.AppendInt(buf[:0], int64(n), 10))
}

func writeHTMLColor(b *strings.Builder, c color.Color) {
	if i, ok := paletteIndex(c); ok {
		b.WriteString("var(--vt-palette-")
		writeInt(b, i)
		b.WriteByte(')')
		return
	}
	r, g, bl := rgb8(c)
	b.WriteString("rgb(")
	writeInt(b, int(r))
	b.WriteString(", ")
	writeInt(b, int(g))
	b.WriteString(", ")
	writeInt(b, int(bl))
	b.WriteByte(')')
}

// writeHTMLStyle writes a style as CSS declarations, in a fixed order.
func writeHTMLStyle(b *strings.Builder, s uv.Style) {
	for _, c := range []struct {
		name string
		c    color.Color
	}{{"color: ", s.Fg}, {"background-color: ", s.Bg}, {"text-decoration-color: ", s.UnderlineColor}} {
		if c.c != nil {
			b.WriteString(c.name)
			writeHTMLColor(b, c.c)
			b.WriteByte(';')
		}
	}
	deco := false
	for _, d := range []struct {
		on   bool
		name string
	}{
		{s.Underline != uv.UnderlineNone, "underline"},
		{s.Attrs&uv.AttrStrikethrough != 0, "line-through"},
		{s.Attrs&(uv.AttrBlink|uv.AttrRapidBlink) != 0, "blink"},
	} {
		if !d.on {
			continue
		}
		if deco {
			b.WriteByte(' ')
		} else {
			b.WriteString("text-decoration-line: ")
			deco = true
		}
		b.WriteString(d.name)
	}
	if deco {
		b.WriteByte(';')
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

// sgrAttrs are the SGR codes of the attributes, in the order they are
// written.
var sgrAttrs = []struct {
	bit  uint8
	code string
}{
	{uv.AttrBold, "\x1b[1m"}, {uv.AttrFaint, "\x1b[2m"}, {uv.AttrItalic, "\x1b[3m"}, {uv.AttrBlink, "\x1b[5m"},
	{uv.AttrRapidBlink, "\x1b[6m"}, {uv.AttrReverse, "\x1b[7m"}, {uv.AttrConceal, "\x1b[8m"}, {uv.AttrStrikethrough, "\x1b[9m"},
}

// writeSGR writes a style as SGR sequences: a reset, then one sequence per
// attribute and color.
func writeSGR(b *strings.Builder, s uv.Style) {
	b.WriteString("\x1b[0m")
	if s.IsZero() {
		return
	}
	for _, a := range sgrAttrs {
		if s.Attrs&a.bit != 0 {
			b.WriteString(a.code)
		}
	}
	switch s.Underline {
	case uv.UnderlineNone:
	case uv.UnderlineSingle:
		b.WriteString("\x1b[4m")
	default:
		b.WriteString("\x1b[4:")
		writeInt(b, int(s.Underline))
		b.WriteByte('m')
	}
	for _, c := range []struct {
		c    color.Color
		base string
	}{{s.Fg, "\x1b[38;"}, {s.Bg, "\x1b[48;"}, {s.UnderlineColor, "\x1b[58;"}} {
		if c.c == nil {
			continue
		}
		b.WriteString(c.base)
		if i, ok := paletteIndex(c.c); ok {
			b.WriteString("5;")
			writeInt(b, i)
		} else {
			r, g, bl := rgb8(c.c)
			b.WriteString("2;")
			writeInt(b, int(r))
			b.WriteByte(';')
			writeInt(b, int(g))
			b.WriteByte(';')
			writeInt(b, int(bl))
		}
		b.WriteByte('m')
	}
}

func osc8(l uv.Link) string {
	return "\x1b]8;" + l.Params + ";" + l.URL + "\x1b\\"
}

func writeOSC8(b *strings.Builder, l uv.Link) {
	b.WriteString("\x1b]8;")
	b.WriteString(l.Params)
	b.WriteByte(';')
	b.WriteString(l.URL)
	b.WriteString("\x1b\\")
}

// cellRun reads the cells of a line's rows as one sequence, one row at a
// time. Indexes must not go down between calls, and a cell is valid only
// until a call reads the next row.
type cellRun struct {
	next func() ([]uv.Cell, bool)
	cur  []uv.Cell
	base int
	done bool
}

// rowRun returns a cellRun of the rows of ln.
func rowRun(ln *line) *cellRun {
	return &cellRun{next: ln.cellRow}
}

// oneRun returns a cellRun of cells.
func oneRun(cells []uv.Cell) *cellRun {
	return &cellRun{cur: cells, done: true}
}

// at returns cell i, or nil past the last.
func (c *cellRun) at(i int) *uv.Cell {
	for i-c.base >= len(c.cur) {
		if c.done {
			return nil
		}
		c.base += len(c.cur)
		c.cur, c.done = nil, true
		if row, ok := c.next(); ok {
			c.cur, c.done = row, false
		}
	}
	return &c.cur[i-c.base]
}

// vtLine renders the cells of one line: text as it is, runs of blank cells
// as cursor moves, erased with their background when they have one.
func vtLine(b *strings.Builder, cells *cellRun) {
	var cur uv.Style
	var link uv.Link
	for i := 0; ; {
		c := cells.at(i)
		if c == nil {
			break
		}
		if c.Content == "" && c.Width == 0 {
			i++
			continue
		}
		if !cvt.IsText(c) {
			// Reading on may move to the next row: keep the style.
			st := c.Style
			j := i
			for {
				d := cells.at(j)
				if d == nil || cvt.IsText(d) || d.Content == "" || !d.Style.Equal(&st) {
					break
				}
				j++
			}
			run := j - i
			if !st.IsZero() {
				if !st.Equal(&cur) {
					writeSGR(b, st)
					cur = st
				}
				b.WriteString("\x1b[")
				writeInt(b, run)
				b.WriteByte('X')
			}
			b.WriteString("\x1b[")
			writeInt(b, run)
			b.WriteByte('C')
			i = j
			continue
		}
		if l := cvt.CellLink(c); l != link {
			writeOSC8(b, l)
			link = l
		}
		if !c.Style.Equal(&cur) {
			writeSGR(b, c.Style)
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

// plainVTLine is vtLine for a line whose rows are all plain: text as it is,
// and each run of empty cells (NUL), which have no style, as a cursor move.
func plainVTLine(b *strings.Builder, ln *line) {
	blanks := 0
	for v, more := ln.row(); more; v, more = ln.row() {
		text := v.text
		for text != "" {
			k := 0
			for k < len(text) && text[k] == 0 {
				k++
			}
			blanks += k
			text = text[k:]
			if text == "" {
				break
			}
			if blanks > 0 {
				b.WriteString("\x1b[")
				writeInt(b, blanks)
				b.WriteByte('C')
				blanks = 0
			}
			k = strings.IndexByte(text, 0)
			if k < 0 {
				k = len(text)
			}
			b.WriteString(text[:k])
			text = text[k:]
		}
	}
	if blanks > 0 {
		b.WriteString("\x1b[")
		writeInt(b, blanks)
		b.WriteByte('C')
	}
}

// renderVT writes the rows of the vt format. It returns false once the
// output passes limit.
func renderVT(b *strings.Builder, l layout, limit int) bool {
	first, ok := true, true
	l.each(func(ln *line) bool {
		if !first {
			b.WriteString("\r\n")
		}
		first = false
		if ln.plain() {
			plainVTLine(b, ln)
		} else {
			vtLine(b, rowRun(ln))
		}
		if !fits(b, limit) {
			ok = false
			return false
		}
		return true
	})
	return ok
}

// vtExtras renders the extras the vt format writes before and after the
// rows (TERM-FORMAT-007). Called with t.mu held.
func (t *cvtTerm) vtExtras(o FormatOptions) (head, tail string) {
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
	head = b.String()
	b.Reset()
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
		writeSGR(&b, t.e.CursorPen())
	}
	if x&ExtraHyperlink != 0 {
		if l := t.e.CursorLink(); l.URL != "" {
			b.WriteString(osc8(l))
		}
	}
	if x&ExtraCharsets != 0 {
		// Each set a program designated, ASCII included, then the sets
		// invoked into GL and GR when they are not the defaults (G0, G2).
		g, gl, gr := t.e.Charsets()
		for i, c := range g {
			if c != 0 {
				b.WriteString("\x1b" + "()*+"[i:i+1] + string(c))
			}
		}
		b.WriteString([]string{"", "\x0e", "\x1bn", "\x1bo"}[gl&3])
		b.WriteString([]string{"", "\x1b~", "", "\x1b|"}[gr&3])
	}
	return head, b.String()
}

// snapshotRows renders the screen for a client that attaches
// (DATA-TERM-002): each row placed absolutely, so a full-width row cannot
// wrap into the next one. Called with t.mu held.
func (t *cvtTerm) snapshotRows(b *strings.Builder) {
	for y := 0; y < t.e.Height(); y++ {
		cells := t.screenRow(y)
		n := styledEnd(cells)
		if n == 0 {
			continue
		}
		b.WriteString("\x1b[" + strconv.Itoa(y+1) + ";1H")
		vtLine(b, oneRun(cells[:n]))
	}
}

// clearBytes is the clear method's sequence for a cursor at column x and
// row y (from 0, from the screen's top): home, delete y lines, back to the
// column, erase the scrollback. A scrolling region and origin mode the
// program set are left as they are and act on the sequence as on any other
// output, as in the reference (TERM-CLEAR-001, observed).
func clearBytes(x, y int) []byte {
	var b strings.Builder
	if y > 0 {
		// Down and back up by the same count ends on the region's top
		// row when the cursor started at or below it, else on row 1, as
		// a cursor-up from where it was would (observed).
		fmt.Fprintf(&b, "\x1b[H\x1b[%dM\x1b[%dB\x1b[%dA\x1b[%dG\x1b[3J", y, y, y, x+1)
		return []byte(b.String())
	}
	fmt.Fprintf(&b, "\x1b[1;%dH\x1b[3J", x+1)
	return []byte(b.String())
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
	return clearBytes(p.X, p.Y)
}
