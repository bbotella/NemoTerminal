// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/tui/layout"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// lay is the layout the UI under test shows.
func (h *harness) lay() (clientcore.View, layout.Layout) {
	v := h.view()
	return v, layout.Compute(&v, layout.Options{Width: 110, Height: 30, Sidebar: true})
}

// click presses and releases the left button at (x, y), counted from 0.
func (h *harness) click(x, y int) {
	h.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x+1, y+1, x+1, y+1))
}

// cell is what the screen shows at (x, y).
func (h *harness) cell(x, y int) string {
	lines := strings.Split(h.text(), "\n")
	if y >= len(lines) {
		return ""
	}
	r := []rune(lines[y])
	if x >= len(r) {
		return ""
	}
	return string(r[x])
}

func (h *harness) focusedPane() string {
	v := h.view()
	w, _ := v.Window(v.ActiveWindowID)
	return w.Focused
}

func (h *harness) split() (left, right layout.Pane, d layout.Divider) {
	h.t.Helper()
	h.send(kitty('d'))
	var l layout.Layout
	h.waitFor("the split", func(string) bool {
		_, l = h.lay()
		return len(l.Panes) == 2 && len(l.Dividers) == 1 && h.cell(l.Dividers[0].X, l.Dividers[0].Y+1) == "│" &&
			h.focusedPane() == l.Panes[1].BlockID
	})
	return l.Panes[0], l.Panes[1], l.Dividers[0]
}

// covers: TUI-MOUSE-001
func TestMouseFocusAndTabs(t *testing.T) {
	h := startUI(t, "/bin/cat")
	left, _, _ := h.split()
	h.click(left.Rect.X+2, left.Rect.Y+2)
	h.waitFor("a click to focus the left pane", func(string) bool { return h.focusedPane() == left.BlockID })

	// A click on a tab shows it; a double click asks for its name.
	h.send(kitty('t'))
	h.waitFor("the second tab", func(s string) bool {
		return len(h.view().Windows) == 2 && strings.Count(strings.SplitN(s, "\n", 2)[0], "Window") == 2
	})
	h.click(2, 0)
	h.waitFor("the first tab", func(string) bool { v := h.view(); return v.ActiveWindowID == v.Windows[0].WindowID })
	h.click(2, 0)
	h.click(2, 0)
	h.waitText("Rename tab")
	h.send("\x1b")
	h.waitFor("the prompt to close", func(s string) bool { return !strings.Contains(s, "Rename tab") })

	// A click on a window in the sidebar shows it.
	v, l := h.lay()
	h.click(l.Sidebar.X+3, l.Sidebar.Y+2) // the session, then its windows
	h.waitFor("the sidebar click", func(string) bool { v = h.view(); return v.ActiveWindowID == v.Windows[1].WindowID })
}

// covers: TUI-MOUSE-001
func TestMouseDrags(t *testing.T) {
	h := startUI(t, "/bin/cat")
	_, _, d := h.split()
	// Drag the divider ten columns left.
	h.send(fmt.Sprintf("\x1b[<0;%d;%dM", d.X+1, d.Y+3))
	for x := d.X; x >= d.X-10; x-- {
		h.send(fmt.Sprintf("\x1b[<32;%d;%dM", x+1, d.Y+3))
	}
	h.send(fmt.Sprintf("\x1b[<0;%d;%dm", d.X-9, d.Y+3))
	h.waitFor("the divider to move", func(string) bool {
		_, l := h.lay()
		return len(l.Dividers) == 1 && l.Dividers[0].X == d.X-10
	})

	// Drag a floating layer by its title.
	h.send(kitty('f'))
	var f layout.Frame
	h.waitFor("the floating layer", func(string) bool {
		_, l := h.lay()
		if len(l.Frames) == 1 {
			f = l.Frames[0]
			return h.cell(f.Rect.X, f.Rect.Y) == "╭"
		}
		return false
	})
	gx, gy := f.Rect.X+3, f.Rect.Y
	h.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM\x1b[<0;%d;%dm", gx+1, gy+1, gx-4, gy+4, gx-4, gy+4))
	h.waitFor("the layer to move", func(string) bool {
		_, l := h.lay()
		return len(l.Frames) == 1 && l.Frames[0].Rect.X == f.Rect.X-5 && l.Frames[0].Rect.Y == f.Rect.Y+3
	})
}

// covers: TUI-MOUSE-002 TREE-POINTER-001
func TestMouseToProgram(t *testing.T) {
	// The program asks for button reports in SGR form and shows what it
	// reads.
	h := startUI(t, "/bin/sh", "-c", `stty -icanon -echo; printf '\033[?1000h\033[?1006hready\r\n'; exec cat -v`)
	h.waitText("ready")
	left, _, _ := h.split()
	h.click(left.Rect.X+4, left.Rect.Y+2)
	// The report reaches it relative to its pane, and the click focuses it.
	h.waitText("^[[<0;5;3M^[[<0;5;3m")
	h.waitFor("the click to focus it", func(string) bool { return h.focusedPane() == left.BlockID })
	// Shift gives the click to the UI.
	h.send(fmt.Sprintf("\x1b[<4;%d;%dM\x1b[<4;%d;%dm", left.Rect.X+7, left.Rect.Y+3, left.Rect.X+7, left.Rect.Y+3))
	h.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", left.Rect.X+2, left.Rect.Y+2, left.Rect.X+2, left.Rect.Y+2))
	h.waitText("^[[<0;2;2M")
	// A Shift drag enters scroll mode to copy. The next click must
	// discard even a pending selection and reach the live application.
	x, y := left.Rect.X+2, left.Rect.Y+2
	h.send(fmt.Sprintf("\x1b[<4;%d;%dM\x1b[<36;%d;%dM\x1b[<4;%d;%dm", x, y, x+3, y, x+3, y))
	h.click(left.Rect.X+3, left.Rect.Y+1)
	h.waitText("<0;4;2M^[[<0;4;2m")
	if strings.Contains(h.text(), "^[[<4;") {
		t.Error("a shift click reached the program")
	}
}
