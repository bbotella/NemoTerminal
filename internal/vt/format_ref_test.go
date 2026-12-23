// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

// formatRef is Format as it was when the scrollback's rows were kept as
// cells and read all at once. It serves only as the reference the format
// tests check Format against.

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/third_party/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

// sameAsReference checks that Format renders term as formatRef does, in
// every format and with every option.
func sameAsReference(t *testing.T, term Terminal, extras Extra) {
	t.Helper()
	ct := asCVT(t, term)
	for _, f := range []string{FormatText, FormatHTML, FormatVT} {
		for _, trim := range []bool{false, true} {
			for _, unwrap := range []bool{false, true} {
				for _, limit := range []int{0, 100} {
					o := FormatOptions{Format: f, Trim: trim, Unwrap: unwrap, Extras: extras, Pwd: "p", Limit: limit}
					got, err := term.Format(o)
					want, werr := ct.formatRef(o)
					if got != want || (err == nil) != (werr == nil) {
						t.Fatalf("%+v:\n got %q (%v)\nwant %q (%v)", o, got, err, want, werr)
					}
				}
			}
		}
	}
}

// randomStyledOutput returns program output with text, wide characters,
// graphemes, colors, hyperlinks, cursor moves and erases.
func randomStyledOutput(r *rand.Rand, cols, rows int) string {
	pieces := []string{"a", "bc", " ", "  ", "界", "é", "e\u0301", "👍🏽", "xyz", "\r\n", "\r\n", "\n", "\r", "\t",
		"\x1b[31m", "\x1b[0m", "\x1b[1;4;44m", "\x1b[38;2;1;2;3m", "\x1b[58;5;9m\x1b[4:3m", "\x1b[K", "\x1b[1K",
		"\x1b]8;;http://x\x1b\\", "\x1b]8;id=1;http://y\x1b\\", "\x1b]8;;\x1b\\", "\x1b[J", "\x1b[3J", "\x1b[@", "\x1b[P", "\x1b[2X"}
	var b strings.Builder
	for k := r.IntN(80); k > 0; k-- {
		switch r.IntN(14) {
		case 0:
			fmt.Fprintf(&b, "\x1b[%d;%dH", 1+r.IntN(rows+2), 1+r.IntN(cols+2))
		case 1:
			b.WriteString(strings.Repeat("0123456789", 1+r.IntN(8)))
		default:
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
	}
	return b.String()
}

// Format reads the scrollback's packed rows one at a time and gives the
// same output as rendering them all unpacked.
//
// covers: TERM-FORMAT-001, TERM-FORMAT-003, TERM-FORMAT-005, TERM-FORMAT-006, TERM-FORMAT-008
func TestFormatMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 8))
	for iter := 0; iter < 150; iter++ {
		cols, rows := 1+r.IntN(30), 1+r.IntN(8)
		term := New(Options{Cols: cols, Rows: rows, ScrollbackLines: 1 + r.IntN(60)})
		for step := 0; step < 6; step++ {
			if r.IntN(4) == 0 {
				cols, rows = 1+r.IntN(30), 1+r.IntN(8)
				term.Resize(cols, rows)
			} else {
				term.Write([]byte(randomStyledOutput(r, cols, rows)))
			}
			sameAsReference(t, term, Extra(r.Uint32()))
		}
		term.Close()
	}
}

// rowRef is one row of the scrollback or the screen, as a copy of its
// cells.
type rowRef struct {
	cells []uv.Cell
	wrap  cvt.Wrap
}

// captureRef is what Format reads from the emulator while holding its lock;
// the rendering happens after the lock is let go (TERM-FORMAT-008).
type captureRef struct {
	width int
	rows  []rowRef
	// head and tail are the vt extras before and after the rows.
	head, tail string
}

// captureRef snapshots the scrollback (main screen only), copies the screen
// and renders the vt extras. Called with t.mu held.
func (t *cvtTerm) captureRef(o FormatOptions) captureRef {
	c := captureRef{width: t.e.Width()}
	if !t.e.IsAltScreen() {
		snap := t.e.Scrollback().Snapshot()
		for i := 0; i < snap.Len(); i++ {
			c.rows = append(c.rows, rowRef{snap.Line(i), snap.Wrap(i)})
		}
	}
	for y := 0; y < t.e.Height(); y++ {
		c.rows = append(c.rows, rowRef{t.screenRow(y), t.e.LineWrap(y)})
	}
	if o.Format == FormatVT {
		c.head, c.tail = t.vtExtras(o)
	}
	return c
}

// textEndRef is the column after the last cell a program wrote in r: blank
// cells after it are not part of the text (TERM-FORMAT-004).
func textEndRef(r rowRef) int {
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

// styledEndRef is textEnd, extended over blank cells that still show a style,
// such as a background left by an erase. The vt format repaints those.
func styledEndRef(r rowRef) int {
	n := len(r.cells)
	for n > 0 {
		c := &r.cells[n-1]
		if cvt.IsText(c) || !c.Style.IsZero() || c.Content == "" {
			break
		}
		n--
	}
	return max(n, textEndRef(r))
}

// layoutRef says how rows become lines of output. Under unwrap, rows joined by
// soft wraps form one line, and every row but the last contributes all its
// columns (TERM-FORMAT-003). end gives the cells a row shows otherwise.
type layoutRef struct {
	rows   []rowRef
	width  int
	unwrap bool
	end    func(rowRef) int
}

// joined reports whether row i continues on the next row of the same line.
func (l layoutRef) joined(i int) bool {
	return l.unwrap && l.rows[i].wrap != cvt.NoWrap && i+1 < len(l.rows)
}

// cells returns the cells row i shows.
func (l layoutRef) cells(i int) []uv.Cell {
	r := l.rows[i]
	n := l.end(r)
	if l.joined(i) {
		// A scrollback row may already be stored without the spacer.
		n = l.width
		if r.wrap == cvt.SoftWrapSpacer {
			n--
		}
		n = max(0, min(n, len(r.cells)))
	}
	return r.cells[:min(n, len(r.cells))]
}

// each calls f with the cells of each row of every line in turn, until f
// returns false. The slice f gets is reused for the next line.
func (l layoutRef) each(f func(line [][]uv.Cell) bool) {
	var cur [][]uv.Cell
	for i := range l.rows {
		cur = append(cur, l.cells(i))
		if l.joined(i) {
			continue
		}
		if !f(cur) {
			return
		}
		clear(cur)
		cur = cur[:0]
	}
}

// dropBlankTail leaves out the lines without text at the end; with styled,
// a blank cell that shows a style counts as text.
func (l layoutRef) dropBlankTail(styled bool) layoutRef {
	for i := len(l.rows) - 1; i >= 0; {
		start := i
		for start > 0 && l.joined(start-1) {
			start--
		}
		for k := start; k <= i; k++ {
			cells := l.cells(k)
			for j := range cells {
				if cvt.IsText(&cells[j]) || (styled && !cells[j].Style.IsZero()) {
					l.rows = l.rows[:i+1]
					return l
				}
			}
		}
		i = start - 1
	}
	l.rows = nil
	return l
}

// Format implements TERM-FORMAT-001, TERM-FORMAT-005, TERM-FORMAT-006 and
// TERM-FORMAT-008: the emulator is read under its lock, and the lines are
// rendered one at a time after it is let go, straight into the output,
// which stops at the limit.
func (t *cvtTerm) formatRef(o FormatOptions) (string, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = MaxFormatBytes
	}
	t.mu.Lock()
	c := t.captureRef(o)
	t.mu.Unlock()
	var b strings.Builder
	var ok bool
	switch o.Format {
	case FormatHTML:
		l := layoutRef{c.rows, c.width, o.Unwrap, textEndRef}.dropBlankTail(false)
		ok = renderHTMLRef(&b, l, limit)
	case FormatVT:
		b.WriteString(c.head)
		l := layoutRef{c.rows, c.width, o.Unwrap, styledEndRef}
		if o.Trim {
			l = l.dropBlankTail(true)
		}
		ok = renderVTRef(&b, l, limit)
		b.WriteString(c.tail)
	default:
		l := layoutRef{c.rows, c.width, o.Unwrap, textEndRef}.dropBlankTail(false)
		ok = renderTextRef(&b, l, o.Trim, limit)
	}
	if !ok || b.Len() > limit {
		return "", ErrTooLarge
	}
	return b.String(), nil
}

// renderTextRef writes the text format: each line's written cells as they
// are and its blank cells as spaces; with trim, the spaces that end a line
// are left out. It returns false once the output passes limit.
func renderTextRef(b *strings.Builder, l layoutRef, trim bool, limit int) bool {
	first, ok := true, true
	l.each(func(line [][]uv.Cell) bool {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		// spaces holds back the spaces that may end the line.
		spaces := 0
		for _, cells := range line {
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

// renderHTMLRef writes the html format. It returns false once the output
// passes limit.
func renderHTMLRef(b *strings.Builder, l layoutRef, limit int) bool {
	b.WriteString(`<div style="font-family: monospace; white-space: pre;">`)
	first, ok := true, true
	l.each(func(line [][]uv.Cell) bool {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		open := false
		var cur uv.Style
		for _, cells := range line {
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

// cellRunRef reads the cells of a line's rows as one sequence. Indexes must not
// go down between calls.
type cellRunRef struct {
	rows      [][]uv.Cell
	r, base   int
	remaining int
}

func newCellRunRef(rows [][]uv.Cell) *cellRunRef {
	n := 0
	for _, r := range rows {
		n += len(r)
	}
	return &cellRunRef{rows: rows, remaining: n}
}

// len is the number of cells.
func (c *cellRunRef) len() int { return c.remaining }

// at returns cell i.
func (c *cellRunRef) at(i int) *uv.Cell {
	for i-c.base >= len(c.rows[c.r]) {
		c.base += len(c.rows[c.r])
		c.r++
	}
	return &c.rows[c.r][i-c.base]
}

// vtLineRef renders the cells of one line: text as it is, runs of blank cells
// as cursor moves, erased with their background when they have one.
func vtLineRef(b *strings.Builder, line [][]uv.Cell) {
	var cur uv.Style
	var link uv.Link
	cells := newCellRunRef(line)
	n := cells.len()
	for i := 0; i < n; {
		c := cells.at(i)
		if c.Content == "" && c.Width == 0 {
			i++
			continue
		}
		if !cvt.IsText(c) {
			j := i
			for j < n {
				d := cells.at(j)
				if cvt.IsText(d) || d.Content == "" || !d.Style.Equal(&c.Style) {
					break
				}
				j++
			}
			run := j - i
			if !c.Style.IsZero() {
				if !c.Style.Equal(&cur) {
					writeSGR(b, c.Style)
					cur = c.Style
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

// renderVTRef writes the rows of the vt format. It returns false once the
// output passes limit.
func renderVTRef(b *strings.Builder, l layoutRef, limit int) bool {
	first, ok := true, true
	l.each(func(line [][]uv.Cell) bool {
		if !first {
			b.WriteString("\r\n")
		}
		first = false
		vtLineRef(b, line)
		if !fits(b, limit) {
			ok = false
			return false
		}
		return true
	})
	return ok
}
