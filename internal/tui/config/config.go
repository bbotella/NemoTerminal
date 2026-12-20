// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package config loads the terminal UI's own configuration, client.lua
// (TUI-CFG-001..004): settings, colours, text formats and key bindings,
// in a Lua state of the UI's own. A file of plain assignments is enough:
//
//	settings.sidebar = false
//	theme.tab_active = { fg = "black", bg = "cyan", bold = true }
//	formats["status.time"] = "{time:%a %H:%M} "
//	bind["ctrl+shift+t"] = "ui.new_tab"
//	bind["ctrl+shift+q"] = false
package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// FileName is the client configuration's name in nemo's configuration
// directory.
const FileName = "client.lua"

// runLimit is how long client.lua may run.
const runLimit = 2 * time.Second

// Config is a loaded client configuration. Theme and Formats hold every
// entry, the defaults filled in.
type Config struct {
	Path     string
	Exists   bool
	Settings Settings
	Theme    map[string]uv.Style
	Formats  map[string]string
	// Bindings are the file's key bindings, above the server's keymap;
	// Removals the bindings below it that it takes away (TUI-CFG-004).
	Bindings []keymatch.Binding
	Removals []Removal
	// Templates are the file's ui.template declarations (TUI-TPL-001).
	Templates []clientcore.Template
	// Printed holds what the file passed to print, one entry a call: the UI
	// shows the last, nemo config check --client lists them all.
	Printed []string
}

// Removal takes away the bindings below the client file for keys (in a
// mode), or only those to Action when it is set.
type Removal struct {
	Keys   []string `json:"keys"`
	Mode   string   `json:"mode,omitempty"`
	Action string   `json:"action,omitempty"`
}

// Default is the configuration with no file.
func Default() *Config {
	return &Config{Settings: DefaultSettings(), Theme: DefaultTheme(), Formats: DefaultFormats()}
}

// Text is format name filled from vals (key, value pairs).
func (c *Config) Text(name string, vals ...string) string {
	f, ok := c.Formats[name]
	if !ok {
		f = DefaultFormats()[name]
	}
	if len(vals) == 0 && !strings.ContainsAny(f, "{}") {
		return f
	}
	m := make(map[string]string, len(vals)/2)
	for i := 0; i+1 < len(vals); i += 2 {
		m[vals[i]] = vals[i+1]
	}
	return Expand(f, m, time.Now())
}

// DefaultPath is where client.lua is: in $NEMO_CONFIG_DIR, else
// $XDG_CONFIG_HOME/nemo, else ~/.config/nemo.
func DefaultPath(getenv func(string) string, home string) string {
	if d := getenv("NEMO_CONFIG_DIR"); d != "" {
		return filepath.Join(d, FileName)
	}
	if d := getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "nemo", FileName)
	}
	return filepath.Join(home, ".config", "nemo", FileName)
}

// Load reads the file at path. A file that does not exist is the default
// configuration, Exists false.
func Load(path string) (*Config, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		c := Default()
		c.Path = path
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := Parse(filepath.Base(path), src)
	if err != nil {
		return nil, err
	}
	c.Path, c.Exists = path, true
	return c, nil
}

// Parse runs a client configuration; name is what errors call it.
func Parse(name string, src []byte) (*Config, error) {
	c := Default()
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	ctx, cancel := context.WithTimeout(context.Background(), runLimit)
	defer cancel()
	L.SetContext(ctx)
	openLibs(L)
	// print would write onto the UI's screen; it collects instead.
	L.SetGlobal("print", L.NewFunction(func(L *lua.LState) int {
		parts := make([]string, L.GetTop())
		for i := range parts {
			parts[i] = L.ToStringMeta(L.Get(i + 1)).String()
		}
		if len(c.Printed) < 100 {
			s := strings.Join(parts, "\t")
			if len(s) > 1024 {
				s = strings.ToValidUTF8(s[:1024], "") + "…"
			}
			c.Printed = append(c.Printed, s)
		}
		return 0
	}))
	l := &loader{c: c, L: L}
	l.install()
	fn, err := L.Load(bytes.NewReader(src), name)
	if err != nil {
		return nil, cleanError(err)
	}
	L.Push(fn)
	if err := L.PCall(0, 0, nil); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s ran longer than %v", name, runLimit)
		}
		return nil, cleanError(err)
	}
	return c, nil
}

// cleanError drops Lua's stack trace.
func cleanError(err error) error {
	var ae *lua.ApiError
	if errors.As(err, &ae) && ae.Object != nil {
		return errors.New(strings.TrimSpace(ae.Object.String()))
	}
	return err
}

// openLibs opens what a configuration needs: base, table, string, math
// and the clock and environment of os.
func openLibs(L *lua.LState) {
	for _, lib := range []struct {
		name string
		f    lua.LGFunction
	}{{lua.BaseLibName, lua.OpenBase}, {lua.TabLibName, lua.OpenTable}, {lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath}, {lua.OsLibName, lua.OpenOs}} {
		L.Push(L.NewFunction(lib.f))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	os := L.GetGlobal("os").(*lua.LTable)
	keep := L.NewTable()
	for _, n := range []string{"clock", "date", "difftime", "getenv", "time"} {
		keep.RawSetString(n, os.RawGetString(n))
	}
	L.SetGlobal("os", keep)
	for _, n := range []string{"dofile", "loadfile", "load", "loadstring", "module", "require"} {
		L.SetGlobal(n, lua.LNil)
	}
}

type loader struct {
	c *Config
	L *lua.LState
}

// install sets the globals client.lua writes to: settings, theme, formats
// and bind, which check each assignment as it is made, and ui.
func (l *loader) install() {
	L := l.L
	l.proxy("settings", func(k string) lua.LValue {
		st, ok := findSetting(k)
		if !ok {
			return lua.LNil
		}
		return toLua(L, st.get(&l.c.Settings))
	}, func(k string, v lua.LValue) error { return l.setSetting(k, v) })
	l.proxy("theme", func(k string) lua.LValue {
		if st, ok := l.c.Theme[k]; ok {
			return styleTable(L, st)
		}
		return lua.LNil
	}, func(k string, v lua.LValue) error { return l.setTheme(k, v) })
	l.proxy("formats", func(k string) lua.LValue {
		if f, ok := l.c.Formats[k]; ok {
			return lua.LString(f)
		}
		return lua.LNil
	}, func(k string, v lua.LValue) error { return l.setFormat(k, v) })
	l.proxy("bind", func(string) lua.LValue { return lua.LNil }, func(k string, v lua.LValue) error {
		if v == lua.LFalse || v == lua.LNil {
			return l.unbind(k, "")
		}
		switch v := v.(type) {
		case lua.LString:
			return l.bind(k, string(v), lua.LNil)
		case *lua.LTable:
			action, _ := v.RawGetInt(1).(lua.LString)
			if a, ok := v.RawGetString("action").(lua.LString); ok {
				action = a
			}
			args := v.RawGetInt(2)
			if a := v.RawGetString("args"); a != lua.LNil {
				args = a
			}
			if action == "" {
				return fmt.Errorf("bind[%q]: a table names the action first, as { \"ui.copy\", { stay = true } }", k)
			}
			return l.bind(k, string(action), args)
		}
		return fmt.Errorf("bind[%q] takes an action's name, { ACTION, ARGS } or false, not %s", k, describe(fromLua(v)))
	})
	ui := L.NewTable()
	fn := func(name string, f func(*lua.LState) error) {
		ui.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			if err := f(L); err != nil {
				L.RaiseError("ui.%s: %s", name, err.Error())
			}
			return 0
		}))
	}
	fn("set", func(L *lua.LState) error { return l.setSetting(L.CheckString(1), L.Get(2)) })
	fn("theme", func(L *lua.LState) error { return l.setTheme(L.CheckString(1), L.Get(2)) })
	fn("format", func(L *lua.LState) error { return l.setFormat(L.CheckString(1), L.Get(2)) })
	fn("bind", func(L *lua.LState) error { return l.bind(L.CheckString(1), L.CheckString(2), L.Get(3)) })
	fn("unbind", func(L *lua.LState) error { return l.unbind(L.CheckString(1), L.OptString(2, "")) })
	fn("template", func(L *lua.LState) error { return l.template(L.Get(1)) })
	L.SetGlobal("ui", ui)
}

// proxy makes a global table whose reads and writes go through get and
// set, so a mistake is reported at the line that made it.
func (l *loader) proxy(name string, get func(string) lua.LValue, set func(string, lua.LValue) error) {
	L := l.L
	t, mt := L.NewTable(), L.NewTable()
	mt.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		L.Push(get(L.CheckString(2)))
		return 1
	}))
	mt.RawSetString("__newindex", L.NewFunction(func(L *lua.LState) int {
		k, ok := L.Get(2).(lua.LString)
		if !ok {
			L.RaiseError("%s takes names as keys, not %s", name, L.Get(2).Type())
		}
		if err := set(string(k), L.Get(3)); err != nil {
			L.RaiseError("%s", err.Error())
		}
		return 0
	}))
	L.SetMetatable(t, mt)
	L.SetGlobal(name, t)
}

func (l *loader) setSetting(k string, v lua.LValue) error {
	st, ok := findSetting(k)
	if !ok {
		return fmt.Errorf("there is no setting %q (nemo config client lists them)", k)
	}
	val, err := st.check(fromLua(v))
	if err != nil {
		return err
	}
	st.set(&l.c.Settings, val)
	return nil
}

func (l *loader) setTheme(k string, v lua.LValue) error {
	if !findTheme(k) {
		return fmt.Errorf("there is no theme entry %q (nemo config client lists them)", k)
	}
	t, ok := fromLua(v).(map[string]any)
	if !ok {
		if _, isList := fromLua(v).([]any); !isList {
			return fmt.Errorf("theme.%s takes a table such as { fg = \"green\", bold = true }, not %s", k, describe(fromLua(v)))
		}
		t = map[string]any{} // an empty table reads as an empty list
	}
	st, err := parseStyle(k, t)
	if err != nil {
		return err
	}
	l.c.Theme[k] = st
	return nil
}

func (l *loader) setFormat(k string, v lua.LValue) error {
	f, ok := findFormat(k)
	if !ok {
		return fmt.Errorf("there is no format %q (nemo config client lists them)", k)
	}
	s, ok := v.(lua.LString)
	if !ok {
		return fmt.Errorf("formats[%q] takes a string, not %s", k, describe(fromLua(v)))
	}
	if f.vars != nil || !actionTitle.MatchString(k) {
		if err := checkFormat(f, string(s)); err != nil {
			return err
		}
	}
	l.c.Formats[k] = string(s)
	return nil
}

func parseKeys(k string) (clientcore.ParsedBinding, error) {
	p, err := clientcore.ParseBinding(k)
	if err != nil {
		return p, fmt.Errorf("bind[%q]: %v", k, err)
	}
	return p, nil
}

func (l *loader) bind(k, action string, args lua.LValue) error {
	p, err := parseKeys(k)
	if err != nil {
		return err
	}
	if action == "" {
		return fmt.Errorf("bind[%q]: no action", k)
	}
	b := keymatch.Binding{Keys: p.Keys, Mode: p.Mode, Action: action}
	if args != lua.LNil {
		a := fromLua(args)
		if _, isList := a.([]any); isList && len(a.([]any)) == 0 {
			a = map[string]any{}
		}
		if _, ok := a.(map[string]any); !ok {
			return fmt.Errorf("bind[%q]: the arguments are a table of names, not %s", k, describe(a))
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return fmt.Errorf("bind[%q]: %v", k, err)
		}
		b.Args = raw
	}
	// A later binding for the same keys replaces an earlier one.
	out := l.c.Bindings[:0]
	for _, o := range l.c.Bindings {
		if o.Mode != b.Mode || strings.Join(o.Keys, " ") != strings.Join(b.Keys, " ") {
			out = append(out, o)
		}
	}
	l.c.Bindings = append(out, b)
	return nil
}

func (l *loader) unbind(k, action string) error {
	p, err := parseKeys(k)
	if err != nil {
		return err
	}
	out := l.c.Bindings[:0]
	for _, o := range l.c.Bindings {
		if o.Mode != p.Mode || strings.Join(o.Keys, " ") != strings.Join(p.Keys, " ") || (action != "" && o.Action != action) {
			out = append(out, o)
		}
	}
	l.c.Bindings = out
	l.c.Removals = append(l.c.Removals, Removal{Keys: p.Keys, Mode: p.Mode, Action: action})
	return nil
}

// fromLua converts a Lua value: nil, bool, float64, string, []any for a
// table with only a list part, else map[string]any.
func fromLua(v lua.LValue) any {
	switch v := v.(type) {
	case lua.LBool:
		return bool(v)
	case lua.LNumber:
		return float64(v)
	case lua.LString:
		return string(v)
	case *lua.LTable:
		if n := v.MaxN(); n > 0 {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, fromLua(v.RawGetInt(i)))
			}
			return list
		}
		m := map[string]any{}
		empty := true
		v.ForEach(func(k, val lua.LValue) {
			empty = false
			m[k.String()] = fromLua(val)
		})
		if empty {
			return []any{}
		}
		return m
	}
	return nil
}

func toLua(L *lua.LState, v any) lua.LValue {
	switch v := v.(type) {
	case bool:
		return lua.LBool(v)
	case int:
		return lua.LNumber(v)
	case string:
		return lua.LString(v)
	}
	return lua.LNil
}

func styleTable(L *lua.LState, st uv.Style) *lua.LTable {
	t := L.NewTable()
	if c := colorLua(st.Fg); c != "" {
		t.RawSetString("fg", lua.LString(strings.Trim(c, `"`)))
	}
	if c := colorLua(st.Bg); c != "" {
		t.RawSetString("bg", lua.LString(strings.Trim(c, `"`)))
	}
	for n, a := range attrNames {
		if st.Attrs&a != 0 {
			t.RawSetString(n, lua.LTrue)
		}
	}
	return t
}

// ---- the template ----------------------------------------------------------

// ActionDoc is an action as the template lists it.
type ActionDoc struct{ Name, Title string }

// Template is a client.lua that lists every setting, colour and format
// with its default, and the default bindings, all commented out (nemo
// config client).
func Template(defaults []keymatch.Binding, actions []ActionDoc) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w(`-- client.lua: the configuration of nemo's terminal UI (nemo attach).
--
-- Each line below is commented out and shows the default: remove the
-- leading "-- " to change it. This is Lua, so values can be computed, but
-- plain assignments are enough. The UI loads the file again when it is
-- saved (and with ui.reload_config); a mistake is reported, naming its
-- line, and the configuration before it stays. Check the file with
-- "nemo config check --client". Every server the UI connects to shares it;
-- none of them reads it.

-- Settings ------------------------------------------------------------------

`)
	def := DefaultSettings()
	for _, s := range settings {
		v := s.get(&def)
		val := fmt.Sprint(v)
		if str, ok := v.(string); ok {
			val = fmt.Sprintf("%q", str)
		}
		doc := s.doc
		if s.kind == "choice" {
			doc += " (" + strings.Join(s.choices, ", ") + ")"
		}
		w("-- %s\n-- settings.%s = %s\n\n", wrap(doc, "-- "), s.name, val)
	}
	w(`-- Colours -------------------------------------------------------------------
--
-- A style is a table: fg and bg are colours, either one of the terminal's
-- sixteen by name (%s),
-- a number from 0 to 255 or "#rrggbb"; underline, bold, faint, italic,
-- blink, reverse and strikethrough are true or false. A style replaces
-- the default as a whole.

`, strings.Join(colorNames, ", "))
	for _, e := range themeEntries {
		w("-- theme.%s = %s  -- %s\n", e.name, styleLua(e.def), e.doc)
	}
	w(`
-- Text ----------------------------------------------------------------------
--
-- Everything the UI writes by itself. {name} is a value, {time:%%H:%%M} the
-- time in strftime notation, {{ and }} are braces. formats["action.NAME"]
-- renames an action in the palette.

`)
	for _, f := range formats {
		vars := ""
		if len(f.vars) > 0 {
			vars = "; {" + strings.Join(f.vars, "}, {") + "}"
		}
		w("-- %s%s\n-- formats[%q] = %q\n\n", wrap(f.doc, "-- "), vars, f.name, f.def)
	}
	w(`-- Key bindings --------------------------------------------------------------
--
-- A binding is written bind["KEYS"] = "ACTION", or { "ACTION", { ARGS } },
-- and false takes one away. KEYS are modifiers and a key, such as
-- "ctrl+shift+t", "cmd+k" or "shift+4" (not "$"), a sequence such as
-- "ctrl+shift+a>t", or "MODE/KEYS" for a mode: scroll mode's keys are in
-- "scroll". These bindings come before the server's keymap. The defaults:

`)
	sorted := append([]keymatch.Binding(nil), defaults...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Mode < sorted[j].Mode })
	for _, d := range sorted {
		keys := strings.Join(d.Keys, ">")
		if d.Mode != "" {
			keys = d.Mode + "/" + keys
		}
		if len(d.Args) > 0 {
			w("-- bind[%q] = { %q, %s }\n", keys, d.Action, luaArgs(d.Args))
		} else {
			w("-- bind[%q] = %q\n", keys, d.Action)
		}
	}
	w("\n-- The UI's actions:\n")
	for _, a := range actions {
		w("--   %-28s %s\n", a.Name, a.Title)
	}
	w("-- \"nemo config actions\" lists the server's.\n")
	w(`
-- Templates -----------------------------------------------------------------
--
-- A template lays out a tab (layout = ...) or a whole session (windows =
-- { ... }), for ui.new_tab_from, ui.new_session_from and ui.apply_template.
-- One named "default" is what new tabs and sessions get. A pane is a table
-- of command (a list, or a string run by sh), cwd, env and label, or a
-- string alone as its command; {} is a shell. A split is split = "right"
-- or "down", an optional ratio for two, and its panes in order. {name} in
-- a field is an argument: give its default in args, or list its name to
-- ask for it (in a command string its value goes in quoted, as one word;
-- in a command list, as it is).
-- Templates in init.lua (rex.template{...}) are offered too;
-- one here wins over a server one of the same name.
--
--   ui.template{
--     name = "dev", description = "Editor, build and shell",
--     args = { dir = "/home/me/code" },
--     layout = { split = "right", ratio = 0.6,
--       { command = { "nvim", "." }, cwd = "{dir}", label = "editor" },
--       { split = "down", { command = "make watch", cwd = "{dir}" }, { cwd = "{dir}" } } },
--   }
`)
	return b.String()
}

// luaArgs writes JSON arguments as a Lua table.
func luaArgs(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "{}"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var f []string
	for _, k := range keys {
		v := m[k]
		if s, ok := v.(string); ok {
			f = append(f, fmt.Sprintf("%s = %q", k, s))
		} else {
			f = append(f, fmt.Sprintf("%s = %v", k, v))
		}
	}
	return "{ " + strings.Join(f, ", ") + " }"
}

// wrap breaks s into lines of about 76 columns, each after the first
// starting with prefix.
func wrap(s, prefix string) string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && len(line)+1+len(word) > 74 {
			lines = append(lines, line)
			line = word
			continue
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	lines = append(lines, line)
	return strings.Join(lines, "\n"+prefix)
}

// template is ui.template{name=, description=, args=, label=, layout= |
// windows=}: a template for this UI on every server (TUI-TPL-001).
func (l *loader) template(v lua.LValue) error {
	t, err := clientcore.ParseTemplate(templateValue(v))
	if err != nil {
		return err
	}
	for i, old := range l.c.Templates {
		if old.Name == t.Name {
			l.c.Templates = append(l.c.Templates[:i], l.c.Templates[i+1:]...)
			break
		}
	}
	l.c.Templates = append(l.c.Templates, t)
	return nil
}

// templateValue converts a declaration as init.lua's side does
// (LUA-JSON-001): a table keyed 1..n alone is a list, any other table,
// the empty one too, an object whose numeric keys become "1", "2"...
func templateValue(v lua.LValue) any {
	switch v := v.(type) {
	case lua.LBool:
		return bool(v)
	case lua.LNumber:
		return float64(v)
	case lua.LString:
		return string(v)
	case *lua.LTable:
		n, count := v.MaxN(), 0
		v.ForEach(func(lua.LValue, lua.LValue) { count++ })
		if n > 0 && n == count {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, templateValue(v.RawGetInt(i)))
			}
			return list
		}
		m := map[string]any{}
		v.ForEach(func(k, val lua.LValue) { m[k.String()] = templateValue(val) })
		return m
	}
	return nil
}

// OpenLibs gives L the libraries client.lua has: base, table, string,
// math and a few os functions, without loading files or modules.
func OpenLibs(L *lua.LState) { openLibs(L) }
