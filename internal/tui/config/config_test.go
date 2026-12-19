// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
)

// covers: TUI-CFG-001
func TestParse(t *testing.T) {
	c, err := Parse("client.lua", []byte(`
settings.sidebar = false
settings.wheel_lines = 2 + 3
ui.set("border", "ascii")
settings.prefix = "Control+A"
theme.tab_active = { fg = "black", bg = "#102030", bold = true, underline = true }
theme.border = { fg = 244 }
formats["status.time"] = "{time:%a} {{x}}"
formats["action.ui.new_tab"] = "Open a tab"
bind["cmd+shift+T"] = "ui.new_tab"
bind["scroll/x"] = { "ui.copy", { stay = true } }
bind["ctrl+shift+a>t"] = { action = "ui.goto_tab", args = { index = 2 } }
bind["ctrl+shift+q"] = false
ui.unbind("scroll/q", "ui.scroll_exit")
local n = settings.wheel_lines
settings.palette_recent = n * 2
`))
	if err != nil {
		t.Fatal(err)
	}
	s := c.Settings
	if s.Sidebar || s.WheelLines != 5 || s.Border != "ascii" || s.Prefix != "ctrl+a" || s.PaletteRecent != 10 {
		t.Errorf("settings %+v", s)
	}
	if st := c.Theme["tab_active"]; st.Fg != ansi.Black || st.Attrs != uv.AttrBold || st.Underline != uv.UnderlineSingle {
		t.Errorf("tab_active %+v", st)
	} else if r, g, b, _ := st.Bg.RGBA(); r>>8 != 0x10 || g>>8 != 0x20 || b>>8 != 0x30 {
		t.Errorf("bg %v", st.Bg)
	}
	if c.Theme["border"].Fg != ansi.IndexedColor(244) || c.Theme["tab"] != DefaultTheme()["tab"] {
		t.Error("theme entries")
	}
	if got := c.Text("status.time"); !strings.HasSuffix(got, " {x}") || len(got) != 7 {
		t.Errorf("status.time %q", got)
	}
	if c.Formats["action.ui.new_tab"] != "Open a tab" {
		t.Error("action title")
	}
	want := []keymatch.Binding{
		{Keys: []string{"shift+cmd+t"}, Action: "ui.new_tab"},
		{Keys: []string{"x"}, Mode: "scroll", Action: "ui.copy", Args: json.RawMessage(`{"stay":true}`)},
		{Keys: []string{"ctrl+shift+a", "t"}, Action: "ui.goto_tab", Args: json.RawMessage(`{"index":2}`)},
	}
	if !reflect.DeepEqual(c.Bindings, want) {
		t.Errorf("bindings %+v", c.Bindings)
	}
	wantR := []Removal{{Keys: []string{"ctrl+shift+q"}}, {Keys: []string{"q"}, Mode: "scroll", Action: "ui.scroll_exit"}}
	if !reflect.DeepEqual(c.Removals, wantR) {
		t.Errorf("removals %+v", c.Removals)
	}
}

// Mistakes are reported naming the line.
//
// covers: TUI-CFG-003
func TestParseErrors(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"settings.sidebar = true\nsettings.nope = 1", `client.lua:2: there is no setting "nope"`},
		{"\n\nsettings.wheel_lines = 0", "client.lua:3: settings.wheel_lines takes a number from 1 to 100, not 0"},
		{"settings.wheel_lines = 1.5", "client.lua:1: settings.wheel_lines takes a whole number, not 1.5"},
		{"settings.sidebar = 'yes'", `client.lua:1: settings.sidebar takes true or false, not "yes"`},
		{"settings.border = 'fancy'", `client.lua:1: settings.border takes one of "rounded", "single", "double", "heavy", "ascii", not "fancy"`},
		{"settings.prefix = 'ctrl+nope'", `client.lua:1: settings.prefix: unknown key "nope"`},
		{"theme.tabs = {}", `client.lua:1: there is no theme entry "tabs"`},
		{"theme.tab = { fg = 'pink' }", `client.lua:1: theme.tab.fg: unknown colour "pink"`},
		{"theme.tab = { size = 2 }", `client.lua:1: theme.tab: unknown field "size"`},
		{"theme.tab = 'red'", `client.lua:1: theme.tab takes a table`},
		{"formats.tab = '{nope}'", `client.lua:1: formats["tab"] has no placeholder {nope}; it has {label}, {index}`},
		{"formats['message.no_pane'] = '{x}'", `client.lua:1: formats["message.no_pane"] has no placeholders, not {x}`},
		{"formats.tab = '{label'", `client.lua:1: formats["tab"]: a lone brace`},
		{"formats.nope = 'x'", `client.lua:1: there is no format "nope"`},
		{"bind['ctrl+nope'] = 'ui.new_tab'", `client.lua:1: bind["ctrl+nope"]: unknown key "nope"`},
		{"bind['ctrl+t'] = 3", `client.lua:1: bind["ctrl+t"] takes an action's name`},
		{"bind['ctrl+t'] = { 'ui.x', 3 }", `client.lua:1: bind["ctrl+t"]: the arguments are a table of names`},
		{"ui.set('nope', 1)", `client.lua:1: ui.set: there is no setting "nope"`},
		{"x = 1\nsettings.sidebar = = 1", "client.lua line:2"},
		{"error('mine')", "client.lua:1: mine"},
		{"io.open('/etc/passwd')", "client.lua:1: attempt to index a non-table object(nil)"},
		{"os.execute('true')", "client.lua:1: attempt to call a non-function object"},
		{"while true do end", "client.lua ran longer than"},
	} {
		_, err := Parse("client.lua", []byte(c.src))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.src, err, c.want)
		}
	}
}

// Every line of the template, uncommented, gives the defaults again.
//
// covers: TUI-CFG-001
func TestTemplate(t *testing.T) {
	defaults := []keymatch.Binding{
		{Keys: []string{"shift+cmd+p"}, Action: "ui.palette"},
		{Keys: []string{"ctrl+u"}, Mode: "scroll", Action: "ui.scroll_page_up", Args: json.RawMessage(`{"pages":0.5}`)},
		{Keys: []string{"shift+4"}, Mode: "scroll", Action: "ui.cursor_line_end"},
	}
	tmpl := Template(defaults, []ActionDoc{{"ui.palette", "Command palette"}})
	if _, err := Parse("client.lua", []byte(tmpl)); err != nil {
		t.Fatalf("the template as written: %v", err)
	}
	var lines []string
	for _, l := range strings.Split(tmpl, "\n") {
		for _, p := range []string{"-- settings.", "-- theme.", "-- formats[", "-- bind["} {
			if strings.HasPrefix(l, p) {
				l = strings.TrimPrefix(l, "-- ")
			}
		}
		lines = append(lines, l)
	}
	c, err := Parse("client.lua", []byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatalf("the template uncommented: %v", err)
	}
	d := Default()
	if c.Settings != d.Settings {
		t.Errorf("settings %+v, want %+v", c.Settings, d.Settings)
	}
	for k, v := range d.Theme {
		if !reflect.DeepEqual(c.Theme[k], v) {
			t.Errorf("theme %s: %+v, want %+v", k, c.Theme[k], v)
		}
	}
	if !reflect.DeepEqual(c.Formats, d.Formats) {
		t.Errorf("formats differ")
	}
	if !reflect.DeepEqual(c.Bindings, defaults) {
		t.Errorf("bindings %+v", c.Bindings)
	}
	for _, s := range settings {
		if !strings.Contains(tmpl, "-- settings."+s.name+" = ") {
			t.Errorf("the template leaves out %s", s.name)
		}
	}
}

// covers: TUI-CFG-002
func TestExpand(t *testing.T) {
	now := time.Date(2026, 3, 4, 15, 6, 7, 0, time.UTC)
	for _, c := range []struct{ in, want string }{
		{"{label}!", "tabs!"},
		{"{time}", "15:06"},
		{"{time:%Y-%m-%d %I:%M:%S %p %a %b %j %%}", "2026-03-04 03:06:07 PM Wed Mar 063 %"},
		{"{{label}} {missing}.", "{label} ."},
		{"plain", "plain"},
	} {
		if got := Expand(c.in, map[string]string{"label": "tabs"}, now); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
	// Every default format uses only its own placeholders.
	for _, f := range formats {
		if err := checkFormat(f, f.def); err != nil {
			t.Error(err)
		}
	}
}

// covers: TUI-CFG-001
func TestLoadAndPath(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	if p := DefaultPath(get, "/home/u"); p != "/home/u/.config/nemo/client.lua" {
		t.Error(p)
	}
	env["XDG_CONFIG_HOME"] = "/x"
	if p := DefaultPath(get, "/home/u"); p != "/x/nemo/client.lua" {
		t.Error(p)
	}
	env["NEMO_CONFIG_DIR"] = dir
	p := DefaultPath(get, "/home/u")
	if p != filepath.Join(dir, "client.lua") {
		t.Error(p)
	}
	c, err := Load(p)
	if err != nil || c.Exists || c.Settings != DefaultSettings() {
		t.Fatalf("no file: %+v %v", c, err)
	}
	if err := os.WriteFile(p, []byte("settings.mouse = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(p)
	if err != nil || !c.Exists || c.Settings.Mouse || c.Path != p {
		t.Fatalf("file: %+v %v", c, err)
	}
}

// print must not write to stdout, which under nemo attach is the UI's
// screen; it collects what it is given.
func TestPrintCollects(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	c, err := Parse("client.lua", []byte(`print("hello", 2) print(nil)`))
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Errorf("print wrote %q to stdout", out)
	}
	if want := []string{"hello\t2", "nil"}; !slices.Equal(c.Printed, want) {
		t.Errorf("Printed = %q, want %q", c.Printed, want)
	}
}

// covers: TUI-TPL-001
func TestUITemplate(t *testing.T) {
	c, err := Parse("client.lua", []byte(`
ui.template{ name = "dev", args = { dir = "/src" }, layout = { split = "right", { cwd = "{dir}", label = "ed" }, {} } }
ui.template{ name = "dev", layout = "htop" }
ui.template{ name = "proj", windows = { { label = "a", layout = {} }, "top" } }
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Templates) != 2 || c.Templates[0].Name != "dev" || c.Templates[0].Windows[0].Layout.Command[2] != "htop" ||
		!c.Templates[1].Session || len(c.Templates[1].Windows) != 2 {
		t.Errorf("templates %+v", c.Templates)
	}
	if _, err := Parse("client.lua", []byte("\nui.template{ name = \"x\", layout = { split = \"up\", {}, {} } }\n")); err == nil ||
		!strings.Contains(err.Error(), "client.lua:2:") || !strings.Contains(err.Error(), `split is "right" or "down"`) {
		t.Errorf("a mistake: %v", err)
	}
	// The example in the written file parses once uncommented.
	tmpl := Template(nil, nil)
	i := strings.Index(tmpl, "--   ui.template{")
	var src []string
	for _, l := range strings.Split(tmpl[i:], "\n") {
		if !strings.HasPrefix(l, "--   ") {
			break
		}
		src = append(src, strings.TrimPrefix(l, "--   "))
	}
	if c, err := Parse("client.lua", []byte(strings.Join(src, "\n"))); err != nil || len(c.Templates) != 1 {
		t.Errorf("the example: %v", err)
	}
}
