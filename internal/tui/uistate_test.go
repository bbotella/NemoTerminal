// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/tui/state"
)

// waitState waits for the state file to satisfy ok.
func waitState(t *testing.T, path string, ok func(state.File) bool) state.File {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		f := state.Load(path, "test")
		if ok(f) {
			return f
		}
		if time.Now().After(deadline) {
			t.Fatalf("the state file never matched; it holds %+v", f)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The UI saves what it keeps as it changes, and says on a clean end that
// there is nothing to take back; the next UI starts from it.
//
// covers: TUI-STATE-001, TUI-STATE-002
func TestUIStateKeptAndRestored(t *testing.T) {
	old := saveDelay
	saveDelay = 10 * time.Millisecond
	t.Cleanup(func() { saveDelay = old })
	path := filepath.Join(t.TempDir(), "tui", "s.json")
	h := startUIWith(t, Options{StatePath: path, State: &state.File{Server: "test"}},
		"/bin/sh", "-c", "stty -icanon -echo; echo ready; exec cat")
	h.waitText("ready")
	h.waitText(" work ")
	// While it runs: its session, its process and the reconnect token.
	f := waitState(t, path, func(f state.File) bool { return f.Session == h.sid })
	if f.PID != os.Getpid() || f.Token == "" {
		t.Errorf("while running: pid %d, token %q", f.PID, f.Token)
	}
	// The sidebar hidden, an action run from the palette.
	if !hasSidebar(h.text()) {
		t.Fatalf("no sidebar to start with:\n%s", h.text())
	}
	h.send(kitty('b'))
	h.waitFor("no sidebar", func(s string) bool { return !hasSidebar(s) })
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("Redraw")
	h.waitText("Redraw")
	h.send("\r")
	f = waitState(t, path, func(f state.File) bool {
		return f.Sidebar != nil && !*f.Sidebar && len(f.Recent) > 0 && f.Recent[0] == "ui.redraw"
	})
	h.close()
	f = state.Load(path, "test")
	if f.PID != 0 || f.Token != "" || f.Session != h.sid {
		t.Errorf("after a clean end: pid %d, token %q, session %q", f.PID, f.Token, f.Session)
	}

	// The next UI: still no sidebar, the palette's history, and the copy
	// buffer, which ctrl+shift+y pastes.
	f.Clip = "from before\n"
	if err := state.Save(path, f); err != nil {
		t.Fatal(err)
	}
	h.open(Options{StatePath: path, State: &f})
	h.waitText("ready")
	if hasSidebar(h.text()) {
		t.Errorf("the sidebar came back:\n%s", h.text())
	}
	h.send(kitty('y'))
	h.waitText("from before")
	h.send(kitty('p'))
	h.waitText("Actions")
	h.waitFor("Redraw first", func(s string) bool {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if strings.Contains(l, "> ▏") && i+1 < len(lines) {
				return strings.Contains(lines[i+1], "│ Redraw ")
			}
		}
		return false
	})
}

// hasSidebar tells whether the screen shows the sidebar, which a line
// divides from the panes (one pane alone has no border).
func hasSidebar(s string) bool { return strings.Contains(s, "│") }

// Scroll mode comes back where it was, on the pane that had it.
//
// covers: TUI-STATE-002
func TestUIStateScroll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	h := startUIWith(t, Options{StatePath: path, State: &state.File{Server: "test"}}, "/bin/sh", "-c", history)
	h.waitText("end")
	h.send(kitty('h'))
	h.waitFor("scroll mode", func(string) bool { _, ok := h.position(); return ok })
	h.send("g")
	h.waitText("alpha")
	h.send("/row 042\r")
	h.waitFor("the match", func(string) bool { p, _ := h.position(); return p != "" && !strings.Contains(h.text(), "alpha") })
	pos, _ := h.position()
	h.close()
	f := state.Load(path, "test")
	if f.Scroll == nil || f.Scroll.Query != "row 042" {
		t.Fatalf("scroll mode was not saved: %+v", f.Scroll)
	}
	h.open(Options{StatePath: path, State: &f})
	h.waitFor("scroll mode again", func(string) bool { p, ok := h.position(); return ok && p == pos })
	h.waitText("row 042")
	// The search came back with it: the UI saves it again from scroll mode.
	h.close()
	if g := state.Load(path, "test"); g.Scroll == nil || *g.Scroll != *f.Scroll {
		t.Errorf("after reopening: %+v, want %+v", g.Scroll, f.Scroll)
	}
}
