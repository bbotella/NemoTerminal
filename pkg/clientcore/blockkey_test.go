// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import "testing"

// covers: LUA-BLOCKKEY-001
func TestBlockKey(t *testing.T) {
	for in, want := range map[string]string{
		"?": "?", "A": "A", "λ": "λ", "shift+y": "Y", "ctrl+shift+c": "ctrl+C", "alt+shift+ctrl+super+up": "ctrl+alt+shift+super+up",
		"shift+space": "shift+space", "PageUp": "pgup", "page_down": "pgdown", "del": "delete", "escape": "esc", "cmd+x": "super+x", "ctrl++": "ctrl++", "option+!": "alt+!",
	} {
		got, err := BlockKey(in, false)
		if err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"shift+1", "shift+/", "shift+ä", "[KeyB]", "f18", "mod+j", "meta+m", "foo", "ctrl+", " ", "a>b"} {
		if got, err := BlockKey(in, false); err == nil {
			t.Errorf("accepted %q as %q", in, got)
		}
	}
	for in, want := range map[string]string{"f18": "[F18]", "[KeyB]": "[KeyB]"} {
		if got, err := BlockKey(in, true); err != nil || got != want {
			t.Error(in, got, err)
		}
	}
	for _, tc := range []struct {
		ev   KeyEvent
		want string
	}{
		{KeyEvent{Key: "key_y", Mods: "shift", Text: "Z", UnshiftedCodepoint: 'z'}, "Z"},
		{KeyEvent{Key: "digit_2", Mods: "shift", Text: "?", UnshiftedCodepoint: '2'}, "?"},
		{KeyEvent{Key: "key_v", Mods: "shift+ctrl", UnshiftedCodepoint: 'v'}, "ctrl+V"},
		{KeyEvent{Key: "slash", Mods: "shift+ctrl", UnshiftedCodepoint: '/'}, "ctrl+shift+/"},
		{KeyEvent{Key: "space", Mods: "shift", Text: " "}, "shift+space"},
		{KeyEvent{Key: "page_up"}, "pageup"},
		{KeyEvent{Key: "escape"}, "esc"},
	} {
		if got := BlockEventKey(tc.ev); got != tc.want {
			t.Errorf("%+v => %q, want %q", tc.ev, got, tc.want)
		}
	}
}

// covers: LUA-BLOCKKEY-001
func TestNamedBindingKeys(t *testing.T) {
	for in, want := range map[string]string{
		"escape":         "esc",
		"arrow_up":       "up",
		"page_down":      "pagedown",
		"pause":          "pause",
		"ctrl+caps_lock": "ctrl+caps_lock",
		"numpad_add":     "numpad_add",
		"print_screen":   "print_screen",
		"scroll_lock":    "scroll_lock",
		"f25":            "f25",
	} {
		k, err := NormalizeKey(in)
		if err != nil || k != want {
			t.Error(in, k, err)
		}
	}
	for _, in := range []string{"f26", "f35", "printscreen", "numlock", "capslock", "numpad1"} {
		if _, err := NormalizeKey(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}
