// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const counterSource = `
 rex.block_type{
 name="org.example.counter",title="Counter",options={start="integer?"},
 create=function(self) self.state.n=self.state.n or self.options.start or rex.settings.start end,
 key=function(self,ev)
    if ev.text=="x" then self.state.n=0;return true end
 end,
 menu=function(self,at)return {"next",{"next",title="More"},"quiet"}end,
 methods={
  next={title="Add",args={by="integer?"},keys={"j","down"},repeats=true,hint="add",
    run=function(self,a)self.state.n=self.state.n+(a.by or 1);return {count=self.state.n}end},
  quiet={title="Quiet",keys="j",when=function(self)return false end,run=function(self)error("no")end},
  fail=function()error("wrong")end,
 },
 draw=function(self,f)
   f:print(2,2,"Count "..self.state.n)
   f:hints()
 end
 }`

// covers: LUA-TYPE-001
func TestBlockModule(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("demo.lua", counterSource)
	cfg := write("init.lua", `rex.plugin{name="demo",module="demo",settings={start=4}}`)
	check := LoadConfig(cfg, LoadOptions{})
	if len(check.PluginList()) != 1 || len(check.BlockTypes()) != 0 {
		t.Fatal("check launched a plugin")
	}
	check.Close()
	c := LoadConfig(cfg, LoadOptions{LoadBlockPlugins: true})
	defer c.Close()
	if c.Failed || len(c.BlockTypes()) != 1 {
		t.Fatal(c.Diagnostics)
	}
	d := c.BlockTypes()[0]
	if d.Name != "org.example.counter" || d.Creator != "org.example" || d.Lookup("next").Keys[1] != "down" {
		t.Fatal(d)
	}
	b := d.NewBlock("block:test", nil, nil, BlockHooks{})
	defer b.Close()
	ctx := context.Background()
	if err := b.Create(ctx); err != nil {
		t.Fatal(err)
	}
	lines, e := b.Draw(ctx, 30, 4, nil)
	if e != nil || len(lines) != 4 || strings.TrimSpace(lines[1]) != "Count 4" || !strings.Contains(lines[0], "add") {
		t.Fatal(lines, e)
	}
	if _, e := b.Call(ctx, "quiet", nil); e == nil {
		t.Fatal("disabled action")
	}
	if _, e := b.Call(ctx, "fail", nil); e == nil {
		t.Fatal("uncaught failure")
	}
	if _, e := b.Call(ctx, "next", json.RawMessage(`{"by":3}`)); e != nil {
		t.Fatal(e)
	}
	menu, err := b.Call(ctx, "menu", nil)
	if err != nil || len(menu.(map[string]any)["items"].([]any)) != 2 {
		t.Fatal(menu, err)
	}
	saved, e := b.State()
	if e != nil || string(saved) != `{"n":7}` {
		t.Fatal(string(saved), e)
	}
	if ok, e := b.Key(ctx, "x", "x", false); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if err := c.RestartModule("demo"); err != nil {
		t.Fatal(err)
	}
	other := c.BlockTypes()[0].NewBlock("block:test", nil, saved, BlockHooks{})
	defer other.Close()
	if err := other.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if got, e := other.State(); e != nil || string(got) != string(saved) {
		t.Fatal(string(got), e)
	}
}

// covers: LUA-TYPE-001
func TestInvalidBlockModules(t *testing.T) {
	dir := t.TempDir()
	for _, src := range []string{
		`rex.block_type{name="counter",title="X",draw=function()end}`,
		`rex.block_type{name="org.demo.test",title="X",draw=function()end,keys={j="go"}}`,
		`rex.block_type{name="org.demo.test",title="X",draw=function()end,methods={go={keys="j",run=function()end}}}`,
	} {
		path := filepath.Join(dir, "bad.lua")
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		c := LoadConfigSource(filepath.Join(dir, "init.lua"), `rex.plugin{name="bad",module="bad"}`, LoadOptions{LoadBlockPlugins: true})
		if c.Failed || len(c.Diagnostics) == 0 || len(c.BlockTypes()) > 0 {
			t.Error(c.Diagnostics)
		}
		c.Close()
	}
}

// covers: PLUG-QUESTION-001, LUA-WHEN-001
func TestNoQuestionDuringPaint(t *testing.T) {
	dir := t.TempDir()
	const mod = `
 local function ask(self)
   local ok=pcall(function() self:input{title="Ask"} end)
   assert(not ok,"unexpected prompt")
 end
 rex.block_type{name="org.example.demo",title="Demo",create=ask,draw=ask,
   methods={ok={title="Run",when=function(self)ask(self);return true end,
     run=function(self)return self:input{title="Ask"} end}}}`
	if err := os.WriteFile(filepath.Join(dir, "demo.lua"), []byte(mod), 0600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigSource(filepath.Join(dir, "init.lua"), `rex.plugin{name="demo",module="demo"}`, LoadOptions{LoadBlockPlugins: true})
	defer c.Close()
	if c.Failed || len(c.BlockTypes()) != 1 {
		t.Fatal(c.Diagnostics)
	}
	n := 0
	b := c.BlockTypes()[0].NewBlock("sample", nil, nil, BlockHooks{Prompt: func(context.Context, map[string]any) (any, string) { n++; return "yes", "" }})
	defer b.Close()
	ctx := context.Background()
	if err := b.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Draw(ctx, 20, 2, nil); err != nil {
		t.Error(err)
	}
	if _, err := b.Statuses(ctx); err != nil {
		t.Error(err)
	}
	if n != 0 {
		t.Errorf("%d requests while rendering", n)
	}
	if v, err := b.Call(ctx, "ok", nil); err != nil || v != "yes" || n != 1 {
		t.Errorf("method result %v, %v, prompts=%d", v, err, n)
	}
}
