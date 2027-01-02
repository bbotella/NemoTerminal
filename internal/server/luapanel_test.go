// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// covers: LUA-TYPE-001, TREE-UI-001
func TestLuaPanel(t *testing.T) {
	dir := t.TempDir()
	const plugin = `rex.block_type{
 name="org.example.count",title="Counter",
 create=function(self) self.state.n=self.state.n or 1 end,
 methods={
 inc={keys="j",args={by="integer?"},title="Increment",hint="more",run=function(self,args) self.state.n=self.state.n+(args.by or 1);return {n=self.state.n} end},
 zero={keys="x",title="Reset",checked=function(self)return self.state.n==1 end,run=function(self)self.state.n=1 end}
 },
 draw=function(self,f) f:print(1,2,"Count "..self.state.n);f:hints() end
 }`
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	write("demo.lua", plugin)
	init := write("init.lua", `rex.plugin{name="demo",module="demo"}
 rex.bind("u","org.example.inc")`)
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = init })
	c := dial(t, ts)
	// covers: PLUG-CATALOG-001
	checkPlugin := func(want int) {
		t.Helper()
		var got struct {
			Plugins []struct {
				Name          string
				PID, Restarts int
				Creators      []string
			}
		}
		c.call("server.status", o(), &got)
		if len(got.Plugins) != 1 || got.Plugins[0].Name != "demo" || got.Plugins[0].PID <= 0 || got.Plugins[0].Restarts != want || len(got.Plugins[0].Creators) != 1 || got.Plugins[0].Creators[0] != "org.example" {
			t.Fatalf("plugin status=%+v", got)
		}
		var catalog struct{ Generation int }
		c.call("block_creator.list", o(), &catalog)
		if catalog.Generation != 1 {
			t.Errorf("generation=%d", catalog.Generation)
		}
	}
	checkPlugin(0)
	s := c.createSession("lua", cmdBlock("/bin/sleep", "60")).SessionID
	var made struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "org.example.count"), &made)
	b := made.ID
	call := func(m string, args obj, out any) {
		t.Helper()
		c.call("block.method", o("session_id", s, "block_id", b, "method", m, "args", args), out)
	}
	call("write", o("data", "j"), nil)
	var got struct{ N int }
	call("inc", o("by", 3), &got)
	if got.N != 5 {
		t.Fatal(got)
	}
	// covers: TREE-KEYSOURCE-001
	// A script sends terminal bytes. Only an interactive key should consume
	// the binding for u. Exercise both sources before checking the count.
	call("write", o("data", "u"), nil)
	call("input", o("parts", []any{o("text", "u")}), nil)
	var key struct{ Handled bool }
	c.call("client.key", o("session_id", s, "block_id", b,
		"key", keyEv("key_u", "", 'u', "press")), &key)
	if key.Handled {
		t.Error("a block key was reported as a global binding")
	}
	var d struct {
		API struct{ Methods map[string]any }
	}
	c.call("session.describe_block", o("session_id", s, "block_id", b), &d)
	if len(d.API.Methods) != 3+len(panelMethods) {
		t.Fatal(d)
	}
	var screen struct{ Content string }
	call("format", o(), &screen)
	if !strings.Contains(screen.Content, "Count 6") || !strings.Contains(screen.Content, "more") {
		t.Fatalf("screen %q", screen.Content)
	}
	write("demo.lua", strings.Replace(plugin, "Count ", "Number ", 1))
	c.call("server.plugin_restart", o("name", "demo"), nil)
	checkPlugin(1)
	call("format", o(), &screen)
	if !strings.Contains(screen.Content, "Number 6") {
		t.Fatalf("restart %q", screen.Content)
	}
	c.call("org.example.inc", o("session_id", s, "block_id", b, "args", o()), &got)
	if got.N != 7 {
		t.Fatal(got)
	}
	// covers: PLUG-ACTION-001
	var action struct{ Result struct{ N int } }
	c.call("client.action", o("session_id", s, "block_id", b, "action", "org.example.inc"), &action)
	if action.Result.N != 8 {
		t.Fatalf("missing action result: %+v", action)
	}
	c.call("server.config_reload", o(), nil)
	call("inc", o(), &got)
	if got.N != 9 {
		t.Fatal(got)
	}
}
