// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// covers: LUA-WHEN-001
func TestPanelSharedKey(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="com.example.demo",title="Demo",methods={
 a={title="A",hint="Start",keys="j",when=function(self)return self.state.mode==1 end,run=function(self,args)self.state.mode=2;return "a" end},
 b={title="B",hint="Busy",keys="j",when=function(self)return false, self.state.mode==2 and "busy" or nil end,run=function(self,args)return "b" end},
 c={title="C",keys="j",hint="Continue",category="Other",when=function(self)return true end,checked=function(self)return true end,run=function(self,args)self.state.mode=1;return "c" end},
 d={title="D",run=function(self,args)return "d" end},
 e=function(self)return self.state end,
},menu=function(self)return {"a","b","c","d","shortcuts"} end,
draw=function(self,f)f:print(1,1,"Stage "..tostring(self.state.mode)); f:row(2):hints() end}`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": `rex.plugin{name="demo",module="demo"}`} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") })
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "50")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "com.example.demo"), &id)
	call := func(name string, out any) {
		t.Helper()
		c.call("block.method", o("session_id", s, "block_id", id.ID, "method", name, "args", o()), out)
	}
	type item struct {
		Action, Category string
		Checked          bool
		Reason           string `json:"disabled_reason"`
		Keys             []string
	}
	for i, want := range []string{"c", "a", "b", "b"} {
		var sc struct{ Actions []item }
		call("shortcuts", &sc)
		byKey := []string{}
		var checked bool
		for _, a := range sc.Actions {
			if a.Action == "c" && a.Checked && a.Category == "Other" {
				checked = true
			}
			if len(a.Keys) > 0 && a.Keys[0] == "j" {
				byKey = append(byKey, a.Action)
			}
			if a.Action == "b" && (i < 2 || a.Reason != "busy") {
				t.Fatalf("bad b at step %d: %+v", i, a)
			}
		}
		if len(byKey) != 1 || byKey[0] != want || !checked {
			t.Fatalf("step %d: %+v", i, sc)
		}
		c.call("client.key", o("session_id", s, "block_id", id.ID, "key", keyEv("key_j", "", 'j', "press")), nil)
	}
	var menu struct{ Items []item }
	call("menu", &menu)
	if len(menu.Items) < 1 || menu.Items[0].Reason != "busy" {
		t.Fatalf("menu %+v", menu)
	}
	bad := c.callErr("block.method", o("session_id", s, "block_id", id.ID, "method", "menu", "args", json.RawMessage(`{"at":{"x":1}}`)))
	if bad.Code != "bad_request" {
		t.Fatal(bad)
	}
}

// covers: LUA-BOUND-001
func TestPanelBoundArguments(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="com.example.demo",title="Demo",methods={
 next={title="Next",keys={"j","down"},args={by="number?",fast="boolean?"},run=function(self,args)
 self.state.n=(self.state.n or 0)+(args.by or 1)
 return {n=self.state.n,extra=args.extra} end},
 raw=function(self,args)return {n=self.state.n,empty=next(args)==nil}end,
 needed={args={by="integer"},run=function(self)error("no")end},
 },draw=function(self,f)f:hints()end}`
	const cfg = `rex.plugin{name="demo",module="demo"}
 rex.bind("u","com.example.next",{by=12,fast=false})
 rex.bind("j","com.example.next",{by=17})
 rex.bind("k","com.example.next")`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": cfg} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") })
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "50")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "com.example.demo"), &id)
	call := func(name string, args any, out any) {
		t.Helper()
		c.call("block.method", o("session_id", s, "block_id", id.ID, "method", name, "args", args), out)
	}
	var sc struct {
		Actions []struct {
			Title string
			Keys  []string
			Args  json.RawMessage
		}
	}
	call("shortcuts", o(), &sc)
	a := sc.Actions
	if len(a) < 3 || a[0].Title != "Next" || len(a[0].Keys) != 2 || a[0].Keys[0] != "k" || a[0].Keys[1] != "down" || a[1].Title != "Next: 17" || string(a[1].Args) != `{"by":17}` || a[2].Title != "Next: by 12, fast no" {
		t.Fatalf("shortcuts: %+v", sc)
	}
	var km struct {
		Actions []struct {
			Name string
			Keys []struct {
				Key  string
				Args json.RawMessage
			}
		}
	}
	c.call("client.keymap", o(), &km)
	found := false
	for _, act := range km.Actions {
		if act.Name == "com.example.next" {
			k := act.Keys
			found = len(k) == 4 && k[0].Key == "k" && k[1].Key == "j" && string(k[1].Args) == `{"by":17}` && k[2].Key == "u" && k[3].Key == "down"
			if !found {
				t.Fatalf("effective keys: %+v", k)
			}
		}
	}
	if !found {
		t.Fatal("missing action")
	}
	for _, ch := range "ujk" {
		c.call("client.key", o("session_id", s, "block_id", id.ID, "key", keyEv("key_"+string(ch), "", int(ch), "press")), nil)
	}
	var v struct {
		N, Extra int
		Empty    bool
	}
	call("raw", o("untyped", 42), &v)
	if !v.Empty || v.N != 30 {
		t.Fatalf("dispatch %+v", v)
	}
	call("next", o("by", 3, "extra", 9), &v)
	if v.Extra != 9 || v.N != 33 {
		t.Fatalf("typed %+v", v)
	}
	for _, name := range []string{"next", "needed"} {
		args := o()
		if name == "next" {
			args = o("by", "many")
		}
		e := c.callErr("block.method", o("session_id", s, "block_id", id.ID, "method", name, "args", args))
		if e.Code != "bad_request" {
			t.Fatal(e)
		}
	}
}

// covers: LUA-BLOCKKEY-001
func TestPanelLocalKeyboard(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="com.example.demo",title="Demo",methods={
 type={title="Type",keys={"Y","y","?","À","Ω","U","!","shift+/","shift+k","ctrl+shift+c","shift+up","pageup","pgdown","shift+1","shift+tab","mod+o","space","[KeyA]","ctrl+shift+y"},
 run=function(self) self.state.hits=(self.state.hits or 0)+1 end},
 get=function(self)return self.state end},
 key=function(self,ev)self.state.ev=ev.key end,
 draw=function(self,f)f:print(1,1,self.state.ev or "")end}`
	const cfg = `rex.plugin{name="demo",module="demo"}
 rex.bind("shift+k","com.example.type")
 rex.bind("shift+/","com.example.type")
 rex.bind("alt+shift+y","com.example.type")
 rex.bind("!","com.example.type")
 rex.bind("shift+space","com.example.type")
 rex.bind("shift+j","app.do")
 rex.bind("a","com.example.type")
 rex.bind("A","com.example.type")
 rex.unbind("a","com.example.type")
 rex.unbind("y","com.example.type")
 rex.unbind("up")`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": cfg} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") })
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "50")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "com.example.demo"), &id)
	var km struct {
		Actions []struct {
			Name string
			Keys []struct{ Key string }
		}
		Bindings []struct {
			Action string
			Keys   []string
		}
		Diagnostics []struct{ Severity, Message string }
	}
	c.call("client.keymap", o(), &km)
	var keys, bindings []string
	for _, a := range km.Actions {
		if a.Name == "com.example.type" {
			for _, k := range a.Keys {
				keys = append(keys, k.Key)
			}
		}
	}
	for _, b := range km.Bindings {
		bindings = append(bindings, b.Keys...)
	}
	check := func(got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q, diagnostics: %v", got, want, km.Diagnostics)
		}
	}
	check(bindings, "A", "shift+j", "shift+space", "!", "alt+Y", "K")
	check(keys, "A", "shift+space", "!", "alt+Y", "K", "Y", "?", "À", "Ω", "U", "ctrl+C", "shift+up", "pgup", "pgdown", "shift+tab", "space", "ctrl+Y")
	for i, tc := range []struct {
		code, mods string
		cp         int
		text, want string
	}{
		{"key_y", "shift", 'y', "Y", "Y"},
		{"digit_2", "shift", '2', "?", "?"},
		{"key_g", "", 'ω', "Ω", "Ω"},
		{"key_c", "ctrl+shift", 'c', "", "ctrl+C"},
		{"page_up", "", 0, "", "pageup"},
		{"space", "shift", 32, " ", "shift+space"},
	} {
		ev := keyEv(tc.code, tc.mods, tc.cp, "press")
		ev["text"] = tc.text
		c.call("client.key", o("session_id", s, "block_id", id.ID, "key", ev), nil)
		var state struct {
			Hits int
			Ev   string
		}
		c.call("block.method", o("session_id", s, "block_id", id.ID, "method", "get", "args", o()), &state)
		if state.Hits != i+1 || state.Ev != tc.want {
			t.Fatalf("step %d: %+v", i, state)
		}
	}
}

// covers: TREE-OWNERKEY-001
func TestPanelOwnerKeys(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="com.example.demo",title="Demo",methods={
 next={title="Next",keys={"j","down","up"},args={by="number?"},run=function(self,args)self.state.n=(self.state.n or 0)+(args.by or 1)end},
 get=function(self)return self.state end,
 },draw=function(self,f)f:hints()end}`
	const cfg = `rex.plugin{name="demo",module="demo"}
 rex.bind("n","com.example.next",{by=3})
 rex.bind("a","com.example.next")
 rex.unbind("j","com.example.next")`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": cfg} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") })
	a, b := dial(t, ts), dial(t, ts)
	s := a.createSession("test", cmdBlock("/bin/sleep", "50")).SessionID
	a.call("session.attach", o("session_id", s), nil)
	b.call("session.attach", o("session_id", s), nil)
	var id struct {
		ID string `json:"block_id"`
	}
	a.call("session.new_block", o("session_id", s, "flavor", "com.example.demo"), &id)
	const action = "com.example.next"
	layer := o("name", "mine", "bindings", []any{o("keys", []string{"i"}, "action", action), o("keys", []string{"shift+j"}, "action", action, "args", o("by", 5))},
		"removals", []any{o("keys", []string{"down"}, "action", action)})
	var km struct {
		Actions []struct {
			Name string
			Keys []struct{ Key string }
		}
		Bindings []struct {
			Type string `json:"block_type"`
			Keys []string
		}
	}
	a.call("client.keymap", o("overrides", []any{layer}), &km)
	var keys []string
	for _, act := range km.Actions {
		if act.Name == action {
			for _, k := range act.Keys {
				keys = append(keys, k.Key)
			}
		}
	}
	if !slices.Equal(keys, []string{"J", "i", "a", "n", "up"}) || len(km.Bindings) != 4 || km.Bindings[0].Type != "com.example" || km.Bindings[0].Keys[0] != "J" {
		t.Fatalf("keymap %v, bindings %+v", keys, km.Bindings)
	}
	check := func(want ...string) {
		t.Helper()
		var reply struct{ Actions []struct{ Keys []string } }
		b.call("block.method", o("session_id", s, "block_id", id.ID, "method", "shortcuts"), &reply)
		var got []string
		for _, act := range reply.Actions {
			got = append(got, act.Keys...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("owner shortcuts %v, want %v", got, want)
		}
	}
	own := o("session_id", s, "block_ids", []string{id.ID}, "mode", "take")
	a.call("session.own_block", own, nil)
	b.call("client.keymap", o(), nil)
	check("i", "a", "up", "J", "n", "?")
	for _, item := range []any{keyEv("key_j", "shift", 'j', "press"), keyEv("arrow_up", "alt", 0, "press")} {
		a.call("client.key", o("session_id", s, "block_id", id.ID, "key", item), nil)
	}
	var state struct{ N int }
	b.call("block.method", o("session_id", s, "block_id", id.ID, "method", "get"), &state)
	if state.N != 6 {
		t.Fatalf("dispatch %+v", state)
	}
	b.call("session.own_block", own, nil)
	check("a", "down", "up", "n", "?")
	a.call("session.own_block", own, nil)
	check("i", "a", "up", "J", "n", "?")
	a.call("client.keymap", o(), nil)
	check("a", "down", "up", "n", "?")
	// covers: TREE-KEYSOURCE-001
	// Detach both contenders. Once the queue is empty the live pane
	// advertises its own defaults, even to a caller that has a keymap.
	b.call("session.disown_block", o("session_id", s, "block_ids", []string{id.ID}), nil)
	a.call("session.disown_block", o("session_id", s, "block_ids", []string{id.ID}), nil)
	check("j", "down", "up", "?")
}

// covers: LUA-BLOCKKEY-001
func TestPanelRepeatControlKeys(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="com.example.demo",title="Demo",methods={
 next={title="Add",keys={"j","enter","esc"},repeats=true,run=function(self) self.state.n=(self.state.n or 0)+1 end},
 count=function(self)return {n=self.state.n or 0}end
 },draw=function(self,f)f:print(1,1,"Count "..(self.state.n or 0))end}`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": `rex.plugin{name="demo",module="demo"}`} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	c := dial(t, startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") }))
	s := c.createSession("repeat", cmdBlock("/bin/cat")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "com.example.demo"), &id)
	want := 0
	for _, key := range []string{"key_j", "enter", "escape"} {
		cp := 0
		if key == "key_j" {
			cp = 'j'
		}
		for _, action := range []string{"press", "repeat", "release"} {
			c.call("client.key", o("session_id", s, "block_id", id.ID, "key", keyEv(key, "", cp, action)), nil)
			if action != "release" {
				want++
			}
			var state struct{ N int }
			c.call("block.method", o("session_id", s, "block_id", id.ID, "method", "count", "args", o()), &state)
			if state.N != want {
				t.Fatalf("%s %s count=%d, want %d", key, action, state.N, want)
			}
		}
	}
}
