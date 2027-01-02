// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// covers: TUI-PANEL-001 TUI-PREVIEW-001
func TestPanelAttach(t *testing.T) { exercisePanelAttach(t, Options{}) }

func exercisePanelAttach(t *testing.T, opts Options) {
	t.Helper()
	dir := t.TempDir()
	const name = "readme.txt"
	if e := os.WriteFile(filepath.Join(dir, name), []byte("VIEWER-LINE-7\n"), 0600); e != nil {
		t.Fatal(e)
	}
	h := startUIWith(t, opts, "/bin/sh", "-c", "echo READY-PTY; exec cat")
	h.waitText("READY-PTY")
	h.call("session.new_split", map[string]any{
		"session_id": h.sid, "direction": "horizontal", "side": "after", "focus": true,
		"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.fs.browser", "options": map[string]any{"working_dir": dir}}},
	}, nil)
	h.waitText(name)
	h.send("\r")
	h.waitText("VIEWER-LINE-7")
	v := h.view()
	w, _ := v.Window(v.ActiveWindowID)
	found := false
	for _, l := range w.Layers {
		b := viewBlock(l, w.Focused)
		if b != nil && b.Creator() == "com.superlogical.viewer" {
			found = true
		}
	}
	if !found {
		t.Fatal("viewer did not gain focus")
	}
}

func TestSupportsTerminalUI(t *testing.T) {
	for _, tc := range []struct {
		flavor string
		ui     []string
		want   bool
	}{
		{clientcore.ShellFlavor, nil, true}, {"", nil, true}, {"com.superlogical.fs.browser", nil, false},
		{"com.superlogical.fs.browser", []string{"terminal"}, true}, {"org.example.demo", []string{"custom", "terminal"}, true},
		{"org.example.tour", []string{"html"}, false},
	} {
		b := clientcore.ViewBlock{Flavor: tc.flavor, UI: tc.ui}
		if b.TerminalUI() != tc.want {
			t.Error(tc.flavor, tc.ui)
		}
	}
}
