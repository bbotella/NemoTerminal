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
  -- Handlers call the API as the plugin: label every new tab.
  local v = assert(rex.call("session.view", { session_id = ctx.session_id }))
  for _, w in ipairs(v.windows) do
    if w.window_id == ev.payload.window_id then
      assert(rex.call("session.set_window_label", { session_id = ctx.session_id, window_id = w.window_id, label = "tallied" }))
    end
  end
  rex.storage.set("tabs", (rex.storage.get("tabs") or 0) + 1)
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
