// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const testInitLua = `rex.bind("cmd+e", "pane.zoom")
rex.bind("ctrl+b>c", "client.tab.new")
rex.bind("resize/left", "pane.resize", { direction = "left" })
rex.mode("resize", { exclusive = true })
rex.action{ name = "hello", title = "Hello", args = { name = "string", n = "number?" }, run = function(ctx, args) return { greet = "hi " .. (args.name or "?"), ctx = ctx } end }
rex.action{ name = "boom", title = "Boom", run = function() error("boom2") end }
rex.action{ name = "list", title = "L", run = function() local r = rex.call("session.list") return #r.sessions end }
rex.action{ name = "view", title = "V", run = function() return rex.session.view{}.label end }
rex.action{ name = "q", title = "Q", run = function() rex.client.queue("pane.zoom") end }
rex.action{ name = "reenter", title = "R", run = function() local r, e = rex.call("server.config_reload") return e end }
`

func startConfigServer(t *testing.T, src string) (*testServer, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return startServer(t, func(c *Config) { c.ConfigPath = path }), path
}

// covers: CFG-KEYMAP-001, CFG-FILE-001
func TestClientKeymap(t *testing.T) {
	ts, path := startConfigServer(t, testInitLua)
	c := dial(t, ts)
	var raw json.RawMessage
	c.call("client.keymap", map[string]any{}, &raw)
	var km struct {
		Bindings []struct {
			Keys   []string        `json:"keys"`
			Action string          `json:"action"`
			Args   json.RawMessage `json:"args"`
			Source string          `json:"source"`
			Mode   string          `json:"mode"`
		} `json:"bindings"`
		Diagnostics []any `json:"diagnostics"`
		Actions     []struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"actions"`
		Modes  []map[string]any `json:"modes"`
		Config struct {
			Path       string `json:"path"`
			Exists     bool   `json:"exists"`
			Generation int    `json:"generation"`
			InstanceID string `json:"instance_id"`
			Hash       string `json:"hash"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &km); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, b := range km.Bindings {
		keys = append(keys, b.Mode+"/"+strings.Join(b.Keys, " ")+"="+b.Action)
	}
	if strings.Join(keys, ",") != "resize/left=pane.resize,/ctrl+b c=client.tab.new,/cmd+e=pane.zoom" {
		t.Errorf("bindings %q", keys)
	}
	if !km.Config.Exists || km.Config.Path != path || km.Config.Generation != 1 || len(km.Config.Hash) != 64 || km.Config.InstanceID == "" {
		t.Errorf("config %+v", km.Config)
	}
	if len(km.Actions) < 7 || km.Actions[0].Name != "hello" || km.Actions[0].Kind != "lua" || km.Actions[len(km.Actions)-1].Kind != "block" {
		t.Errorf("actions %+v", km.Actions)
	}
	if len(km.Modes) != 1 || km.Modes[0]["name"] != "resize" {
		t.Errorf("modes %+v", km.Modes)
	}
	order := []string{`"bindings"`, `"diagnostics"`, `"actions"`, `"modes"`, `"config"`}
	last := -1
	for _, k := range order {
		i := strings.Index(string(raw), k)
		if i < last {
			t.Errorf("key order: %s out of place in %s", k, raw)
		}
		last = i
	}
	c.call("client.keymap", map[string]any{"server_actions": "none"}, &raw)
	if strings.Contains(string(raw), `"actions"`) {
		t.Errorf("server_actions none still lists actions: %s", raw)
	}
}

// covers: CFG-RELOAD-001, CFG-RELOAD-002, CFG-STATUS-001
func TestConfigReload(t *testing.T) {
	ts, path := startConfigServer(t, testInitLua)
	a, b := dial(t, ts), dial(t, ts)
	var rr struct {
		Generation  int               `json:"generation"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	if err := os.WriteFile(path, []byte("rex.bind(\"cmd+k\", \"x\")\nerror(\"stop\")\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.call("server.config_reload", map[string]any{}, &rr)
	if rr.Generation != 2 || len(rr.Diagnostics) != 1 || !strings.Contains(string(rr.Diagnostics[0]), `"init.lua:2"`) {
		t.Errorf("reload: %+v", rr)
	}
	for _, c := range []*evConn{a, b} {
		evs := c.until(5*time.Second, isType("keymap_changed"))
		raw := evs[len(evs)-1].Raw
		if !strings.Contains(string(raw), `"generation":2`) {
			t.Errorf("keymap_changed: %s", raw)
		}
	}
	// A failed read keeps the last good keymap.
	var km struct {
		Bindings []struct{ Action string } `json:"bindings"`
		Config   struct{ Generation int }  `json:"config"`
	}
	a.call("client.keymap", map[string]any{}, &km)
	if len(km.Bindings) != 3 || km.Config.Generation != 2 {
		t.Errorf("after failed reload: %+v", km)
	}
	var st struct {
		Config struct {
			Generation int    `json:"generation"`
			Hash       string `json:"hash"`
		} `json:"config"`
	}
	a.call("server.status", map[string]any{}, &st)
	if st.Config.Generation != 2 || len(st.Config.Hash) != 64 {
		t.Errorf("status config: %+v", st.Config)
	}
	os.WriteFile(path, []byte(`rex.bind("cmd+k", "x")`), 0o600)
	a.call("server.config_reload", map[string]any{}, &rr)
	a.call("client.keymap", map[string]any{}, &km)
	if rr.Generation != 3 || len(km.Bindings) != 1 || km.Bindings[0].Action != "x" {
		t.Errorf("good reload: %+v %+v", rr, km)
	}
}

// covers: LUA-ACTION-001, LUA-ACTION-002, LUA-ACTION-003
func TestClientAction(t *testing.T) {
	ts, _ := startConfigServer(t, testInitLua)
	c := dial(t, ts)
	sess := c.createSession("work", cmdBlock("sleep", "30"))
	var raw json.RawMessage
	c.call("client.action", map[string]any{"action": "hello", "args": map[string]any{"name": "bob"}, "session_id": sess.SessionID}, &raw)
	s := string(raw)
	if !strings.Contains(s, `"greet":"hi bob"`) || !strings.Contains(s, `"origin":"api"`) || !strings.Contains(s, `"block_id":"block:`) || !strings.HasSuffix(s, `"client_actions":[]}`) {
		t.Errorf("hello: %s", s)
	}
	c.call("client.action", map[string]any{"action": "list"}, &raw)
	if string(raw) != `{"result":1,"client_actions":[]}` {
		t.Errorf("list: %s", raw)
	}
	c.call("client.action", map[string]any{"action": "view", "session_id": sess.SessionID}, &raw)
	if string(raw) != `{"result":"work","client_actions":[]}` {
		t.Errorf("view: %s", raw)
	}
	c.call("client.action", map[string]any{"action": "q"}, &raw)
	if string(raw) != `{"client_actions":[{"action":"pane.zoom"}]}` {
		t.Errorf("q: %s", raw)
	}
	c.call("client.action", map[string]any{"action": "reenter"}, &raw)
	if !strings.Contains(string(raw), "server.config_reload cannot be called from an action") {
		t.Errorf("reenter: %s", raw)
	}
	c.call("client.action", map[string]any{"action": "com.superlogical.terminal.process", "session_id": sess.SessionID}, &raw)
	if !strings.Contains(string(raw), `"child":`) {
		t.Errorf("block action: %s", raw)
	}
	for _, tc := range []struct {
		payload map[string]any
		code    string
		msg     string
	}{
		{map[string]any{"action": "boom"}, "internal", "init.lua:6: boom2"},
		{map[string]any{"action": "nosuch"}, "not_found", `the configuration file defines no action "nosuch"`},
		{map[string]any{"action": "pane.split"}, "not_found", `the server cannot perform "pane.split" because no block type is named "pane" (client actions are performed by the client)`},
		{map[string]any{"action": "com.superlogical.terminal.process"}, "bad_request", `client action request: session_id is required for block action "com.superlogical.terminal.process"`},
		{map[string]any{"action": "com.superlogical.terminal.nosuch", "session_id": sess.SessionID}, "not_found", `block type "com.superlogical.terminal" has no action or method named "nosuch"`},
		{map[string]any{"action": "hello", "args": []int{1}}, "bad_request", "client action request: args is not a JSON object"},
		{map[string]any{"action": "hello", "server": "zz"}, "bad_request", `client action request: server "zz" is not in servers`},
	} {
		pe := c.callErr("client.action", tc.payload)
		if pe.Code != tc.code || pe.Message != tc.msg {
			t.Errorf("%v: got %s %q, want %s %q", tc.payload, pe.Code, pe.Message, tc.code, tc.msg)
		}
	}
}

// covers: CFG-PERFORM-001, CFG-SCRIPT-001
func TestClientPerformAndSetScript(t *testing.T) {
	ts, _ := startConfigServer(t, testInitLua)
	c := dial(t, ts)
	if pe := c.callErr("client.perform", map[string]any{"client_id": "bad", "action": "x"}); pe.Code != "bad_request" {
		t.Errorf("bad id: %+v", pe)
	}
	if pe := c.callErr("client.perform", map[string]any{"client_id": "client:01a28320-9924-7714-a821-abb96b69a689", "action": "x"}); pe.Code != "not_found" {
		t.Errorf("unknown client: %+v", pe)
	}
	var raw json.RawMessage
	c.call("client.set_script", map[string]any{"scripts": []any{map[string]any{"name": "x", "source": `rex.bind("cmd+k", function() end) rex.bind("cmd+j", "a")`}}}, &raw)
	if string(raw) != `{"bindings":["cmd+k"]}` {
		t.Errorf("set_script: %s", raw)
	}
	c.call("client.set_script", map[string]any{"scripts": []any{map[string]any{"name": "x", "source": `return 1`}}}, &raw)
	if string(raw) != `{}` {
		t.Errorf("set_script empty: %s", raw)
	}
	pe := c.callErr("client.set_script", map[string]any{"scripts": []any{map[string]any{"name": "x", "source": `error("x")`}}})
	if pe.Code != "bad_request" || !strings.HasPrefix(pe.Message, "client script request: x: x:1: x") {
		t.Errorf("set_script error: %+v", pe)
	}
}

// covers: CFG-KEYMAP-004
func TestBlockActionShapes(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	var raw struct {
		Actions []json.RawMessage `json:"actions"`
	}
	c.call("client.keymap", map[string]any{"server_actions": "all"}, &raw)
	byName := map[string]string{}
	var names []string
	for _, a := range raw.Actions {
		var h struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(a, &h)
		if h.Kind != "block" {
			continue
		}
		byName[h.Name] = string(a)
		names = append(names, h.Name)
	}
	if !slices.IsSorted(names) || len(names) != 86 {
		t.Errorf("block actions %v, want the %d implemented methods sorted", names, 86)
	}
	clear := byName[TerminalCreator+".clear"]
	if !regexp.MustCompile(`^\{"name":"com\.superlogical\.terminal\.clear","kind":"block","title":"Clear Terminal","description":"[^"]+","category":"Pane","keywords":"[^"]+","args":\{"type":"object","additionalProperties":false\}\}$`).MatchString(clear) {
		t.Errorf("clear action = %s", clear)
	}
	if want := `"args":{"type":"object","properties":{"cell_height_px":{"type":["null","integer"],"minimum":0,"maximum":4294967295},` +
		`"cell_width_px":{"type":["null","integer"],"minimum":0,"maximum":4294967295},"columns":{"type":"integer","minimum":0,"maximum":4294967295},` +
		`"rows":{"type":"integer","minimum":0,"maximum":4294967295}},"required":["columns","rows"],"additionalProperties":false}}`; !strings.HasSuffix(byName[TerminalCreator+".resize"], want) {
		t.Errorf("resize action = %s", byName[TerminalCreator+".resize"])
	}
	if !regexp.MustCompile(`^\{"name":"com\.superlogical\.terminal\.size","kind":"block","description":"[^"]+","args":\{"type":"object","additionalProperties":false\}\}$`).MatchString(byName[TerminalCreator+".size"]) {
		t.Errorf("size action = %s", byName[TerminalCreator+".size"])
	}

	// Bindings are checked against the schemas.
	var km struct {
		Diagnostics []struct {
			Message string `json:"message"`
		} `json:"diagnostics"`
	}
	c.call("client.keymap", map[string]any{"actions": []any{}, "overrides": []any{map[string]any{"name": "o", "bindings": []any{
		map[string]any{"keys": []string{"cmd+r"}, "action": TerminalCreator + ".resize", "args": map[string]any{"columns": 80}},
		map[string]any{"keys": []string{"cmd+w"}, "action": TerminalCreator + ".write", "args": map[string]any{"data": "x"}},
	}}}}, &km)
	var msgs []string
	for _, d := range km.Diagnostics {
		msgs = append(msgs, d.Message)
	}
	if !slices.Equal(msgs, []string{`arguments for "com.superlogical.terminal.resize": missing required property "rows"`}) {
		t.Errorf("diagnostics %q", msgs)
	}
}
