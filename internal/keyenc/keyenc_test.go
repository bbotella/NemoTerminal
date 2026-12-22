// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import "testing"

// covers: TERM-KEY-001
func TestEncode(t *testing.T) {
	cases := []struct {
		name string
		k    Key
		want string
	}{
		{"enter", Key{Key: "enter", Action: "press"}, "\r"},
		{"release sends nothing", Key{Key: "enter", Action: "release"}, ""},
		{"ctrl+c", Key{Key: "key_c", Mods: "ctrl", UnshiftedCodepoint: 'c', Action: "press"}, "\x03"},
		{"ctrl+shift+a", Key{Key: "key_a", Mods: "shift+ctrl", UnshiftedCodepoint: 'a', Action: "press"}, ""}, // as the reference: nothing
		{"alt+x", Key{Key: "key_x", Mods: "alt", UnshiftedCodepoint: 'x', Action: "press"}, "\x1bx"},
		{"option+a composed", Key{Key: "key_a", Mods: "alt", ConsumedMods: "alt", Text: "å", UnshiftedCodepoint: 'a', Action: "press"}, "å"},
		{"text", Key{Key: "key_g", Text: "g", UnshiftedCodepoint: 'g', Action: "press"}, "g"},
		{"shift+tab", Key{Key: "tab", Mods: "shift", Action: "press"}, "\x1b[Z"},
		{"f5", Key{Key: "f5", Action: "press"}, "\x1b[15~"},
		{"f1", Key{Key: "f1", Action: "press"}, "\x1bOP"},
		{"page_down", Key{Key: "page_down", Action: "press"}, "\x1b[6~"},
		{"up", Key{Key: "arrow_up", Action: "press"}, "\x1b[A"},
		{"ctrl+alt+up", Key{Key: "arrow_up", Mods: "ctrl+alt", Action: "press"}, "\x1b[1;7A"},
		{"super+k sends nothing", Key{Key: "key_k", Mods: "super", UnshiftedCodepoint: 'k', Action: "press"}, ""},
		{"space", Key{Key: "space", Text: " ", UnshiftedCodepoint: 32, Action: "press"}, " "},
		{"ctrl+[", Key{Key: "bracket_left", Mods: "ctrl", UnshiftedCodepoint: '[', Action: "press"}, ""}, // as the reference: nothing
		{"repeat acts like press", Key{Key: "enter", Action: "repeat"}, "\r"},
		{"backspace", Key{Key: "backspace", Action: "press"}, "\x7f"},
		// Checked against the reference by the outside compatibility
		// report on 10284cf; TestKeyencMatchesGhostty covers the rest.
		{"shift+enter", Key{Key: "enter", Mods: "shift", Action: "press"}, "\x1b[27;2;13~"},
		{"ctrl+enter", Key{Key: "enter", Mods: "ctrl", Action: "press"}, "\x1b[27;5;13~"},
		{"ctrl+tab", Key{Key: "tab", Mods: "ctrl", Action: "press"}, "\x1b[27;5;9~"},
		{"f13", Key{Key: "f13", Action: "press"}, "\x1b[25~"},
		{"super+up", Key{Key: "arrow_up", Mods: "super", Action: "press"}, "\x1b[1;9A"},
		{"shift+f3", Key{Key: "f3", Mods: "shift", Action: "press"}, "\x1b[13;2~"},
	}
	for _, c := range cases {
		if got := string(Encode(c.k)); got != c.want {
			t.Errorf("%s: Encode = %q, want %q", c.name, got, c.want)
		}
	}
}

// covers: TERM-KEY-001
func TestModsRoundTrip(t *testing.T) {
	if s := ParseMods("ctrl+shift").String(); s != "shift+ctrl" {
		t.Fatalf("canonical order = %q", s)
	}
}

func FuzzEncode(f *testing.F) {
	f.Add("key_a", "ctrl", "a", 97, "press")
	f.Add("f12", "shift+alt", "", 0, "repeat")
	f.Fuzz(func(t *testing.T, key, mods, text string, cp int, action string) {
		_ = Encode(Key{Key: key, Mods: mods, Text: text, UnshiftedCodepoint: cp, Action: action})
	})
}

// TestEncodeCursorKeys covers application cursor keys (DECCKM): unmodified
// arrows, Home and End use SS3 (TERM-KEY-001).
func TestEncodeCursorKeys(t *testing.T) {
	app := Modes{CursorKeys: true}
	for key, want := range map[string]string{"arrow_up": "\x1bOA", "home": "\x1bOH", "end": "\x1bOF", "insert": "\x1b[2~"} {
		if got := string(EncodeModes(Key{Key: key, Action: "press"}, app)); got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
	if got := string(EncodeModes(Key{Key: "arrow_up", Mods: "shift", Action: "press"}, app)); got != "\x1b[1;2A" {
		t.Errorf("shift+up: %q", got)
	}
}

// TestXterm keeps the attach UI's encoding of typed keys (TUI-KEY-001).
func TestXterm(t *testing.T) {
	for _, c := range []struct {
		k    Key
		want string
	}{
		{Key{Key: "bracket_left", Mods: "ctrl", UnshiftedCodepoint: '['}, "\x1b"},
		{Key{Key: "key_m", Mods: "ctrl", UnshiftedCodepoint: 'm'}, "\r"},
		{Key{Key: "key_i", Mods: "ctrl", UnshiftedCodepoint: 'i'}, "\t"},
		{Key{Key: "key_a", Mods: "shift+ctrl", UnshiftedCodepoint: 'a'}, "\x01"},
		{Key{Key: "enter"}, "\r"},
		{Key{Key: "arrow_up", Mods: "ctrl"}, "\x1b[1;5A"},
	} {
		if got := string(Xterm(c.k)); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.k.Mods, c.k.Key, got, c.want)
		}
	}
}
