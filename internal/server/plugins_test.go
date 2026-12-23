// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A server plugin's actions run from any client, its handlers see the
// server's events and can call the API, and its finder sources and state
// are listed by nemo's own methods.
//
// covers: TUI-PLUG-001, TUI-PLUG-002, TUI-PLUG-004
func TestServerPluginsLive(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(path, []byte("-- nothing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(dir, "plugins", "tally")
	if err := os.MkdirAll(pd, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(pd, "plugin.json"), []byte(`{"name":"tally","version":"0.1.0","kind":"server","api":1}`), 0o644)
	os.WriteFile(filepath.Join(pd, "server.lua"), []byte(`
rex.on("window_created", function(ctx, ev)
  -- Counted first, so a test that sees the label sees the count.
  rex.storage.set("tabs", (rex.storage.get("tabs") or 0) + 1)
  -- Handlers call the API as the plugin: label every new tab.
  local v = assert(rex.call("session.view", { session_id = ctx.session_id }))
  for _, w in ipairs(v.windows) do
    if w.window_id == ev.payload.window_id then
      assert(rex.call("session.set_window_label", { session_id = ctx.session_id, window_id = w.window_id, label = "tallied" }))
    end
  end
end)
rex.action{ name = "count", title = "Count", run = function() return rex.storage.get("tabs") or 0 end }
rex.finder{ name = "tabs", title = "Tabs", items = function(ctx, q)
  return { { text = "count", action = "count" } }
end }
`), 0o644)
	ts := startServer(t, func(c *Config) { c.ConfigPath = path })
	c := dial(t, ts)

	var pl struct {
		Plugins []struct {
			Name  string `json:"name"`
			Error string `json:"error"`
		} `json:"plugins"`
	}
	c.call(PluginListMethod, nil, &pl)
	if len(pl.Plugins) != 1 || pl.Plugins[0].Name != "tally" || pl.Plugins[0].Error != "" {
		t.Fatalf("plugins %+v", pl.Plugins)
	}
	cr := c.createSession("p", cmdBlock("sleep", "60"))
	c.attach(cr.SessionID)
	c.call("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": cmdBlock("sleep", "60")}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := c.lview(cr.SessionID)
		labels := []string{}
		for _, w := range v.Windows {
			labels = append(labels, w.Label)
		}
		if len(labels) == 2 && labels[1] == "tallied" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the handler did not label the tab: %v", labels)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var reply struct {
		Result float64 `json:"result"`
	}
	c.call("client.action", map[string]any{"action": "tally.count"}, &reply)
	if reply.Result < 1 {
		t.Errorf("count %v", reply.Result)
	}
	var fl struct {
		Finders []map[string]string `json:"finders"`
	}
	c.call(FinderListMethod, nil, &fl)
	if len(fl.Finders) != 1 || fl.Finders[0]["name"] != "tally.tabs" || fl.Finders[0]["title"] != "Tabs" {
		t.Errorf("finders %v", fl.Finders)
	}
	var items struct {
		Items []struct {
			Text   string `json:"text"`
			Action string `json:"action"`
		} `json:"items"`
	}
	c.call(FinderItemsMethod, map[string]any{"name": "tally.tabs", "query": ""}, &items)
	if len(items.Items) != 1 || items.Items[0].Action != "tally.count" {
		t.Errorf("items %+v", items.Items)
	}
	if err := c.callErr(FinderItemsMethod, map[string]any{"name": "nope"}); err == nil || !strings.Contains(err.Message, "no finder source") {
		t.Errorf("unknown finder: %v", err)
	}
	// What it stored is in the server's state directory.
	b, _ := os.ReadFile(filepath.Join(ts.srv.cfg.StateDir, "plugins", "tally.json"))
	if !strings.Contains(string(b), `"tabs"`) {
		t.Errorf("storage %s", b)
	}
}

func writeServerPlugin(t *testing.T, dir, name, src string) {
	t.Helper()
	pd := filepath.Join(dir, "plugins", name)
	if err := os.MkdirAll(pd, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(pd, "plugin.json"), []byte(`{"name":"`+name+`","version":"1","kind":"server","api":1}`), 0o644)
	os.WriteFile(filepath.Join(pd, "server.lua"), []byte(src), 0o644)
}

// A reload while a plugin handler runs does not hold up the server, and
// a handler does not hear the events its own calls cause.
//
// covers: TUI-PLUG-004
func TestPluginHandlersAndReload(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "init.lua")
	os.WriteFile(path, []byte("-- nothing\n"), 0o600)
	writeServerPlugin(t, dir, "slow", `
rex.on("session_label_changed", function(ctx, ev)
  local t = os.time()
  while os.time() - t < 3 do assert(rex.call("session.list", {})) end
end)`)
	writeServerPlugin(t, dir, "echo", `
rex.on("window_created", function(ctx, ev)
  -- Opens a tab for each tab opened: it must not hear its own.
  assert(rex.call("session.new_window", { session_id = ctx.session_id, focus = false,
    layout = { block = { flavor = "com.superlogical.terminal.shell", options = { command = { "sleep", "60" } } } } }))
end)`)
	ts := startServer(t, func(c *Config) { c.ConfigPath = path })
	c := dial(t, ts)
	other := dial(t, ts)
	cr := c.createSession("p", cmdBlock("sleep", "60"))
	c.attach(cr.SessionID)
	other.attach(cr.SessionID)

	c.call("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": cmdBlock("sleep", "60")}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for len(c.lview(cr.SessionID).Windows) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("the echo handler did not open its tab")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(c.lview(cr.SessionID).Windows); n != 3 {
		t.Errorf("%d windows: the handler heard its own tab", n)
	}

	// The slow handler runs; a reload and another client's call must not
	// wait for it.
	c.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "q"}, nil)
	time.Sleep(200 * time.Millisecond)
	reloaded := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		c.callAny("server.config_reload", nil)
		reloaded <- time.Since(start)
	}()
	time.Sleep(200 * time.Millisecond)
	// Opening a tab emits events, which go to the plugins.
	start := time.Now()
	other.call("session.new_window", map[string]any{"session_id": cr.SessionID, "focus": false, "layout": cmdBlock("sleep", "60")}, nil)
	other.call("session.list", nil, nil)
	if d := time.Since(start); d > time.Second {
		t.Errorf("another client waited %v during a reload", d)
	}
	if d := <-reloaded; d > 2*time.Second {
		t.Errorf("the reload took %v: it waited for the handler", d)
	}
}
