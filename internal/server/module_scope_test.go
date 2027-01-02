// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: LUA-CREATOR-001
func TestModuleScope(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("demo.lua", `
 rex.block_type{name="org.demo.visible",title="Visible",draw=function()end,
   methods={advance={title="Advance", keys="n", run=function() return {n=3} end}}}
 rex.block_type{name="org.demo.headless",title="Headless",
   methods={ping={title="Ping",keys="g",run=function()return {n=1}end}}}
 rex.block_type{name="org.demo.invalid",title="Bad",methods={reset=function()end}}
 rex.block_type{name="org.demo.menu",title="Bad",methods={menu=function()end}}
 rex.block_type{name="org.data.worker",title="Worker",methods={reset=function()return {n=2}end}}
 rex.block_type{name="org.custom.keys",title="Keys",draw=function()end,
   methods={shortcuts=function()return {n=4}end}}
 `)
	init := write("init.lua", `rex.plugin{name="demo",module="demo"}`)
	c := dial(t, startServer(t, func(cfg *Config) { cfg.ConfigPath = init }))
	type api struct {
		Methods map[string]any
		Keys    []struct{ Key string }
	}
	var catalog struct {
		Creators []struct {
			Name    string
			Flavors []struct {
				Name string
				UI   []string
			}
			API api
		}
	}
	c.call("block_creator.list", o(), &catalog)
	found := false
	for _, d := range catalog.Creators {
		if d.Name != "org.demo" {
			continue
		}
		found = true
		if len(d.Flavors) != 2 || d.Flavors[0].Name != "headless" || len(d.Flavors[0].UI) > 0 ||
			d.Flavors[1].Name != "visible" || !slices.Equal(d.Flavors[1].UI, []string{"terminal"}) {
			t.Errorf("wrong flavors: %+v", d.Flavors)
		}
		if len(d.API.Methods) != 3 || d.API.Methods["advance"] == nil || d.API.Methods["ping"] == nil ||
			d.API.Methods["shortcuts"] == nil || len(d.API.Keys) != 2 {
			t.Errorf("creator API=%+v", d.API)
		}
	}
	if !found {
		t.Fatal("valid declarations lost")
	}
	sid := c.createSession("scope", cmdBlock("/bin/sleep", "60")).SessionID
	makeBlock := func(flavor string) string {
		var made struct {
			ID string `json:"block_id"`
		}
		c.call("session.new_block", o("session_id", sid, "flavor", flavor), &made)
		return made.ID
	}
	id := makeBlock("org.demo.headless")
	var desc struct {
		Block struct{ UI []string }
		API   api
	}
	c.call("session.describe_block", o("session_id", sid, "block_id", id), &desc)
	if len(desc.Block.UI) != 0 || len(desc.API.Methods) != 3 || desc.API.Methods["size"] != nil {
		t.Fatalf("headless screen or methods: %+v", desc)
	}
	var report struct {
		Counts    struct{ Plugins int }
		Terminals struct{ Live int }
	}
	c.call("server.diagnostics", o("include", []string{"terminals"}), &report)
	if report.Terminals.Live != 1 || report.Counts.Plugins != 1 {
		t.Errorf("diagnostics: %+v", report)
	}
	args := func(id, m string) obj { return o("session_id", sid, "block_id", id, "method", m) }
	if e := c.callErr("block.method", args(id, "advance")); e == nil || e.Code != "not_found" {
		t.Errorf("sibling method: %v", e)
	}
	if e := c.callErr("block.method", args(id, "size")); e == nil {
		t.Error("headless screen size available")
	}
	if e := c.callErr("data.connect", o("session_id", sid, "block_id", id, "data_ref_id", "terminal", "subprotocol", proto.DataTerminalRex)); e == nil {
		t.Error("headless terminal ticket")
	}
	for _, tc := range []struct {
		id, method string
		want       int
	}{
		{id, "ping", 1},
		{makeBlock("org.data.worker"), "reset", 2},
		{makeBlock("org.demo.visible"), "advance", 3},
		{makeBlock("org.custom.keys"), "shortcuts", 4},
	} {
		var out struct{ N int }
		c.call("block.method", args(tc.id, tc.method), &out)
		if out.N != tc.want {
			t.Errorf("%s returned %d, want %d", tc.method, out.N, tc.want)
		}
	}
}
