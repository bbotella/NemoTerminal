// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package finder

import (
	"reflect"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/bbotella/NemoTerminal/internal/tui/layout"
)

func items(titles ...string) []Item {
	out := make([]Item, len(titles))
	for i, t := range titles {
		out[i] = Item{Title: t}
	}
	return out
}

// covers: TUI-PALETTE-001
func TestRanking(t *testing.T) {
	f := New("Actions", items("Split right", "Close pane", "Previous tab", "Split down", "Rename pane", "Zoom"), nil)
	f.SetQuery("sp")
	if got := f.Titles(); !reflect.DeepEqual(got, []string{"Split right", "Split down", "Close pane"}) {
		t.Errorf("sp: %q", got)
	}
	// Letters at word starts beat letters in a row inside a word.
	f.SetQuery("rp")
	if got := f.Titles(); len(got) == 0 || got[0] != "Rename pane" {
		t.Errorf("rp: %q", got)
	}
	// Case does not matter; nothing that lacks a letter matches.
	f.SetQuery("ZOOM")
	if got := f.Titles(); !reflect.DeepEqual(got, []string{"Zoom"}) {
		t.Errorf("ZOOM: %q", got)
	}
	f.SetQuery("xyz")
	if f.Len() != 0 {
		t.Errorf("xyz: %q", f.Titles())
	}
	if _, ok := f.Selected(); ok {
		t.Error("a selection with no match")
	}
}

// covers: TUI-PALETTE-001
func TestDetailAndBoost(t *testing.T) {
	its := []Item{
		{Title: "New tab", Detail: "open a window"},
		{Title: "Window list"},
		{Title: "Detach", Keywords: "window quit"},
		{Title: "New float"},
	}
	// The last used, boosted, comes first before anything is typed.
	boost := func(i int) int { return map[int]int{3: 2, 2: 1}[i] }
	f := New("Actions", its, boost)
	if got := f.Titles(); !reflect.DeepEqual(got, []string{"New float", "Detach", "New tab", "Window list"}) {
		t.Errorf("empty query: %q", got)
	}
	// A title match beats a detail or keyword one.
	f.SetQuery("window")
	if got := f.Titles(); !reflect.DeepEqual(got, []string{"Window list", "Detach", "New tab"}) {
		t.Errorf("window: %q", got)
	}
	// Among equal matches the boost decides.
	f.SetQuery("new")
	if got := f.Titles(); !reflect.DeepEqual(got, []string{"New float", "New tab"}) {
		t.Errorf("new: %q", got)
	}
}

// covers: TUI-PALETTE-001
func TestEditingAndMoving(t *testing.T) {
	f := New("x", items("alpha", "beta", "gamma", "delta"), nil)
	f.Type("a\x1b[2J")
	if f.Query() != "a[2J" {
		t.Errorf("control characters typed: %q", f.Query())
	}
	f.SetQuery("")
	f.Move(2)
	if it, _ := f.Selected(); it.Title != "gamma" {
		t.Errorf("Move(2): %q", it.Title)
	}
	f.Move(10)
	if it, _ := f.Selected(); it.Title != "delta" {
		t.Errorf("past the end: %q", it.Title)
	}
	f.Move(-10)
	if it, _ := f.Selected(); it.Title != "alpha" {
		t.Errorf("past the start: %q", it.Title)
	}
	f.Type("ta")
	if f.Titles()[0] != "beta" {
		t.Errorf("ta: %q", f.Titles())
	}
	f.Backspace()
	f.Backspace()
	f.Type("dl")
	if it, _ := f.Selected(); it.Title != "delta" {
		t.Errorf("dl: %q", f.Titles())
	}
	f.SetQuery("one two")
	f.DeleteWord()
	if f.Query() != "one " {
		t.Errorf("DeleteWord: %q", f.Query())
	}
}

// covers: TUI-PALETTE-001
func TestDraw(t *testing.T) {
	its := []Item{{Title: "Split right", Hint: "ctrl+shift+d"}, {Title: "evil\x1b]52;c;AAAA\x07\x9b2J", Detail: "\x1b[31mred"}}
	f := New("Actions", its, nil)
	f.SetQuery("sr")
	buf := uv.NewBuffer(100, 30)
	f.Draw(buf, layout.Rect{W: 100, H: 30})
	var all strings.Builder
	for y := 0; y < 30; y++ {
		for x := 0; x < 100; x++ {
			if c := buf.CellAt(x, y); c != nil {
				all.WriteString(c.Content)
			}
		}
		all.WriteString("\n")
	}
	s := all.String()
	for _, want := range []string{"Actions", "> sr", "1/2", "Split right", "ctrl+shift+d"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	f.SetQuery("")
	buf = uv.NewBuffer(100, 30)
	f.Draw(buf, layout.Rect{W: 100, H: 30})
	for y := 0; y < 30; y++ {
		for x := 0; x < 100; x++ {
			if c := buf.CellAt(x, y); c != nil && strings.ContainsAny(c.Content, "\x1b\x07\u009b") {
				t.Fatalf("a control reached the screen at %d,%d: %q", x, y, c.Content)
			}
		}
	}
	// Too small to draw: nothing, and no panic.
	f.Draw(uv.NewBuffer(10, 4), layout.Rect{W: 10, H: 4})
}
