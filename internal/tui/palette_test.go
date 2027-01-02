// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// windowsOf counts the active window's panes on the server.
func (h *harness) paneCount() int {
	v := h.view()
	w, _ := v.Window(v.ActiveWindowID)
	return len(w.Tiled().Leaves(nil))
}

// covers: TUI-PALETTE-001
func TestPalette(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", `printf 'before\r\n'; exec cat`)
	h.waitText("before")
	h.send(kitty('p'))
	h.waitText("Actions")
	h.waitText("> ")
	h.send("split right")
	h.waitText("ctrl+shift+d") // its key, beside it
	h.send("\r")
	h.waitFor("the split", func(string) bool { return h.paneCount() == 2 })
	h.waitFor("the palette to close", func(s string) bool { return !strings.Contains(s, "Actions") })

	// The last action used comes first: Enter at once runs it again.
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("\r")
	h.waitFor("a second split", func(string) bool { return h.paneCount() == 3 })

	// An action with a required argument asks for it.
	h.send(kitty('t'))
	h.waitFor("the second tab", func(string) bool { return len(h.view().Windows) == 2 })
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("go to tab\r")
	h.waitText("Go to tab: the window's position")
	h.send("1\r")
	h.waitFor("the first tab", func(string) bool { v := h.view(); return v.ActiveWindowID == v.Windows[0].WindowID })

	// Escape closes it without running anything.
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("new tab")
	h.send("\x1b")
	h.waitFor("the palette to close", func(s string) bool { return !strings.Contains(s, "Actions") })
	if n := len(h.view().Windows); n != 2 {
		t.Errorf("%d windows after Escape", n)
	}
}

// covers: TUI-PALETTE-001
func TestPaletteServerAction(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", `printf 'wipe me\r\n'; exec cat`)
	h.waitText("wipe me")
	h.send(kitty('p'))
	h.waitText("Actions")
	h.send("clear terminal\r")
	h.waitFor("the server's clear", func(s string) bool { return !strings.Contains(s, "wipe me") })
}

// covers: TUI-PALETTE-002 TUI-LAYOUT-005
func TestFinders(t *testing.T) {
	h := startUI(t, "/bin/cat")
	h.waitText(" work ")
	// A second session, made elsewhere.
	layout := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": []string{"/bin/sh", "-c", `printf 'in other\r\n'; exec cat`}}}}
	h.call("session.create", map[string]any{"label": "other", "initial_windows": []any{map[string]any{"layout": layout}}}, nil)
	h.waitText(" other") // in the sidebar

	h.send(kitty('s'))
	h.waitText("Sessions")
	h.send("oth\r")
	h.waitText("in other")
	h.waitText(" other  ") // the status bar names it
	// Typing reaches the new session's pane.
	h.send("typed here\r")
	h.waitFor("the echo", func(s string) bool { return strings.Count(s, "typed here") >= 2 })

	// The sidebar's keys: down to the last row (the work session), Enter.
	h.send("\x1b[98;10u") // shift+cmd+b
	h.send("\x1b[F\r")    // End, Enter
	h.waitFor("the work session again", func(s string) bool { return !strings.Contains(s, "in other") })
	h.waitFor("work in the status bar", func(s string) bool {
		lines := strings.Split(s, "\n")
		return strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "work")
	})

	// Tabs and panes.
	h.send(kitty('t'))
	h.waitFor("the second tab", func(string) bool { return len(h.view().Windows) == 2 })
	h.send(kitty('r'))
	h.waitText("Rename tab")
	h.send("logs\r")
	h.waitText(" logs ")
	h.send(kitty('o'))
	h.waitText("Tabs")
	h.send("1\r")
	h.waitFor("the first tab", func(string) bool { v := h.view(); return v.ActiveWindowID == v.Windows[0].WindowID })
	h.send(kitty('j'))
	h.waitText("Panes")
	h.send("logs\r")
	h.waitFor("the pane in logs", func(string) bool { v := h.view(); return v.ActiveWindowID == v.Windows[1].WindowID })
}

// covers: TUI-PREVIEW-001
func TestActionCreator(t *testing.T) {
	u := &UI{}
	w := clientcore.ViewWindow{WindowID: "w", Focused: "file", Layers: []clientcore.ViewLayer{{Blocks: []clientcore.ViewBlock{
		{BlockID: "shell", CreatorName: "com.superlogical.terminal"},
		{BlockID: "file", CreatorName: "com.superlogical.viewer"},
		{BlockID: "custom", Flavor: "org.example.test.counter"},
	}}}}
	u.st.View = &clientcore.View{ActiveWindowID: "w", Windows: []clientcore.ViewWindow{w}}
	reset := ActionInfo{Name: "com.superlogical.terminal.reset", Kind: "block"}
	move := ActionInfo{Name: "com.superlogical.viewer.down", Kind: "block"}
	custom := ActionInfo{Name: "org.example.test.next", Kind: "block"}
	for _, tc := range []struct {
		id     string
		action ActionInfo
		want   bool
	}{
		{"shell", reset, true}, {"file", reset, false}, {"custom", reset, false}, {"file", move, true}, {"shell", move, false},
		{"custom", custom, true}, {"file", ActionInfo{Name: "demo", Kind: "lua"}, true},
		{"file", ActionInfo{Name: "com.superlogical.viewer.shortcuts", Kind: "block", NoPalette: true}, false},
	} {
		u.st.View.Windows[0].Focused = tc.id
		if got := tc.action.inPalette(u.focusedCreator()); got != tc.want {
			t.Errorf("%s on %s: %v", tc.action.Name, tc.id, got)
		}
	}
}
