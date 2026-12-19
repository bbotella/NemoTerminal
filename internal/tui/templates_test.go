// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// waitView waits for the session view to satisfy ok.
func (h *harness) waitView(what string, ok func(clientcore.View) bool) clientcore.View {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v := h.view()
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("waiting for %s; the view: %+v", what, v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The finder offers client and server templates, marked; a template's
// missing argument is asked for; a session template makes a session that
// the UI then shows.
//
// covers: TUI-TPL-001, TUI-TPL-002
func TestUITemplates(t *testing.T) {
	path := writeConfig(t, `
ui.template{ name = "two", description = "Side by side", args = { "name" },
  layout = { split = "right", { command = { "sleep", "60" }, label = "{name}-left" }, { command = { "sleep", "60" } } } }
bind["ctrl+shift+e"] = "ui.new_tab_from"
bind["ctrl+shift+g"] = { "ui.new_session_from", { template = "srv" } }
`)
	initLua := `rex.template{ name = "srv", description = "From the server", label = "from-server",
  windows = { { label = "one", layout = { command = { "sleep", "60" } } }, { label = "two", layout = { command = { "sleep", "60" } } } } }
`
	h := startUIWith(t, Options{ConfigPath: path, initLua: initLua}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	h.send(kitty('e'))
	h.waitText("Templates")
	h.waitFor("both templates, marked", func(s string) bool {
		return strings.Contains(s, "two  Side by side") && strings.Contains(s, "client") &&
			strings.Contains(s, "srv  From the server") && strings.Contains(s, "server")
	})
	h.send("two\r")
	h.waitText("two: name")
	h.send("box\r")
	v := h.waitView("the new tab", func(v clientcore.View) bool { return len(v.Windows) == 2 })
	w := v.Windows[1]
	if v.ActiveWindowID != w.WindowID || len(w.Tiled().Leaves(nil)) != 2 {
		t.Fatalf("the new tab: %+v", w)
	}
	var labels []string
	for _, b := range w.Layers[0].Blocks {
		labels = append(labels, b.Label)
	}
	if !strings.Contains(strings.Join(labels, " "), "box-left") {
		t.Errorf("labels %q", labels)
	}

	// The server's session template, named in the binding's arguments.
	h.send(kitty('g'))
	h.waitFor("the new session shown", func(s string) bool { return strings.Contains(s, "from-server") && strings.Contains(s, " one ") })
	var sl struct {
		Sessions []struct {
			Label string `json:"label"`
		} `json:"sessions"`
	}
	h.call("session.list", nil, &sl)
	if len(sl.Sessions) != 2 || sl.Sessions[1].Label != "from-server" {
		t.Errorf("sessions %+v", sl.Sessions)
	}
}

// A template named default is what a new tab gets: its first tab only.
//
// covers: TUI-TPL-002
func TestUIDefaultTemplate(t *testing.T) {
	path := writeConfig(t, `
ui.template{ name = "default", windows = {
  { label = "dev", layout = { split = "down", { command = { "sleep", "60" } }, { command = { "sleep", "60" } } } },
  { label = "other", layout = {} } } }
`)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	h.send(kitty('t'))
	v := h.waitView("the new tab", func(v clientcore.View) bool { return len(v.Windows) >= 2 })
	time.Sleep(100 * time.Millisecond)
	v = h.view()
	if len(v.Windows) != 2 || v.Windows[1].Label != "dev" || len(v.Windows[1].Tiled().Leaves(nil)) != 2 {
		t.Errorf("the new tab: %+v", v.Windows)
	}
}

// ui.apply_template lays the tab out as the template says, keeping the
// pane that was there and its program.
//
// covers: TUI-TPL-003
func TestUIApplyTemplate(t *testing.T) {
	path := writeConfig(t, `
ui.template{ name = "pair", label = "paired", layout = { split = "down", ratio = 0.7,
  { label = "main" }, { command = { "sleep", "60" }, label = "side" } } }
bind["ctrl+shift+e"] = { "ui.apply_template", { template = "pair" } }
`)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	before := h.view().Windows[0].Tiled().Leaves(nil)
	h.send(kitty('e'))
	v := h.waitView("the applied layout", func(v clientcore.View) bool {
		return len(v.Windows[0].Tiled().Leaves(nil)) == 2 && v.Windows[0].Label == "paired"
	})
	w := v.Windows[0]
	root := w.Tiled()
	if root.Split == nil || root.Split.Direction != "vertical" || root.Split.Ratio != 0.7 || root.Split.Before.BlockID != before[0] {
		t.Errorf("layout %+v (the pane before: %s)", root, before[0])
	}
	// The program is still the same one: it echoes.
	h.send("still here\r")
	h.waitText("still here")
}
