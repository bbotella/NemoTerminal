// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keymatch

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
)

func key(s string) keyenc.Key {
	var k keyenc.Key
	k.Action = "press"
	parts := strings.Split(s, "+")
	name := parts[len(parts)-1]
	k.Mods = strings.Join(parts[:len(parts)-1], "+")
	switch name {
	case "esc":
		k.Key = "escape"
	case "left":
		k.Key = "arrow_left"
	default:
		k.Key = "key_" + name
		k.UnshiftedCodepoint = int(name[0])
	}
	return k
}

func bind(mode, action, args string, keys ...string) Binding {
	b := Binding{Keys: keys, Action: action, Mode: mode}
	if args != "" {
		b.Args = json.RawMessage(args)
	}
	return b
}

// outcome writes a result compactly: "pass", "-", or the action with its
// prefix.
func outcome(r Result) string {
	switch r.Kind {
	case Pass:
		return "pass"
	case Consumed:
		return "-"
	}
	if len(r.Prefix) > 0 {
		return r.Binding.Action + "[" + strings.Join(r.Prefix, ",") + "]"
	}
	return r.Binding.Action
}

func run(m *Matcher, keys ...string) string {
	var out []string
	for _, k := range keys {
		out = append(out, outcome(m.Key(key(k))))
	}
	return strings.Join(out, " ")
}

var can = func(a string) bool { return !strings.HasPrefix(a, "app.") }

// covers: KEY-MATCH-002
func TestSequences(t *testing.T) {
	// Top of each stack first, as client.keymap lists them.
	km := Keymap{Bindings: []Binding{
		bind("", "seq.deep", "", "ctrl+x", "ctrl+k", "s"),
		bind("", "seq.c", "", "ctrl+b", "c"),
		bind("", "client.key.forward", "", "ctrl+b", "x"),
		bind("", "lower.ctrlb", "", "ctrl+b"), // below a sequence: never fires
		bind("", "app.zoom", "", "ctrl+z"),    // not performable: skipped
		bind("", "low.zoom", "", "ctrl+z"),
		bind("", "app.only", "", "ctrl+q"),
		bind("", "single", "", "ctrl+s"),
	}}
	m := New(km, can)
	cases := []struct {
		keys []string
		want string
	}{
		{[]string{"ctrl+b", "c"}, "- seq.c[ctrl+b]"},
		{[]string{"ctrl+b", "x"}, "- client.key.forward[ctrl+b]"},
		{[]string{"ctrl+b", "y"}, "- pass"}, // the last key goes on
		{[]string{"ctrl+b", "esc"}, "- -"},  // Escape cancels
		{[]string{"ctrl+x", "ctrl+k", "s"}, "- - seq.deep[ctrl+x,ctrl+k]"},
		{[]string{"ctrl+z"}, "low.zoom"},
		{[]string{"ctrl+q"}, "pass"},
		{[]string{"ctrl+s", "a"}, "single pass"},
	}
	for _, c := range cases {
		if got := run(m, c.keys...); got != c.want {
			t.Errorf("%v: %s, want %s", c.keys, got, c.want)
		}
	}
	// The newer of a single key and a sequence on the same key wins.
	m = New(Keymap{Bindings: []Binding{bind("", "zoom", "", "cmd+k"), bind("", "switch", "", "cmd+k", "s")}}, can)
	if got := run(m, "cmd+k", "s"); got != "zoom pass" {
		t.Errorf("single key above a sequence: %s", got)
	}
}

// covers: KEY-MATCH-003
func TestModes(t *testing.T) {
	km := Keymap{
		Bindings: []Binding{
			bind("", "client.mode.enter", `{"name":"resize"}`, "ctrl+r"),
			bind("", "client.mode.enter", `{"name":"vi","once":true}`, "ctrl+v"),
			bind("", "root.h", "", "h"),
			bind("", "root.l", "", "l"),
			bind("resize", "resize.left", "", "left"),
			bind("resize", "client.mode.exit", "", "q"),
			bind("resize", "client.mode.enter", `{"name":"vi"}`, "ctrl+v"),
			bind("vi", "vi.g", "", "g", "g"),
			bind("vi", "vi.j", "", "j"),
			bind("vi", "client.mode.exit_all", "", "x"),
		},
		Modes: []Mode{{Name: "resize", Exclusive: true, Blocked: [][]string{{"l"}}}, {Name: "vi"}},
	}
	cases := []struct {
		keys []string
		want string
	}{
		{[]string{"left", "ctrl+r", "left", "h", "l", "q", "h"}, "pass - resize.left - - - root.h"},
		{[]string{"ctrl+r", "esc", "h"}, "- - root.h"},
		// once: leave after one of the mode's own keys performs
		{[]string{"ctrl+v", "h", "j", "j"}, "- root.h vi.j pass"},
		// sequences in a mode
		{[]string{"ctrl+v", "g", "g", "j"}, "- - vi.g[g] pass"},
		// modes stack: the newest is checked first; exit_all leaves all
		{[]string{"ctrl+r", "ctrl+v", "j", "left", "x", "left"}, "- - vi.j resize.left - pass"},
		{[]string{"ctrl+r", "ctrl+v", "esc", "esc", "h"}, "- - - - root.h"},
	}
	for _, c := range cases {
		m := New(km, can)
		if got := run(m, c.keys...); got != c.want {
			t.Errorf("%v: %s, want %s", c.keys, got, c.want)
		}
	}
	// A new keymap keeps the modes it still has.
	m := New(km, can)
	run(m, "ctrl+r")
	m2 := New(km, can)
	m2.KeepModes(m)
	if got := strings.Join(m2.Modes(), ","); got != "resize" {
		t.Errorf("modes after reload: %q", got)
	}
}

// covers: TUI-SCROLL-001
func TestEnterModeByClient(t *testing.T) {
	km := Keymap{
		Bindings: []Binding{
			bind("", "root.j", "", "j"),
			bind("scroll", "scroll.down", "", "j"),
			bind("scroll", "scroll.exit", "", "q"),
		},
		Modes: []Mode{{Name: "scroll", Exclusive: true}},
	}
	m := New(km, func(string) bool { return true })
	if r := m.Key(key("j")); r.Binding.Action != "root.j" {
		t.Fatalf("before: %+v", r)
	}
	m.EnterMode("scroll")
	if !m.InMode("scroll") {
		t.Fatal("not in the mode")
	}
	if r := m.Key(key("j")); r.Binding.Action != "scroll.down" {
		t.Errorf("in the mode: %+v", r)
	}
	if r := m.Key(key("x")); r.Kind != Consumed {
		t.Errorf("an unbound key in an exclusive mode: %+v", r)
	}
	m.ExitMode("scroll")
	m.ExitMode("scroll") // not active: nothing
	if m.InMode("scroll") {
		t.Fatal("still in the mode")
	}
	if r := m.Key(key("j")); r.Binding.Action != "root.j" {
		t.Errorf("after: %+v", r)
	}
}

// covers: TUI-PREVIEW-001
func TestBlockScope(t *testing.T) {
	km := Keymap{Bindings: []Binding{
		{Keys: []string{"J"}, Action: "demo.fs.next", BlockType: "demo.fs"},
		{Keys: []string{"j"}, Action: "demo.fs.prev", BlockType: "demo.fs"},
		{Keys: []string{"?"}, Action: "demo.fs.help", BlockType: "demo.fs"},
		{Keys: []string{"[KeyB]"}, Action: "demo.fs.physical", BlockType: "demo.fs"},
		{Keys: []string{"j"}, Action: "fallback"},
	}}
	m := New(km, nil)
	check := func(k keyenc.Key, want string) {
		t.Helper()
		if got := outcome(m.Key(k)); got != want {
			t.Fatalf("%v: %s want %s", k, got, want)
		}
	}
	check(key("j"), "fallback")
	m.SetBlockType("demo.fs")
	check(key("j"), "demo.fs.prev")
	check(key("shift+j"), "demo.fs.next")
	check(key("b"), "demo.fs.physical")
	k := key("shift+2")
	k.Text = "?"
	check(k, "demo.fs.help")
	m.SetBlockType("demo.term")
	check(k, "pass")
	check(key("j"), "fallback")
}
