// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

// covers: LUA-WIDGET-001
func TestBlockWidgets(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	f := newFrame(45, 10)
	L.SetGlobal("frame", f.value(L))
	L.SetGlobal("tui", tuiTable(L))
	if err := L.DoString(`
 local a=tui.field{text="ab国"}
 assert(a.text=="ab国" and a:key{key="left"})
 a:insert("c")
 assert(a.text=="abc国")
 a.text="abc def"
 assert(a:key{key="ctrl+w"} and a.text=="abc ")
 assert(a:key{key="ctrl+y"} and a.text=="abc def")
 assert(a:key{key="ctrl+a"} and a:key{key="ctrl+f"})
 a:insert("\n1\t2")
 assert(a.text=="a12bc def")
 assert(not a:key{key="enter"})
 assert(not pcall(function()a.bogus=3 end))
 assert(frame:row(1):field(a)==nil)
 local tv=tui.text_view{text="one\ntwo\nthree"}
 assert(tv.wrap and not tv.line_numbers and not tv:key{key="j"})
 tv.line_numbers=true
 assert(tv:key{key="down"})
 frame:row(2):text_view(tv)
 tv:scroll(55)
 tv.wrap=false
 assert(frame:row(3):text_view(tv)==nil)
 list=frame:row(4):list{items={"one","two","three"},selected=2}
 assert(list.top==2 and list.height==1 and list.selected==2)
 assert(list:at(2,4)==2 and not list:at(2,1) and not list:at(46,4))
 assert(list:scroll(1) and not list:scroll(0))
 assert(tostring(list)=="rex.tui.list (3 items)")
 hints=frame:row(5):hints{{key="x",label="Exc"},{key="k",label="Keep"}}
 assert(hints:at(1,5)=="x" and hints:at(5,5)=="x" and hints:at(6,5)==nil)
 assert(hints:at(9,5)=="k" and not hints:at(9,1))
 local s=tui.style{fg="red"}
 frame:row(6):list{items={{"name",s("data")}},columns={{width=7,align="right"},"auto"}}
 assert(not pcall(function()frame:list{}end))
 assert(not pcall(function()frame:list{items={{"a","b"}}}end))
 assert(not pcall(function()frame:hints{{"a","b"}}end))
 local e=frame:row(8):list{items={}}
 assert(e.selected==nil and e.top==1 and e:at(1,8)==nil)
 `); err != nil {
		t.Fatal(err)
	}
	f.done = true
	if err := L.DoString(`assert(hints:at(9,5)=="k" and list:at(3,4)==2)
 assert(not pcall(function()frame:print(1,1,"gone") end))`); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"a12bc def", "2 two", "3 three", "two", "x Exc · k Keep", "name data"} {
		if got := strings.TrimSpace(ansi.Strip(f.lines[i])); got != want {
			t.Errorf("row %d: %q, want %q", i+1, got, want)
		}
	}
}

// covers: LUA-WIDGET-001
func TestMenuCell(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="demo.sample.widget",title="Menu",
 methods={choose={title="Choice",run=function()end}},
 draw=function(self,f)self.cache.list=f:row(4):list{items={"one","two","three"},selected=2} end,
 menu=function(self,at)
  if at==nil then return {} end
  return {{"choose",title=string.format("%d/%d/%d",at.x,at.y,self.cache.list:at(at.x,at.y))}}
 end}`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": `rex.plugin{name="demo",module="demo"}`} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	c := LoadConfig(filepath.Join(dir, "init.lua"), LoadOptions{LoadBlockPlugins: true})
	defer c.Close()
	if n := len(c.BlockTypes()); n != 1 {
		t.Fatal(c.Diagnostics)
	}
	b := c.BlockTypes()[0].NewBlock("block:test", nil, nil, BlockHooks{})
	defer b.Close()
	ctx := context.Background()
	if e := b.Create(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Draw(ctx, 30, 10, nil); e != nil {
		t.Fatal(e)
	}
	got, e := b.Call(ctx, "menu", []byte(`{"at":{"x":0,"y":3}}`))
	if e != nil {
		t.Fatal(e)
	}
	item := got.(map[string]any)["items"].([]any)[0].(map[string]any)
	if item["title"] != "1/4/2" {
		t.Fatal(item)
	}
	if _, e := b.Call(ctx, "menu", []byte(`{"at":{"x":2}}`)); e == nil {
		t.Fatal("incomplete cell accepted")
	}
}
