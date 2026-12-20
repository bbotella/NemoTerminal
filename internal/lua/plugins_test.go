// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

func writePlugin(t *testing.T, dir, name, kind, api, server string) string {
	t.Helper()
	pd := filepath.Join(dir, "plugins", name)
	if err := os.MkdirAll(pd, 0o755); err != nil {
		t.Fatal(err)
	}
	m := `{"name":"` + name + `","version":"1.0.0","kind":"` + kind + `","api":` + api + `}`
	if err := os.WriteFile(filepath.Join(pd, "plugin.json"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	if server != "" {
		if err := os.WriteFile(filepath.Join(pd, "server.lua"), []byte(server), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if kind != "server" {
		if err := os.WriteFile(filepath.Join(pd, "client.lua"), []byte("-- client\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return pd
}

type nopCaller struct{}

func (nopCaller) Call(context.Context, string, any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// covers: TUI-PLUG-001, TUI-PLUG-002, TUI-PLUG-004
func TestServerPlugins(t *testing.T) {
	dir := t.TempDir()
	state := t.TempDir()
	init := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(init, []byte(`rex.bind("ctrl+g", "hello.greet")
rex.unbind("ctrl+u")
`), 0o644); err != nil {
		t.Fatal(err)
	}
	writePlugin(t, dir, "hello", "both", "1", `
rex.action{ name = "greet", title = "Greet", run = function(ctx, args)
  local n = (rex.storage.get("count") or 0) + 1
  rex.storage.set("count", n)
  rex.storage.session("s1").set("seen", true)
  return { n = n, who = rex.plugin.name }
end }
rex.action{ name = "boom", title = "Boom", run = function() error("kaboom") end }
rex.bind("ctrl+h", "greet")
rex.bind("ctrl+u", "greet")
rex.bind("ctrl+f", function() return true end)
rex.mode("nav")
rex.bind("nav/j", "greet")
rex.set("limits.panes", 3)
rex.template{ name = "dev", layout = {} }
rex.finder{ name = "things", title = "Things", items = function(ctx, q)
  return { { text = "one " .. q, action = "greet" }, "two" }
end }
rex.on("session_view_changed", function(ctx, ev)
  rex.storage.set("last_event", ev.type .. " " .. ctx.session_id)
end)
`)
	writePlugin(t, dir, "broken", "server", "1", `this is not lua`)
	writePlugin(t, dir, "future", "server", "99", `rex.action{ name = "x", title = "X", run = function() end }`)
	writePlugin(t, dir, "uionly", "client", "1", "")
	off := writePlugin(t, dir, "off", "server", "1", `rex.action{ name = "x", title = "X", run = function() end }`)
	pinned := writePlugin(t, dir, "pinned", "server", "1", `rex.action{ name = "x", title = "X", run = function() end }`)
	sum, err := clientcore.PluginTreeHash(pinned)
	if err != nil {
		t.Fatal(err)
	}
	lock := clientcore.PluginLock{Plugins: map[string]*clientcore.LockEntry{
		"off": {Disabled: true}, "pinned": {Source: "https://example.invalid/p.git", Tree: sum},
	}}
	if err := clientcore.WritePluginLock(filepath.Join(dir, "plugins"), lock); err != nil {
		t.Fatal(err)
	}
	_ = off
	// The pinned plugin's files change after it was pinned.
	if err := os.WriteFile(filepath.Join(pinned, "server.lua"), []byte(`-- changed`), 0o644); err != nil {
		t.Fatal(err)
	}

	c := LoadConfig(init, LoadOptions{PluginsDir: filepath.Join(dir, "plugins"), StateDir: state})
	defer c.Close()
	if c.Failed {
		t.Fatalf("failed: %v", c.Diagnostics)
	}
	var diags []string
	for _, d := range c.Diagnostics {
		diags = append(diags, d.String())
	}
	all := strings.Join(diags, "\n")
	for _, want := range []string{
		"plugins/hello/server.lua:11: plugin hello: rex.bind: \"ctrl+f\" binds a function",
		"plugin hello: rex.set: a plugin cannot change the server's settings",
		"plugins/broken: plugin broken is off: plugins/broken/server.lua line:1",
		"plugin future is off: it needs plugin API 99",
		"plugin pinned is off: its files no longer match",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("diagnostics lack %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "uionly") || strings.Contains(all, "plugin off") {
		t.Errorf("client-only or disabled plugins reported:\n%s", all)
	}
	states := map[string]string{}
	for _, p := range c.PluginList() {
		s := "running"
		if p.Disabled {
			s = "disabled"
		} else if p.Err != "" {
			s = "off"
		}
		states[p.Name] = s
	}
	if len(states) != 5 || states["hello"] != "running" || states["off"] != "disabled" || states["broken"] != "off" || states["pinned"] != "off" {
		t.Errorf("plugins %v", states)
	}

	// Names: actions, modes, templates and finders under the plugin's.
	var names []string
	for _, a := range c.LuaActions() {
		names = append(names, a.Name+"@"+a.Source)
	}
	if strings.Join(names, " ") != "hello.greet@plugins/hello/server.lua:2 hello.boom@plugins/hello/server.lua:8" {
		t.Errorf("actions %v", names)
	}
	if c.Mode("hello-nav") == nil || len(c.Templates) != 1 || c.Templates[0].Name != "hello.dev" || c.Finder("hello.things") == nil {
		t.Errorf("modes %v templates %v", c.Modes, c.Templates)
	}
	km := c.Keymap(KeymapRequest{}, nil)
	var binds []string
	for _, b := range km.Bindings {
		binds = append(binds, b.Mode+":"+strings.Join(b.Keys, " ")+"="+b.Action)
	}
	// init.lua's binding is on top; init.lua's unbind took ctrl+u away.
	if got := strings.Join(binds, " "); got != ":ctrl+g=hello.greet hello-nav:j=hello.greet :ctrl+h=hello.greet" {
		t.Errorf("bindings %s", got)
	}

	// Running an action, and storage kept on disk.
	ctx := context.Background()
	for i := 1; i <= 2; i++ {
		res, err := c.RunAction(ctx, RunRequest{Name: "hello.greet", Caller: nopCaller{}})
		if err != nil {
			t.Fatal(err)
		}
		if m := res.Result.(map[string]any); m["who"] != "hello" || toInt(m["n"]) != i {
			t.Errorf("result %v", res.Result)
		}
	}
	b, _ := os.ReadFile(filepath.Join(state, "plugins", "hello.json"))
	if !strings.Contains(string(b), `"count":2`) || !strings.Contains(string(b), `"session:s1":{"seen":true}`) {
		t.Errorf("storage %s", b)
	}

	// A finder source.
	items, err := c.FinderItems(ctx, "hello.things", "x", ActionContext{}, nopCaller{})
	if err != nil || len(items) != 2 || items[0].Text != "one x" || items[0].Action != "hello.greet" || items[1].Text != "two" {
		t.Errorf("items %+v %v", items, err)
	}

	// Events reach the handler.
	ev := json.RawMessage(`{"type":"session_event","payload":{"session_id":"s9","event":{"type":"session_view_changed","payload":{"revision":3}}}}`)
	c.DispatchEvent(ev, func(string) Caller { return nopCaller{} }, nil)
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(state, "plugins", "hello.json"))
		if strings.Contains(string(b), `"last_event":"session_view_changed s9"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the handler did not run: %s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Failing again and again turns the plugin off, and says so.
	for i := 0; i < PluginFailureLimit; i++ {
		if _, err := c.RunAction(ctx, RunRequest{Name: "hello.boom", Caller: nopCaller{}}); err == nil || !strings.Contains(err.Error(), "kaboom") {
			t.Fatalf("boom %d: %v", i, err)
		}
	}
	if _, err := c.RunAction(ctx, RunRequest{Name: "hello.greet", Caller: nopCaller{}}); err == nil || !strings.Contains(err.Error(), "plugin hello is off: it failed 3 times in a row") {
		t.Errorf("after the failures: %v", err)
	}
	if rd := c.RuntimeDiagnostics(); len(rd) != 1 || !strings.Contains(rd[0].Message, "off until the configuration is loaded again") {
		t.Errorf("runtime diagnostics %v", rd)
	}
	// Loading again turns it back on, with what it stored.
	c2 := LoadConfig(init, LoadOptions{PluginsDir: filepath.Join(dir, "plugins"), StateDir: state})
	defer c2.Close()
	res, err := c2.RunAction(ctx, RunRequest{Name: "hello.greet", Caller: nopCaller{}})
	if err != nil || toInt(res.Result.(map[string]any)["n"]) != 3 {
		t.Errorf("after loading again: %v %v", res.Result, err)
	}
	c.Retire()
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return -1
}

// A plugin cannot take another's names: whatever it writes, its actions
// are its own.
//
// covers: TUI-PLUG-004
func TestPluginNamespaces(t *testing.T) {
	dir := t.TempDir()
	init := filepath.Join(dir, "init.lua")
	os.WriteFile(init, []byte(`rex.action{ name = "mine", title = "Mine", run = function() return "init" end }`), 0o644)
	writePlugin(t, dir, "aaa", "server", "1", `rex.action{ name = "aaa.x", title = "X", run = function() return "aaa" end }
rex.action{ name = "mine", title = "Not mine", run = function() return "aaa" end }`)
	writePlugin(t, dir, "bbb", "server", "1", `rex.action{ name = "aaa.x", title = "X", run = function() return "bbb" end }`)
	c := LoadConfig(init, LoadOptions{PluginsDir: filepath.Join(dir, "plugins")})
	defer c.Close()
	run := func(name string) string {
		res, err := c.RunAction(context.Background(), RunRequest{Name: name, Caller: nopCaller{}})
		if err != nil {
			return "error: " + err.Error()
		}
		s, _ := res.Result.(string)
		return s
	}
	if run("mine") != "init" || run("aaa.x") != "aaa" || run("aaa.mine") != "aaa" {
		t.Errorf("mine %q aaa.x %q aaa.mine %q", run("mine"), run("aaa.x"), run("aaa.mine"))
	}
	// bbb's "aaa.x" is a dotted name it cannot declare.
	found := false
	for _, d := range c.Diagnostics {
		if strings.Contains(d.Message, "plugin bbb") && strings.Contains(d.Message, "dotted name") {
			found = true
		}
	}
	if !found || c.Action("bbb.aaa.x") != nil {
		t.Errorf("bbb's action: %v", c.Diagnostics)
	}
}
