// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/vt"
)

// history prints alpha, beta and 100 numbered rows, then, on a line of
// its own read from the pane, more; then echoes what it reads.
const history = `stty -icanon -echo; printf 'alpha\r\nbeta\r\n'; i=1; while [ $i -le 100 ]; do printf 'row %03d\r\n' $i; i=$((i+1)); done; printf 'end\r\n'; exec cat`

var position = regexp.MustCompile(`\+?\[(\d+)/(\d+)\]`)

func (h *harness) position() (string, bool) {
	m := position.FindString(h.text())
	return m, m != ""
}

// covers: TUI-SCROLL-001
func TestScrollMode(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { p, ok := h.position(); return ok && strings.HasPrefix(p, "[0/") })
	// To the top: the first rows.
	h.send("g")
	h.waitText("alpha")
	if p, _ := h.position(); !strings.HasSuffix(p, "]") || strings.HasPrefix(p, "[0/") {
		t.Errorf("at the top: %q", p)
	}
	// Keys do not reach the program while the mode is on.
	h.send("x")
	// A page down, then to the bottom, and past it: the live screen.
	h.send("\x1b[6~")
	h.waitFor("a page down", func(s string) bool { return !strings.Contains(s, "alpha") })
	h.send("G")
	h.waitFor("the bottom", func(string) bool { p, _ := h.position(); return strings.HasPrefix(p, "[0/") })
	h.send("j")
	h.waitFor("the live screen", func(string) bool { _, ok := h.position(); return !ok })
	h.send("y\r")
	h.waitFor("the echo", func(s string) bool { return strings.Contains(s, "y") })
	if strings.Contains(h.text(), "x") {
		t.Error("a key typed in scroll mode reached the program")
	}
}

// Output that arrives during the mode shows when it ends, and is marked.
//
// covers: TUI-SCROLL-001
func TestScrollModeLiveOutput(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	// Another client types into the pane; cat echoes it.
	var bl struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	h.call("session.list_blocks", map[string]any{"session_id": h.sid}, &bl)
	h.call("block.method", map[string]any{"session_id": h.sid, "block_id": bl.Blocks[0].BlockID, "method": "write",
		"args": map[string]any{"data": "late output\n"}}, nil)
	h.waitFor("the mark", func(string) bool { p, _ := h.position(); return strings.HasPrefix(p, "+[") })
	if strings.Contains(h.text(), "late output") {
		t.Error("output showed in the frozen view")
	}
	h.send("q")
	h.waitText("late output")
}

// covers: TUI-SCROLL-002
func TestScrollSearch(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	h.send("?")
	h.waitText("Search up")
	h.send("row 012\r")
	h.waitText("row 012")
	h.waitFor("the prompt to close", func(s string) bool { return !strings.Contains(s, "Search up") })
	// Smart case: lower case finds upper case too; n goes on in the same
	// direction, wrapping round.
	h.send("?ALPHA\r")
	h.waitText("not found: ALPHA")
	h.send("?alpha\r")
	h.waitText("alpha")
	h.send("n")
	h.waitText("alpha") // the only match: n stays on it
}

// covers: TUI-COPY-001
func TestScrollCopyPaste(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	// Select the first two rows by line and copy them.
	h.send("g")
	h.waitText("alpha")
	h.send("Vjy")
	h.waitText("copied 10 characters")
	h.waitFor("the live screen", func(string) bool { _, ok := h.position(); return !ok })
	// ui.paste types them into the pane; cat echoes them.
	h.send(kitty('y'))
	h.waitFor("the paste", func(s string) bool { return strings.Contains(s, "alpha") && strings.Contains(s, "beta") })

	// A block selection takes the same columns of each row.
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	h.send("g/row 010\r")
	h.waitFor("the match", func(s string) bool { return !strings.Contains(s, "Search") })
	h.send("llll\x16jj$y") // to the number, ctrl+v, two rows down, to the end
	h.waitText("copied 11 characters")
}

// covers: TUI-SCROLL-001 TUI-MOUSE-001 TUI-COPY-001
func TestScrollMouse(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	_, l := h.lay()
	p := l.Panes[0]
	cx, cy := p.Rect.X+3, p.Rect.Y+3
	// The wheel up enters scroll mode; down to the bottom leaves it.
	h.send(fmt.Sprintf("\x1b[<64;%d;%dM", cx+1, cy+1))
	h.waitFor("scroll mode", func(string) bool { p, ok := h.position(); return ok && p == "[3/"+p[3:] })
	h.send(fmt.Sprintf("\x1b[<65;%d;%dM\x1b[<65;%d;%dM", cx+1, cy+1, cx+1, cy+1))
	h.waitFor("the live screen", func(string) bool { _, ok := h.position(); return !ok })

	// Dragging across "end" on the live screen selects and copies it.
	row := -1
	for y, line := range strings.Split(h.text(), "\n") {
		if strings.Contains(line, "│end") || strings.HasSuffix(strings.TrimSpace(line), " end") || strings.Contains(line, " end") {
			row = y
		}
	}
	if row < 0 {
		t.Fatalf("no end row:\n%s", h.text())
	}
	x0 := p.Rect.X
	h.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM\x1b[<32;%d;%dM\x1b[<0;%d;%dm", x0+1, row+1, x0+2, row+1, x0+3, row+1, x0+3, row+1))
	h.waitText("copied 3 characters")
	// A triple click selects a row: "row 100", above "end".
	h.send("q")
	click := fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x0+2, row, x0+2, row)
	h.send(click + click + click)
	h.waitText("copied 7 characters")
}

// scrollOver is scroll mode over text, without a UI.
func scrollOver(t *testing.T, cols, rows int, text string) *scrollState {
	t.Helper()
	eng := vt.New(vt.Options{Cols: cols, Rows: rows, ScrollbackLines: 1000})
	t.Cleanup(func() { eng.Close() })
	eng.Write([]byte(text))
	s := &scrollState{cols: cols, rows: rows, eng: eng, sc: vt.ScrollerOf(eng)}
	s.lines = s.sc.Lines()
	s.top = max(s.lines-rows, 0)
	return s
}

// covers: TUI-COPY-001
func TestSelectionText(t *testing.T) {
	s := scrollOver(t, 20, 4, "one two_three four\r\nfive six\r\nseven eight\r\nnine")
	sel := func(kind string, a, b pos) string {
		s.sel = &selection{kind: kind, anchor: a, head: b}
		return s.selectionText()
	}
	cases := []struct {
		kind string
		a, b pos
		want string
	}{
		{"char", pos{0, 4}, pos{0, 6}, "two"},
		{"char", pos{0, 14}, pos{1, 3}, "four\nfive"},
		{"char", pos{1, 3}, pos{0, 14}, "four\nfive"}, // backwards
		{"word", pos{0, 6}, pos{0, 6}, "two_three"},
		{"word", pos{0, 1}, pos{1, 6}, "one two_three four\nfive six"},
		{"line", pos{1, 5}, pos{2, 0}, "five six\nseven eight"},
		{"block", pos{1, 0}, pos{3, 3}, "five\nseve\nnine"},
	}
	for _, c := range cases {
		if got := sel(c.kind, c.a, c.b); got != c.want {
			t.Errorf("%s %v-%v: %q, want %q", c.kind, c.a, c.b, got, c.want)
		}
	}
	// The cursor moves by words, across rows.
	if p := s.nextWord(pos{0, 0}, false); p != (pos{0, 4}) {
		t.Errorf("next word: %v", p)
	}
	if p := s.nextWord(pos{0, 14}, false); p != (pos{1, 0}) {
		t.Errorf("next word over a row: %v", p)
	}
	if p := s.nextWord(pos{1, 0}, true); p != (pos{0, 14}) {
		t.Errorf("word before: %v", p)
	}
	if e := s.lineEnd(2); e != 10 {
		t.Errorf("line end %d", e)
	}
}

// covers: TUI-SCROLL-002
func TestSearchMoves(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "line %d\r\n", i)
	}
	s := scrollOver(t, 20, 5, b.String())
	s.cur = pos{s.lines - 1, 0}
	s.query, s.back = "line 1", true
	var hits []int
	for i := 0; i < 4; i++ {
		if !s.search(false) {
			t.Fatal("not found")
		}
		hits = append(hits, s.found.line)
		if s.cur.line < s.top || s.cur.line >= s.top+s.rows {
			t.Errorf("match %d out of view", s.found.line)
		}
	}
	// Backwards from the bottom: 19, 18, ... 10, then 1.
	if fmt.Sprint(hits) != "[19 18 17 16]" {
		t.Errorf("hits %v", hits)
	}
	if !s.search(true) || s.found.line != 17 {
		t.Errorf("reversed: %v", s.found)
	}
	s.query = "absent"
	if s.search(false) || s.found != nil {
		t.Error("found what is not there")
	}
}

// A copy too long for the outer terminal's clipboard stays for ui.paste.
//
// covers: TUI-COPY-001
func TestScrollCopyTooLong(t *testing.T) {
	old := maxOSC52
	maxOSC52 = 8
	t.Cleanup(func() { maxOSC52 = old })
	h := startUI(t, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	h.send("g")
	h.waitText("alpha")
	h.send("Vjy")
	h.waitText("too many for the terminal's clipboard")
	h.waitFor("the live screen", func(string) bool { _, ok := h.position(); return !ok })
	h.send(kitty('y'))
	h.waitFor("the paste", func(s string) bool { return strings.Count(s, "alpha") >= 1 && strings.Contains(s, "beta") })
}
