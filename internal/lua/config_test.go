// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// writeConfig writes files into a temp dir and returns init.lua's path.
func writeConfig(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "init.lua")
}

func load(t *testing.T, src string) *Config {
	t.Helper()
	c := LoadConfig(writeConfig(t, map[string]string{"init.lua": src}), LoadOptions{})
	t.Cleanup(c.Close)
	return c
}

func diagStrings(ds []Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.String())
	}
	return out
}

func wantDiags(t *testing.T, got []Diagnostic, want ...string) {
	t.Helper()
	g := diagStrings(got)
	if !reflect.DeepEqual(g, want) {
		t.Errorf("diagnostics:\n got  %q\n want %q", g, want)
	}
}

// covers: CFG-FILE-001, CFG-LOAD-001
func TestLoadMissingAndEnvironment(t *testing.T) {
	c := LoadConfig(filepath.Join(t.TempDir(), "nope.lua"), LoadOptions{})
	if c.Exists || c.Failed || len(c.Diagnostics) != 0 {
		t.Fatalf("missing file: exists=%v failed=%v diags=%v", c.Exists, c.Failed, c.Diagnostics)
	}
	if c.Hash != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("hash of nothing = %s", c.Hash)
	}
	var out bytes.Buffer
	path := writeConfig(t, map[string]string{
		"init.lua": `print("v", _VERSION, nemo == rex)
local ok, err = pcall(io.popen, "ls")
print(ok, err)
ok, err = pcall(os.execute, "ls")
print(ok)
local k = require("keys")
print(k.answer)`,
		"keys.lua": `rex.bind("cmd+k", "x") return { answer = 42 }`,
	})
	c = LoadConfig(path, LoadOptions{Stdout: &out})
	defer c.Close()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if lines[0] != "v\tLua 5.1\ttrue" {
		t.Errorf("print = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "false\t") || !strings.Contains(lines[1], "init.lua:2: io.popen is not available") {
		t.Errorf("io.popen: %q", lines[1])
	}
	if lines[2] != "false" || lines[3] != "42" {
		t.Errorf("os.execute / require: %q", lines[2:])
	}
	if len(c.Bindings) != 1 || c.Rel(c.Bindings[0].Source) != "keys.lua:1" {
		t.Errorf("required file binding: %+v", c.Bindings)
	}
}

// covers: CFG-LOAD-002, CFG-LOAD-003
func TestLoadDiagnostics(t *testing.T) {
	c := load(t, `rex.bind("cmd+y", "pane.zoom")
rex.bind("foo", "x")
rex.bind({}, "x")
rex.unbind("cmd+t")
rex.set("bogus.key", 1)
rex.on("terminal.bell", function() end)
local r, e = rex.call("session.list")
assert(r == nil and e:match("no client in scope"))
local v, e2 = rex.session.view{}
assert(v == nil)
assert(type(rex.sleep) == "function" and rex.wait == nil and rex.args == nil and rex.session_id == nil)
assert(rex.exec ~= nil and rex.layout ~= nil)
`)
	if c.Failed {
		t.Fatalf("load failed: %v", c.Diagnostics)
	}
	wantDiags(t, c.Diagnostics,
		`error init.lua:2: unknown key "foo"`,
		`error init.lua:3: rex.bind: expected a string, got table`,
		`warning init.lua:5: rex.set: this version of Rex does not know the setting "bogus.key", so this line has no effect`,
		`warning init.lua:7: rex.call: the configuration file cannot call session.list here: there is no client in scope`,
		`warning init.lua:9: rex.session.view: the configuration file cannot call session.view here: there is no client in scope`,
		`warning: 1 rex.on handler here does nothing. Handlers in init.lua run from a later version of Rex`,
	)
	if len(c.Bindings) != 1 || len(c.Removals) != 1 {
		t.Errorf("bindings=%d removals=%d", len(c.Bindings), len(c.Removals))
	}
}

// covers: CFG-LOAD-002
func TestLoadFatal(t *testing.T) {
	c := load(t, "rex.bind(\n")
	if !c.Failed || len(c.Diagnostics) != 1 || !strings.HasSuffix(c.Diagnostics[0].Message, "at EOF:   syntax error") || c.Diagnostics[0].Source != "" {
		t.Errorf("syntax error: failed=%v %+v", c.Failed, c.Diagnostics)
	}
	path := writeConfig(t, map[string]string{
		"init.lua":  "rex.bind(\"cmd+k\", \"a\")\nrequire(\"keys2\")\nerror(\"stop\")\nrex.bind(\"cmd+l\",\"b\")\n",
		"keys2.lua": "rex.bind(\"cmd+j\", \"b\")\nrex.bind(\"bad key\", \"b\")\n",
	})
	c = LoadConfig(path, LoadOptions{})
	defer c.Close()
	if !c.Failed || len(c.Bindings) != 2 {
		t.Errorf("runtime error: failed=%v bindings=%d", c.Failed, len(c.Bindings))
	}
	wantDiags(t, c.Diagnostics, `error keys2.lua:2: unknown key "bad key"`, `error init.lua:3: stop`)
}

// covers: KEY-BIND-001, KEY-BIND-002, KEY-MODE-001
func TestBindErrors(t *testing.T) {
	c := load(t, `rex.bind("cmd+a", "a41", "notatable")
rex.bind("cmd+b", 5)
rex.bind("cmd+c")
rex.bind("cmd+hyper", "x", 7)
rex.bind("resize/q", function() end)
rex.bind("x>y", function() return true end)
rex.mode("Bad")
`)
	wantDiags(t, c.Diagnostics,
		`error init.lua:1: rex.bind: expected a table, got string`,
		`error init.lua:2: rex.bind: expected an action name or function, got number`,
		`error init.lua:3: rex.bind: expected an action name or function, got nil`,
		`error init.lua:4: rex.bind: expected a table, got number`,
		`error init.lua:5: rex.bind: "resize/q" binds a function, but a binding in a mode can only bind an action by name, so define one with rex.action and bind that`,
		`error init.lua:7: rex.mode: mode name "Bad" has a character outside a-z, 0-9, "_" and "-"`,
	)
	if c.Diagnostics[4].Mode != "resize" {
		t.Errorf("mode field = %q", c.Diagnostics[4].Mode)
	}
	if len(c.Bindings) != 1 || c.Bindings[0].ActionName() != "client.key.forward" {
		t.Errorf("function binding: %+v", c.Bindings)
	}
}

// covers: KEY-MODE-002
func TestModeArgumentErrors(t *testing.T) {
	c := load(t, `rex.mode("vi", { exclusive = true })
rex.mode("vi", { exclusive = "yes" })
rex.mode("vi", { zz = 1, exclusive = false, yy = 2 })
rex.mode("a", 5)
rex.mode("b", { [1] = true })
rex.mode("c", { zz = 1, exclusive = 1 })
rex.mode(5)
rex.mode()
rex.mode("")
rex.mode("Bad")
rex.mode("d")
`)
	if c.Failed {
		t.Fatal("a malformed rex.mode stopped the file")
	}
	wantDiags(t, c.Diagnostics,
		`error init.lua:2: rex.mode: option "exclusive" must be a boolean, got string`,
		`warning init.lua:3: rex.mode: option "yy" is not supported by this version of Rex and was ignored`,
		`warning init.lua:3: rex.mode: option "zz" is not supported by this version of Rex and was ignored`,
		`warning init.lua:3: mode "vi" is already declared at `+filepath.Join(filepath.Dir(c.Path), "init.lua")+`:1, so this declaration replaces its options`,
		`error init.lua:4: rex.mode: expected a table, got number`,
		`error init.lua:5: rex.mode: option names must be strings, got number`,
		`error init.lua:6: rex.mode: option "exclusive" must be a boolean, got number`,
		`error init.lua:7: rex.mode: expected a string, got number`,
		`error init.lua:8: rex.mode: expected a string, got nil`,
		`error init.lua:9: rex.mode: a mode needs a name`,
		`error init.lua:10: rex.mode: mode name "Bad" has a character outside a-z, 0-9, "_" and "-"`,
	)
	if c.Diagnostics[3].Mode != "vi" {
		t.Errorf("redeclare warning mode = %q", c.Diagnostics[3].Mode)
	}
	var names []string
	for _, m := range c.Modes {
		names = append(names, m.Name)
		if m.Name == "vi" && m.Exclusive {
			t.Error("the later declaration did not replace exclusive")
		}
	}
	if !reflect.DeepEqual(names, []string{"vi", "d"}) {
		t.Errorf("modes = %v, want [vi d]", names)
	}
}

// covers: KEY-UNBIND-002, KEY-UNBIND-001, CFG-KEYMAP-002
func TestUnbindArgumentErrors(t *testing.T) {
	c := load(t, `rex.bind("vi/x", "pane.zoom")
rex.bind("5", "pane.zoom")
rex.unbind({ key = "cmd+k" })
rex.unbind({ mode = "vi", key = "x" })
rex.unbind({ mode = 5 })
rex.unbind({ mode = "" })
rex.unbind({})
rex.unbind({ mode = "Bad" })
rex.unbind(true)
rex.unbind()
rex.unbind("cmd+k", 5)
rex.unbind("cmd+k", {})
rex.unbind(5)
rex.unbind({ mode = "vi" })
`)
	if c.Failed {
		t.Fatal("a malformed rex.unbind stopped the file")
	}
	const want = "expected { mode = name } or a binding from rex.bindings"
	wantDiags(t, c.Diagnostics,
		`error init.lua:3: rex.unbind: `+want+`, but the table has the field "key"`,
		`error init.lua:4: rex.unbind: `+want+`, but the table has the field "key"`,
		`error init.lua:5: rex.unbind: field "mode" must be a string, got number`,
		`error init.lua:6: rex.unbind: `+want,
		`error init.lua:7: rex.unbind: `+want,
		`error init.lua:8: rex.unbind: mode name "Bad" has a character outside a-z, 0-9, "_" and "-"`,
		`error init.lua:9: rex.unbind: expected a string, got boolean`,
		`error init.lua:10: rex.unbind: expected a string, got nil`,
		`error init.lua:11: rex.unbind: expected an action name or function, got number`,
		`error init.lua:12: rex.unbind: expected an action name or function, got table`,
	)
	// rex.unbind(5) removed the binding of "5"; the mode table form
	// removed vi/x and counts as a removal.
	if len(c.Bindings) != 0 || len(c.Removals) != 2 {
		t.Errorf("bindings=%d removals=%d, want 0 and 2", len(c.Bindings), len(c.Removals))
	}
	km := c.Keymap(KeymapRequest{Defaults: []KeymapLayer{{Name: "app", Bindings: []KeymapBinding{
		{Keys: []string{"x"}, Action: "pane.zoom", Mode: "vi"},
		{Keys: []string{"y"}, Action: "pane.zoom", Mode: "other"},
	}}}}, nil)
	if len(km.Bindings) != 1 || km.Bindings[0].Mode != "other" {
		t.Errorf("keymap bindings = %+v, want only other/y", km.Bindings)
	}
	for _, d := range km.Diagnostics {
		if strings.Contains(d.Message, "vi") {
			t.Errorf("unexpected keymap warning %q", d.Message)
		}
	}

	c = load(t, "rex.unbind(\"cmd+k\", \"\")\nrex.bind(\"cmd+j\", 5)\n")
	if !c.Failed {
		t.Error("an empty action name did not stop the file")
	}
	wantDiags(t, c.Diagnostics, `error init.lua:1: action name is required`)
}

// covers: KEY-BIND-003, CFG-LOAD-002
func TestBindRaises(t *testing.T) {
	for _, tc := range []struct{ call, msg string }{
		{`rex.bind("cmd+j", "")`, "action name is required"},
		{`rex.bind("cmd+hyper", "", 7)`, "action name is required"},
		{`rex.bind("cmd+j", "x", { f = print })`, "binding arguments: cannot encode Lua function as JSON"},
		{`rex.bind("cmd+hyper", "x", { t = coroutine.create(print) })`, "binding arguments: cannot encode Lua thread as JSON"},
		{`rex.bind("r/j", function() end, { x = 0/0 })`, "binding arguments: cannot encode infinity or NaN as JSON"},
		{`rex.bind("cmd+j", "x", { { x = 1/0 } })`, "binding arguments: cannot encode infinity or NaN as JSON"},
		{`local t = {}; t.t = t; rex.bind("cmd+j", "x", t)`, "binding arguments: cannot encode a table that contains itself"},
		{`rex.bind("cmd+j", "x", { a = { [true] = 1 } })`, "binding arguments: cannot encode Lua table key boolean as JSON object key"},
		{`rex.bind("cmd+j", "x", { [{}] = 1 })`, "binding arguments: cannot encode Lua table key table as JSON object key"},
	} {
		c := load(t, tc.call+"\nrex.bind(\"cmd+hyper\", \"x\")\n")
		if !c.Failed || len(c.Bindings) != 0 {
			t.Errorf("%s: failed=%v bindings=%d, want a failed load without bindings", tc.call, c.Failed, len(c.Bindings))
		}
		wantDiags(t, c.Diagnostics, "error init.lua:1: "+tc.msg)
	}

	// Caught by pcall, the error leaves the rest of the file running and
	// notes nothing; tables that do have a JSON form still bind.
	c := load(t, `local ok, err = pcall(rex.bind, "cmd+j", "x", { f = print })
rex.bind("cmd+k", "x", { ok = ok, err = err, [1.5] = 1, m = rex.match.uuid })
`)
	if c.Failed || len(c.Diagnostics) != 0 || len(c.Bindings) != 1 {
		t.Fatalf("pcall: failed=%v diags=%q bindings=%d", c.Failed, diagStrings(c.Diagnostics), len(c.Bindings))
	}
	args := c.Bindings[0].Args.(map[string]any)
	if args["ok"] != false || !strings.HasSuffix(args["err"].(string), "init.lua:1: binding arguments: cannot encode Lua function as JSON") {
		t.Errorf("pcall args: %v", args)
	}
	if _, ok := args["1.5"]; !ok {
		t.Errorf("number key: %v", args)
	}
}

// covers: KEY-UNBIND-001, KEY-INTRO-001, KEY-MODE-001, CFG-KEYMAP-003
func TestUnbindModesAndIntrospection(t *testing.T) {
	var out bytes.Buffer
	path := writeConfig(t, map[string]string{"init.lua": `rex.bind("cmd+alt+ctrl+shift+x", "o1")
rex.bind("cmd+k", "k1")
rex.bind("cmd+k", "k2")
rex.bind("cmd+j", "j1", { a = 1 })
rex.unbind("cmd+j")
rex.bind("cmd+m", "m1")
rex.unbind("cmd+m", "zz")
rex.unbind("grow/left")
rex.bind("grow/right", "pane.resize")
rex.mode("grow", { exclusive = true })
rex.mode("other")
rex.unbind{ mode = "nomode" }
rex.bind("vi/h", "h")
rex.unbind{ mode = "vi" }
local b = rex.bindings()
print(#b, b[1].key, b[1].action, b[1].source:match("init.lua:1$") ~= nil)
print(#rex.bindings{ key = "cmd+k" }, #rex.bindings{ action = "k2" }, #rex.bindings{ mode = "grow" })
local m = rex.modes()
print(#m, m[1].name, m[1].exclusive)
print("unbound", rex.unbind("cmd+k"))
rex.bind("ctrl+b>c", "seqc")
rex.unbind("ctrl+b")
rex.bind("cmd+q", "q")
print("one", rex.unbind(rex.bindings{ key = "cmd+q" }[1]))
`})
	c := LoadConfig(path, LoadOptions{Stdout: &out})
	defer c.Close()
	want := "5\tctrl+alt+shift+cmd+x\to1\ttrue\n2\t1\t1\n2\tgrow\ttrue\nunbound\t2\none\t1\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	km := c.Keymap(KeymapRequest{}, nil)
	var keys []string
	for _, b := range km.Bindings {
		keys = append(keys, ParsedKey{Mode: b.Mode, Keys: b.Keys}.Display()+"="+b.Action)
	}
	wantKeys := []string{"ctrl+b c=seqc", "grow/right=pane.resize", "cmd+m=m1", "ctrl+alt+shift+cmd+x=o1"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Errorf("bindings = %q, want %q", keys, wantKeys)
	}
	wantDiags(t, km.Diagnostics,
		`warning init.lua:5: nothing is bound to "cmd+j"`,
		`warning init.lua:7: "zz" is not bound to "cmd+m"`,
		`warning init.lua:20: nothing is bound to "cmd+k"`,
		`warning init.lua:22: nothing is bound to "ctrl+b"`,
		`warning init.lua:11: mode "other" is declared but nothing is bound in it`,
	)
	wantModes := []KeymapMode{{Name: "grow", Exclusive: true, Blocked: [][]string{{"left"}}}, {Name: "other"}}
	if !reflect.DeepEqual(km.Modes, wantModes) {
		t.Errorf("modes = %+v", km.Modes)
	}
}

// covers: CFG-ACTION-001, CFG-ACTION-002
func TestActions(t *testing.T) {
	c := load(t, `rex.action{ name = "hello", title = "Hello", args = { name = "string", n = "number?" }, run = function() end }
rex.action{ name = "raw", title = "Raw", args = { type = "object", properties = { x = { type = "integer" } } }, run = function() end }
rex.action{ name = "Bad.Name", title = "B", run = function() end }
rex.action{ name = "notitle", run = function() end }
rex.action{ name = "Upper", title = "U", run = function() end }
rex.action{ name = "badarg", title = "B", args = { a = "str" }, run = function() end }
rex.action{ name = "hello", title = "Hello2", run = function() end }
`)
	if len(c.Diagnostics) != 5 {
		t.Fatalf("diagnostics: %q", diagStrings(c.Diagnostics))
	}
	for i, want := range []string{
		`error init.lua:3: rex.action: action name "Bad.Name": a dotted name belongs to a client or a block type`,
		`error init.lua:4: rex.action: field "title" is required`,
		`error init.lua:5: rex.action: action name "Upper" has a character outside a-z, 0-9 and "_"`,
		`error init.lua:6: rex.action: args: argument "a": unknown type "str"`,
	} {
		if got := c.Diagnostics[i].String(); got != want {
			t.Errorf("diag %d = %q, want %q", i, got, want)
		}
	}
	if !strings.HasPrefix(c.Diagnostics[4].Message, `action "hello" is already defined at /`) {
		t.Errorf("duplicate: %q", c.Diagnostics[4].Message)
	}
	acts := c.LuaActions()
	if len(acts) != 2 || acts[0].Name != "hello" || acts[0].Title != "Hello2" || acts[0].Args != nil {
		t.Errorf("actions = %+v", acts)
	}
	c2 := load(t, `rex.action{ name = "hello", title = "Hello", args = { name = "string", n = "number?" }, run = function() end }`)
	a := c2.LuaActions()[0]
	b, _ := json.Marshal(a)
	want := `{"name":"hello","kind":"lua","title":"Hello","category":"Actions","args":{"additionalProperties":false,"properties":{"n":{"type":"number"},"name":{"type":"string"}},"required":["name"],"type":"object"},"source":"init.lua:1"}`
	if string(b) != want {
		t.Errorf("action JSON:\n%s\nwant\n%s", b, want)
	}
}

// covers: CFG-SET-001, CFG-LOAD-004
func TestSettingsAndLaterCalls(t *testing.T) {
	c := load(t, `rex.set("resume.trust.codex.dir", "~/src")
rex.set(5, 1)
rex.action{ name = "setx", title = "S", run = function() rex.set("a", 1) end }
rex.action{ name = "bindx", title = "B", run = function() rex.bind("cmd+k", "x") end }
`)
	if len(c.Settings) != 1 || c.Settings[0].Key != "resume.trust.codex.dir" {
		t.Errorf("settings = %+v", c.Settings)
	}
	wantDiags(t, c.Diagnostics, `error init.lua:2: rex.set: expected a string, got number`)
	_, err := c.RunAction(context.Background(), RunRequest{Name: "setx"})
	if err == nil || err.Error() != "init.lua:3: rex.set: settings can only be set while the file loads" {
		t.Errorf("rex.set later: %v", err)
	}
	_, err = c.RunAction(context.Background(), RunRequest{Name: "bindx"})
	if err == nil || !strings.Contains(err.Error(), "rex.bind: can only be called while the file loads") {
		t.Errorf("rex.bind later: %v", err)
	}
}

// covers: CFG-SET-001, CFG-SET-002
func TestResumeSettingShapes(t *testing.T) {
	c := load(t, `rex.set("resume.foo", 1)
rex.set("resume.defaults", "x")
rex.set("resume.trust.claude", nil)
rex.set("resume.trust.j", "x")
rex.set("resume.trust", 1)
rex.set("resume.defaults", false)
rex.set("resume.trust.codex", false)
rex.set("resume.trust", { a = { command = { "a" } } })
rex.set("resume.trust.x", { command = { "x", rex.match.uuid { prefix = "T-" }, rex.match.under("~/s") } })
rex.set("resume.trust.claude.flags.--model", { "keep", values = 1 })
rex.set("resume.trust", nil)
`)
	wantDiags(t, c.Diagnostics,
		`warning init.lua:1: rex.set: this version of Rex does not know the setting "resume.foo", so this line has no effect`,
		`error init.lua:2: rex.set: "resume.defaults" takes true or false, not string`,
		`error init.lua:3: rex.set("resume.trust.claude"): the value is nil; use false to remove the item`,
		`error init.lua:4: rex.set: "resume.trust.j" takes a rule table, or false to remove the rule, not string`,
		`error init.lua:5: rex.set: "resume.trust" takes a table of rules, not number`,
		`error init.lua:11: rex.set("resume.trust"): the value is nil; use false to remove the item`)
	var keys []string
	for _, s := range c.Settings {
		keys = append(keys, s.Key+" "+s.Source)
	}
	want := []string{"resume.defaults init.lua:6", "resume.trust.codex init.lua:7", "resume.trust init.lua:8",
		"resume.trust.x init.lua:9", "resume.trust.claude.flags.--model init.lua:10"}
	if strings.Join(keys, "|") != strings.Join(want, "|") {
		t.Errorf("settings %v", keys)
	}
	b, _ := json.Marshal(c.Settings[3].Value)
	if string(b) != `{"command":["x",{"match":"uuid","prefix":"T-"},{"dir":"~/s","match":"under"}]}` {
		t.Errorf("rule value %s", b)
	}
	b, _ = json.Marshal(c.Settings[4].Value)
	if string(b) != `{"1":"keep","values":1}` {
		t.Errorf("flag value %s", b)
	}
}

// fakeCaller records calls and answers from a table.
type fakeCaller struct {
	calls   []string
	answers map[string]string
	errs    map[string]error
}

func (f *fakeCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	b, _ := json.Marshal(payload)
	f.calls = append(f.calls, method+" "+string(b))
	if e, ok := f.errs[method]; ok {
		return nil, e
	}
	if a, ok := f.answers[method]; ok {
		return json.RawMessage(a), nil
	}
	return json.RawMessage(`{}`), nil
}

// covers: LUA-ACTION-001, LUA-ACTION-003
func TestRunAction(t *testing.T) {
	c := load(t, `
rex.action{ name = "hello", title = "H", run = function(ctx, args) return { greet = "hi " .. (args.name or "?"), ctx = ctx } end }
rex.action{ name = "boom", title = "B", run = function() error("boom", 0) end }
rex.action{ name = "boom2", title = "B", run = function() error("boom2") end }
rex.action{ name = "rnil", title = "R", run = function() return nil end }
rex.action{ name = "rtrue", title = "R", run = function() return true end }
rex.action{ name = "rempty", title = "R", run = function() return {} end }
rex.action{ name = "view", title = "V", run = function() local v, e = rex.session.view{} return { v = v, e = e } end }
rex.action{ name = "q", title = "Q", run = function() rex.client.queue("pane.zoom", { a = 1 }) rex.client.queue("x") return 1 end }
rex.action{ name = "inv", title = "I", run = function() return rex.invoke("hello", { name = "inv" }) end }
rex.action{ name = "ui", title = "U", run = function() return { rex.ui.input{ title = "x" } } end }
rex.action{ name = "deep", title = "D", run = function() local r, e = rex.invoke("deep") return e or r end }
`)
	ctx := context.Background()
	fc := &fakeCaller{answers: map[string]string{"session.view": `{"label":"work"}`}, errs: map[string]error{}}
	actx := ActionContext{SessionID: "session:1", BlockID: "block:2", ClientID: "client:3", Origin: "api"}
	run := func(name string, args any) (RunResult, error) {
		return c.RunAction(ctx, RunRequest{Name: name, Args: args, Ctx: actx, Caller: fc})
	}
	res, err := run("hello", map[string]any{"name": "bob"})
	b, _ := json.Marshal(res.Result)
	if err != nil || !res.HasResult || string(b) != `{"ctx":{"block_id":"block:2","client_id":"client:3","origin":"api","session_id":"session:1"},"greet":"hi bob"}` {
		t.Errorf("hello: %s %v", b, err)
	}
	if _, err := run("boom", nil); err == nil || err.Error() != "boom" {
		t.Errorf("boom: %v", err)
	}
	if _, err := run("boom2", nil); err == nil || err.Error() != "init.lua:4: boom2" {
		t.Errorf("boom2: %v", err)
	}
	for _, n := range []string{"rnil", "rtrue"} {
		if res, err := run(n, nil); err != nil || res.HasResult {
			t.Errorf("%s: %+v %v", n, res, err)
		}
	}
	if res, _ := run("rempty", nil); !res.HasResult || !reflect.DeepEqual(res.Result, map[string]any{}) {
		t.Errorf("rempty: %+v", res)
	}
	res, _ = run("view", nil)
	if b, _ := json.Marshal(res.Result); string(b) != `{"v":{"label":"work"}}` || fc.calls[0] != `session.view {"session_id":"session:1"}` {
		t.Errorf("view: %s, calls %q", b, fc.calls)
	}
	fc.errs["session.view"] = errors.New("netapi: nope")
	res, _ = run("view", nil)
	if b, _ := json.Marshal(res.Result); string(b) != `{"e":"netapi: nope"}` {
		t.Errorf("view error: %s", b)
	}
	res, _ = run("q", nil)
	if b, _ := json.Marshal(res.ClientActions); string(b) != `[{"action":"pane.zoom","args":{"a":1}},{"action":"x"}]` {
		t.Errorf("queue: %s", b)
	}
	res, _ = run("inv", nil)
	if b, _ := json.Marshal(res.Result); !strings.Contains(string(b), `"greet":"hi inv"`) {
		t.Errorf("invoke: %s", b)
	}
	res, _ = run("ui", nil)
	if b, _ := json.Marshal(res.Result); string(b) != `{"2":"no_client"}` {
		t.Errorf("ui: %s", b)
	}
	res, _ = run("deep", nil)
	if b, _ := json.Marshal(res.Result); !strings.Contains(string(b), "nest more than 16") {
		t.Errorf("deep: %s", b)
	}
	if _, err := run("nope", nil); !errors.Is(err, ErrNoAction) {
		t.Errorf("unknown: %v", err)
	}
}

// covers: LUA-ACTION-004
func TestActionTimeLimit(t *testing.T) {
	path := writeConfig(t, map[string]string{"init.lua": `rex.action{ name = "spin", title = "S", run = function() while true do end end }`})
	c := LoadConfig(path, LoadOptions{ActionTimeout: 200 * time.Millisecond})
	defer c.Close()
	start := time.Now()
	_, err := c.RunAction(context.Background(), RunRequest{Name: "spin"})
	if err == nil || !strings.Contains(err.Error(), "took longer than") || time.Since(start) > 5*time.Second {
		t.Errorf("spin: %v after %v", err, time.Since(start))
	}
}

// covers: CFG-KEYMAP-002, CFG-KEYMAP-003, KEY-SEQ-002
func TestKeymapMerge(t *testing.T) {
	c := load(t, `rex.bind("cmd+k", "pane.zom")
rex.bind("cmd+j", "pane.zoom", {bogus=1})
rex.bind("cmd+l", "aa")
rex.bind("ctrl+b>c", "pane.zoom")
rex.unbind("cmd+t")
rex.unbind("cmd+w", "client.close")
rex.action{name="aa", title="A", args={n="number"}, run=function() end}
`)
	req := KeymapRequest{
		Actions: []KeymapAction{{Name: "pane.zoom", Args: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}, {Name: "client.tab.new"}},
		Defaults: []KeymapLayer{{Name: "mac", Bindings: []KeymapBinding{
			{Keys: []string{"cmd+t"}, Action: "client.tab.new"}, {Keys: []string{"ctrl+b"}, Action: "pane.zoom"}, {Keys: []string{"cmd+w"}, Action: "client.close"}}}},
		Overrides: []KeymapLayer{{Name: "user", Bindings: []KeymapBinding{{Keys: []string{"cmd+l"}, Action: "pane.zoom"}},
			Removals: []KeymapRemoval{{Keys: []string{"cmd+j"}}}}},
	}
	known := map[string]KeymapAction{}
	for _, a := range req.Actions {
		known[a.Name] = a
	}
	for _, a := range c.LuaActions() {
		known[a.Name] = a
	}
	km := c.Keymap(req, known)
	var got []string
	for _, b := range km.Bindings {
		got = append(got, strings.Join(b.Keys, " ")+"="+b.Action+"@"+b.Source)
	}
	want := []string{"cmd+l=pane.zoom@user", "ctrl+b c=pane.zoom@init.lua:4", "cmd+l=aa@init.lua:3", "cmd+k=pane.zom@init.lua:1", "ctrl+b=pane.zoom@mac"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bindings:\n got  %q\n want %q", got, want)
	}
	wantDiags(t, km.Diagnostics,
		`warning init.lua:1: unknown action "pane.zom"`,
		`warning init.lua:3: arguments for "aa": missing required property "n"`,
		`warning mac: "ctrl+b" (mac) cannot fire, because key sequence "ctrl+b c" is bound above it (init.lua:4)`,
	)
}

// covers: LUA-SEC-002
func TestServerStateGuards(t *testing.T) {
	c := load(t, `rex.action{ name = "quit", title = "Q", run = function() os.exit(0) end }
rex.action{ name = "env", title = "E", run = function() os.setenv("PATH", "") end }
rex.action{ name = "big", title = "B", run = function() return string.rep("x", 1e10) end }
rex.action{ name = "small", title = "S", run = function() assert(#string.rep("ab", 3) == 6) end }
`)
	wantDiags(t, c.Diagnostics)
	for name, want := range map[string]string{
		"quit": "os.exit is not available",
		"env":  "os.setenv is not available",
		"big":  "string.rep: result over",
	} {
		_, err := c.RunAction(context.Background(), RunRequest{Name: name})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
	if _, err := c.RunAction(context.Background(), RunRequest{Name: "small"}); err != nil {
		t.Errorf("small string.rep: %v", err)
	}
}

// TestTerminalAndLimitSettings checks the shapes the terminal.* and limits.*
// settings take: good values are kept, others are errors and kept out.
//
// covers: CFG-SET-003, CFG-SET-004
func TestTerminalAndLimitSettings(t *testing.T) {
	c := load(t, `rex.set("limits.sessions", 200)
rex.set("limits.windows", 1)
rex.set("limits.panes", 100000)
rex.set("terminal.program", "rex")
rex.set("terminal.program_version", false)
rex.set("limits.sessions", 0)
rex.set("limits.windows", 1.5)
rex.set("limits.panes", "10")
rex.set("limits.panes", 100001)
rex.set("terminal.program", 42)
rex.set("terminal.program", "a=b")
`)
	var kept []string
	for _, s := range c.Settings {
		kept = append(kept, fmt.Sprintf("%s=%v", s.Key, s.Value))
	}
	if got, want := strings.Join(kept, " "), "limits.sessions=200 limits.windows=1 limits.panes=100000 terminal.program=rex terminal.program_version=false"; got != want {
		t.Errorf("kept %s\nwant %s", got, want)
	}
	errs := 0
	for _, d := range c.Diagnostics {
		if d.Severity == "error" {
			errs++
		}
	}
	if errs != 6 {
		t.Errorf("%d errors, want 6: %v", errs, c.Diagnostics)
	}
}

// covers: CFG-SET-005
func TestEngineSetting(t *testing.T) {
	src := `rex.set("terminal.engine", "cvt")
rex.set("terminal.engine", "fast")
rex.set("terminal.engine", 1)
rex.set("terminal.engine", "libghostty-vt")
`
	for _, c := range []struct {
		name string
		has  func(string) bool
		kept string
		errs int
	}{
		{"cvt only", func(n string) bool { return n == "cvt" }, "cvt", 3},
		{"both", func(string) bool { return true }, "cvt libghostty-vt", 2},
		{"unknown build", nil, "cvt libghostty-vt", 2},
	} {
		cfg := LoadConfig(writeConfig(t, map[string]string{"init.lua": src}), LoadOptions{HasEngine: c.has})
		var kept []string
		for _, s := range cfg.Settings {
			kept = append(kept, fmt.Sprint(s.Value))
		}
		n := 0
		for _, d := range cfg.Diagnostics {
			if d.Severity == "error" {
				n++
			}
		}
		if strings.Join(kept, " ") != c.kept || n != c.errs {
			t.Errorf("%s: kept %v with %d errors, want %q with %d: %v", c.name, kept, n, c.kept, c.errs, cfg.Diagnostics)
		}
		cfg.Close()
	}
}
