package cvt

// This file was added by the nemo authors (2026); see the patch notes in
// wrap.go. It tells printed spaces from cells nothing was written to, and
// exposes state that nemo's capture formats read.

import (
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
// special graphics set, 'A' for the UK set) and the sets invoked into GL and
// GR.
func (e *Emulator) Charsets() (g [4]byte, gl, gr int) {
	for i, cs := range e.charsets {
		switch {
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
