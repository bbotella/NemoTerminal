package cvt

// This file was added by the nemo authors (2026); see the patch notes in
// wrap.go. It tells printed spaces from cells nothing was written to, and
// exposes state that nemo's capture formats read.

import (
	"fmt"
	"image/color"
	"io"
	"sort"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// textMark is the hyperlink parameter a printed space carries when it has no
// hyperlink of its own. A printed space is otherwise identical to an empty
// cell, and the two must differ: a space a program wrote is part of the text,
// while an empty cell (never written, or erased) is not. OSC 8 parameters
// cannot hold a NUL, so no program can set this value.
const textMark = "\x00text"

// markText marks c as written when it is a space with no hyperlink.
func markText(c *uv.Cell, link uv.Link) {
	if c.Content == " " && link.URL == "" {
		c.Link.Params = textMark
	} else {
		c.Link = link
	}
}

// IsText reports whether a program wrote the cell: it holds a character,
// a printed space included. An empty or erased cell is not text, whatever
// its background. The second half of a wide character is not text either.
func IsText(c *uv.Cell) bool {
	if c == nil || c.Content == "" {
		return false
	}
	if c.Content != " " {
		return true
	}
	return c.Link.Params == textMark || c.Link.URL != ""
}

// CellLink returns the cell's hyperlink, without the mark of a printed
// space.
func CellLink(c *uv.Cell) uv.Link {
	if c == nil || c.Link.Params == textMark {
		return uv.Link{}
	}
	return c.Link
}

// ModeState reports how mode is set: ok is false when no program has set it
// and it has no default here.
func (e *Emulator) ModeState(mode ansi.Mode) (set, ok bool) {
	s, ok := e.modes[mode]
	return s.IsSet(), ok
}

// TabStops returns the columns that hold a tab stop.
func (e *Emulator) TabStops() []int {
	var out []int
	for x := 0; x < e.Width(); x++ {
		if e.tabstops.IsStop(x) {
			out = append(out, x)
		}
	}
	return out
}

// ScrollRegion returns the top and bottom rows of the scrolling region, both
// included, counted from 0.
func (e *Emulator) ScrollRegion() (top, bottom int) {
	r := e.scr.scroll
	return r.Min.Y, r.Max.Y - 1
}

// CursorPen returns the style printed characters get.
func (e *Emulator) CursorPen() uv.Style { return e.scr.cursorPen() }

// CursorLink returns the hyperlink printed characters get.
func (e *Emulator) CursorLink() uv.Link { return e.scr.cursorLink() }

// Charsets returns the designation of G0 to G3 ('B' for ASCII, '0' for the
// special graphics set, 'A' for the UK set, 0 for a set no program
// designated since the last reset) and the sets invoked into GL and GR.
func (e *Emulator) Charsets() (g [4]byte, gl, gr int) {
	for i, cs := range e.charsets {
		switch {
		case !e.designated[i]:
			g[i] = 0
		case cs == nil:
			g[i] = 'B'
		case len(cs) == len(UK) && cs['$'] == UK['$']:
			g[i] = 'A'
		default:
			g[i] = '0'
		}
	}
	return g, e.gl, e.gr
}

// SetModes lists the modes that are set, sorted ANSI modes first.
func (e *Emulator) SetModes() []ansi.Mode {
	var out []ansi.Mode
	for m, s := range e.modes {
		if s.IsSet() {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		_, ai := out[i].(ansi.ANSIMode)
		_, aj := out[j].(ansi.ANSIMode)
		if ai != aj {
			return ai
		}
		return out[i].Mode() < out[j].Mode()
	})
	return out
}

// Reply sends s to the program as the terminal's answer, in order with the
// emulator's own replies. Call it only from a handler, during Write.
func (e *Emulator) Reply(s string) {
	_, _ = io.WriteString(e.pw, s)
}

// SetDefaultColors sets the default foreground, background and cursor
// colors. Unlike the single setters it keeps nil, which means no default:
// a query for that color then goes unanswered.
func (e *Emulator) SetDefaultColors(fg, bg, cur color.Color) {
	e.defaultFg, e.defaultBg, e.defaultCur = fg, bg, cur
}

// CheckState reports the first inconsistency it finds in the emulator's
// bookkeeping, or nil. The main screen and the current one (the alternate
// screen is sized when it is entered) must have a Width×Height buffer with
// rows of Width cells, one wrap state per row and one used bound per row,
// never negative (it may pass Width: a wide character in the last column
// marks its second half, and readers cut the bound to Width). The cursor
// must be on the screen, and the scrollback must hold no more lines than its
// limit, each with a wrap state, and (past its newest line) no more bytes
// than its limit. It is meant for tests and fuzzing.
func (e *Emulator) CheckState() error {
	w, h := e.Width(), e.Height()
	for i := range e.scrs {
		s := &e.scrs[i]
		if i > 0 && s != e.scr {
			continue
		}
		if s.buf.Width() != w || s.buf.Height() != h || len(s.buf.Lines) != h {
			return fmt.Errorf("screen %d buffer is %dx%d (%d rows), want %dx%d", i, s.buf.Width(), s.buf.Height(), len(s.buf.Lines), w, h)
		}
		if len(s.wrap) != h || len(s.used) != h {
			return fmt.Errorf("screen %d has %d wrap states and %d used bounds for %d rows", i, len(s.wrap), len(s.used), h)
		}
		for y, line := range s.buf.Lines {
			if len(line) != w {
				return fmt.Errorf("screen %d row %d has %d cells, want %d", i, y, len(line), w)
			}
			if s.used[y] < 0 {
				return fmt.Errorf("screen %d row %d used bound %d is negative", i, y, s.used[y])
			}
		}
	}
	if p := e.scr.cur.Position; p.X < 0 || p.X >= w || p.Y < 0 || p.Y >= h {
		return fmt.Errorf("cursor at %v outside %dx%d", p, w, h)
	}
	if sb := e.Scrollback(); sb != nil {
		if sb.Len() > sb.MaxLines() {
			return fmt.Errorf("scrollback holds %d lines, limit %d", sb.Len(), sb.MaxLines())
		}
		if len(sb.wraps) != len(sb.rows) || sb.n > len(sb.rows) {
			return fmt.Errorf("scrollback has %d wrap states and %d lines in room for %d", len(sb.wraps), sb.n, len(sb.rows))
		}
		size := 0
		holders := map[*pen]int32{}
		for i := range sb.n {
			r := sb.row(i)
			size += r.size()
			if r.x != nil {
				for _, p := range r.x.pens {
					if holders[p]++; holders[p] == 1 {
						size += p.bytes()
					}
				}
			}
		}
		for p, n := range holders {
			if p.refs != n {
				return fmt.Errorf("a pen held by %d lines counts %d", n, p.refs)
			}
		}
		if size != sb.bytes {
			return fmt.Errorf("scrollback counts %d bytes, its lines take %d", sb.bytes, size)
		}
		if sb.n > 1 && size > sb.maxBytes {
			return fmt.Errorf("scrollback takes %d bytes, limit %d", size, sb.maxBytes)
		}
	}
	return nil
}

// ClearTouched forgets which lines of the current screen changed, so that
// Touched reports only what changes after it (nemo's terminal UI reads
// the screen this way).
func (e *Emulator) ClearTouched() { e.scr.ClearTouched() }

// IsWrittenSpace reports whether c is a space a program printed, which
// carries an internal mark in its link parameters. Code that shows cells
// drops the mark.
func IsWrittenSpace(c *uv.Cell) bool { return c.Link.URL == "" && c.Link.Params == textMark }

// SetCellSize sets the size of a cell in pixels, for size reports; it is
// 8×16 until set (nemo patch).
func (e *Emulator) SetCellSize(w, h int) {
	e.cellW, e.cellH = w, h
}

// CellSize is the size of a cell in pixels (nemo patch).
func (e *Emulator) CellSize() (w, h int) {
	if e.cellW <= 0 || e.cellH <= 0 {
		return 8, 16
	}
	return e.cellW, e.cellH
}

// inBandResize is the in-band size report (mode 2048), with the text area
// in pixels (nemo patch: cvt sent 0 for both).
func (e *Emulator) inBandResize() string {
	w, h := e.CellSize()
	return ansi.InBandResize(e.Height(), e.Width(), e.Height()*h, e.Width()*w)
}
