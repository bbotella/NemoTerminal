// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// engines lists the engines this build has.
func viewEngines() []string {
	var out []string
	for _, e := range KnownEngines {
		if Available(e) {
			out = append(out, e)
		}
	}
	return out
}

// grab runs View and returns the rows it gave, copied, by row number.
func grab(term Terminal, all bool) (map[int][]Cell, Cursor) {
	rows := map[int][]Cell{}
	cur := ViewOf(term).View(all, func(y int, row []Cell) {
		rows[y] = append([]Cell(nil), row...)
	})
	return rows, cur
}

func rowText(row []Cell) string {
	var b strings.Builder
	for _, c := range row {
		if c.Width == 0 {
			continue
		}
		b.WriteString(c.Content)
	}
	return strings.TrimRight(b.String(), " ")
}

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	r1, g1, b1, a1 := a.RGBA()
	r2, g2, b2, a2 := b.RGBA()
	return r1 == r2 && g1 == g2 && b1 == b2 && a1 == a2
}

// covers: TUI-RENDER-001
func TestViewCells(t *testing.T) {
	for _, eng := range viewEngines() {
		t.Run(eng, func(t *testing.T) {
			term := New(Options{Cols: 12, Rows: 4, Engine: eng})
			defer term.Close()
			term.Write([]byte("plain\r\n\x1b[1;31mbold\x1b[0m \x1b[38;5;200mx\x1b[38;2;1;2;3my\x1b[0m\r\n\x1b[4:3mcurl\x1b[0m 世\r\nab"))
			rows, cur := grab(term, false)
			if len(rows) != 4 {
				t.Fatalf("first View gave %d rows, want all 4", len(rows))
			}
			for y, want := range []string{"plain", "bold xy", "curl 世", "ab"} {
				if got := rowText(rows[y]); got != want {
					t.Errorf("row %d = %q, want %q", y, got, want)
				}
				if len(rows[y]) != 12 {
					t.Errorf("row %d has %d cells, want 12", y, len(rows[y]))
				}
			}
			b := rows[1][0]
			if b.Style.Attrs&uv.AttrBold == 0 || !sameColor(b.Style.Fg, ansi.BasicColor(1)) {
				t.Errorf("bold red cell: %+v", b.Style)
			}
			if c := rows[1][5]; !sameColor(c.Style.Fg, ansi.IndexedColor(200)) {
				t.Errorf("256-colour cell fg = %v", c.Style.Fg)
			}
			if c := rows[1][6]; !sameColor(c.Style.Fg, color.RGBA{1, 2, 3, 255}) {
				t.Errorf("RGB cell fg = %v", c.Style.Fg)
			}
			if c := rows[0][0]; c.Style.Fg != nil || c.Style.Bg != nil || c.Style.Attrs != 0 {
				t.Errorf("plain cell has a style: %+v", c.Style)
			}
			if c := rows[2][0]; c.Style.Underline != uv.UnderlineCurly {
				t.Errorf("curly underline = %v", c.Style.Underline)
			}
			if w := rows[2][5]; w.Content != "世" || w.Width != 2 || rows[2][6].Width != 0 {
				t.Errorf("wide character cells: %+v %+v", w, rows[2][6])
			}
			if c := rows[3][0]; c.Link.URL != "" {
				t.Errorf("cell without a link has %q", c.Link.URL)
			}
			if cur.X != 2 || cur.Y != 3 || !cur.Visible || cur.Shape != CursorBlock {
				t.Errorf("cursor = %+v, want visible block at 2,3", cur)
			}
		})
	}
}

// covers: TUI-RENDER-001
func TestViewHyperlinks(t *testing.T) {
	for _, eng := range viewEngines() {
		t.Run(eng, func(t *testing.T) {
			term := New(Options{Cols: 20, Rows: 2, Engine: eng})
			defer term.Close()
			term.Write([]byte("a \x1b]8;;https://example.com/x\x1b\\link\x1b]8;;\x1b\\ b"))
			rows, _ := grab(term, false)
			for x, want := range []string{"", "", "https://example.com/x", "https://example.com/x", "https://example.com/x", "https://example.com/x", "", ""} {
				if got := rows[0][x].Link.URL; got != want {
					t.Errorf("cell %d (%q) links to %q, want %q", x, rows[0][x].Content, got, want)
				}
			}
		})
	}
}

// covers: TUI-RENDER-001 TUI-RENDER-002
func TestViewDirtyRows(t *testing.T) {
	for _, eng := range viewEngines() {
		t.Run(eng, func(t *testing.T) {
			term := New(Options{Cols: 20, Rows: 10, Engine: eng})
			defer term.Close()
			term.Write([]byte("top\r\n"))
			grab(term, false)
			if rows, _ := grab(term, false); len(rows) != 0 {
				t.Errorf("nothing changed, but View gave rows %v", keys(rows))
			}
			term.Write([]byte("\x1b[6;1Hsixth"))
			rows, cur := grab(term, false)
			if got := rowText(rows[5]); got != "sixth" {
				t.Errorf("changed row 5 = %q (rows given %v)", got, keys(rows))
			}
			if _, ok := rows[9]; ok {
				t.Errorf("untouched row 9 given again (rows %v)", keys(rows))
			}
			if cur.Y != 5 || cur.X != 5 {
				t.Errorf("cursor = %+v", cur)
			}
			if rows, _ := grab(term, true); len(rows) != 10 {
				t.Errorf("View(all) gave %d rows, want 10", len(rows))
			}
			term.Resize(15, 6)
			if rows, _ := grab(term, false); len(rows) != 6 || len(rows[0]) != 15 {
				t.Errorf("after a resize View gave %d rows of %d cells, want 6 of 15", len(rows), len(rows[0]))
			}
			term.Write([]byte("\x1b[?1049h"))
			if rows, _ := grab(term, false); len(rows) != 6 {
				t.Errorf("after switching screens View gave %d rows, want 6", len(rows))
			}
		})
	}
}

// covers: TUI-RENDER-001
func TestViewCursor(t *testing.T) {
	for _, eng := range viewEngines() {
		t.Run(eng, func(t *testing.T) {
			term := New(Options{Cols: 10, Rows: 3, Engine: eng})
			defer term.Close()
			for _, c := range []struct {
				seq   string
				shape CursorShape
				blink bool
			}{{"\x1b[4 q", CursorUnderline, false}, {"\x1b[5 q", CursorBar, true}, {"\x1b[2 q", CursorBlock, false}} {
				term.Write([]byte(c.seq))
				if _, cur := grab(term, false); cur.Shape != c.shape || cur.Blink != c.blink {
					t.Errorf("%q: cursor %+v, want shape %d blink %v", c.seq, cur, c.shape, c.blink)
				}
			}
			term.Write([]byte("\x1b[?25l"))
			if _, cur := grab(term, false); cur.Visible {
				t.Error("hidden cursor reported visible")
			}
		})
	}
}

// Both engines give the same cells for the same output.
//
// covers: TUI-RENDER-001
func TestViewEnginesAgree(t *testing.T) {
	engs := viewEngines()
	if len(engs) < 2 {
		t.Skip("this build has one engine")
	}
	out := "a\x1b[1mb\x1b[22;3mc\x1b[0;7md\x1b[0;9me\x1b[0;2mf\x1b[0m\r\n\x1b[41m  \x1b[0m\x1b[48;5;100mg\x1b[0m é\r\n"
	got := map[string]map[int][]Cell{}
	for _, eng := range engs {
		term := New(Options{Cols: 8, Rows: 3, Engine: eng})
		term.Write([]byte(out))
		got[eng], _ = grab(term, true)
		term.Close()
	}
	a, b := got[engs[0]], got[engs[1]]
	for y := 0; y < 3; y++ {
		for x := 0; x < 8; x++ {
			ca, cb := a[y][x], b[y][x]
			if ca.Content != cb.Content || ca.Width != cb.Width || ca.Style.Attrs != cb.Style.Attrs ||
				!sameColor(ca.Style.Fg, cb.Style.Fg) || !sameColor(ca.Style.Bg, cb.Style.Bg) || ca.Style.Underline != cb.Style.Underline {
				t.Errorf("cell %d,%d: %s %s, %s %s", x, y, engs[0], describeCell(ca), engs[1], describeCell(cb))
			}
		}
	}
}

func describeCell(c Cell) string {
	return fmt.Sprintf("{%q w%d attrs%08b fg%v bg%v ul%d}", c.Content, c.Width, c.Style.Attrs, c.Style.Fg, c.Style.Bg, c.Style.Underline)
}

func keys(m map[int][]Cell) []int {
	var out []int
	for k := range m {
		out = append(out, k)
	}
	return out
}

// covers: TUI-SCROLL-001
func TestScroller(t *testing.T) {
	for _, e := range KnownEngines {
		t.Run(e, func(t *testing.T) {
			term := New(Options{Cols: 12, Rows: 4, ScrollbackLines: 100, Engine: e})
			defer term.Close()
			for i := 1; i <= 10; i++ {
				fmt.Fprintf(term, "line %d\r\n", i)
			}
			term.Write([]byte("$ "))
			s := ScrollerOf(term)
			// Seven rows went into the scrollback; the screen holds 8, 9,
			// 10 and the prompt.
			if n := s.Lines(); n != 11 {
				t.Fatalf("Lines = %d, want 11", n)
			}
			read := func(top, h int) []string {
				var out []string
				s.ViewAt(top, h, func(y int, row []Cell) {
					if y != len(out) || len(row) != 12 {
						t.Fatalf("row %d of %d cells, after %d rows", y, len(row), len(out))
					}
					var b strings.Builder
					for _, c := range row {
						if c.Width > 0 {
							b.WriteString(c.Content)
						}
					}
					out = append(out, strings.TrimRight(b.String(), " "))
				})
				return out
			}
			if got := read(0, 3); strings.Join(got, "|") != "line 1|line 2|line 3" {
				t.Errorf("the top: %q", got)
			}
			if got := read(6, 4); strings.Join(got, "|") != "line 7|line 8|line 9|line 10" {
				t.Errorf("across the edge: %q", got)
			}
			if got := read(9, 5); strings.Join(got, "|") != "line 10|$" {
				t.Errorf("past the end: %q", got)
			}
			// The live view is untouched: it still shows the screen.
			var first string
			ViewOf(term).View(true, func(y int, row []Cell) {
				if y == 0 {
					first = strings.TrimRight(cellText(row), " ")
				}
			})
			if first != "line 8" {
				t.Errorf("View after ViewAt starts with %q", first)
			}
		})
	}
}

func cellText(row []Cell) string {
	var b strings.Builder
	for _, c := range row {
		if c.Width > 0 {
			b.WriteString(c.Content)
		}
	}
	return b.String()
}
