// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A client plugin draws a status segment and a tab decoration, opens an
// overlay that takes the keys, and offers a finder source, all in the UI.
//
// covers: TUI-PLUG-003
func TestUIClientPlugin(t *testing.T) {
	path := writeConfig(t, `bind["ctrl+shift+k"] = { "ui.find", { source = "demo.picks" } }`)
	pd := filepath.Join(filepath.Dir(path), "plugins", "demo")
	os.MkdirAll(pd, 0o755)
	os.WriteFile(filepath.Join(pd, "plugin.json"), []byte(`{"name":"demo","version":"1","kind":"client","api":1}`), 0o644)
	os.WriteFile(filepath.Join(pd, "client.lua"), []byte(`
local hits = 0
ui.segment{ name = "hits", side = "right", text = function() return "hits:" .. hits end }
ui.decorate(function(ctx, tab) if tab.active then return " ◆" end end)
ui.action{ name = "panel", title = "Demo panel", run = function()
  ui.overlay{ title = "Demo", width = 20, height = 3,
    draw = function() return { "pressed " .. hits } end,
    key = function(ctx, k) if k.key == "x" then hits = hits + 1; ui.refresh(); return true end end }
end }
ui.bind("ctrl+shift+e", "panel")
ui.finder{ name = "picks", title = "Demo picks", items = function() return { { text = "bump it", action = "bump" } } end }
ui.action{ name = "bump", title = "Bump", run = function() hits = hits + 10 end }
`), 0o644)
	h := startUIWith(t, Options{ConfigPath: path}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	h.waitText("hits:0")
	h.waitText("◆")
	// The keymap with the plugin's binding, declared once it loaded.
	select {
	case <-h.keymap:
	case <-time.After(10 * time.Second):
		t.Fatal("no keymap with the plugin's binding")
	}
	h.send(kitty('e'))
	h.waitText("pressed 0")
	h.send("x")
	h.waitText("pressed 1")
	h.waitText("hits:1")
	h.send("\x1b[27u") // escape (kitty): closes it
	h.waitFor("the overlay closed", func(s string) bool { return !strings.Contains(s, "pressed") })
	// Keys go to the pane again.
	h.send("hello\r")
	h.waitText("hello")
	h.send(kitty('k'))
	h.waitText("bump it")
	h.send("\r")
	h.waitText("hits:11")
}
