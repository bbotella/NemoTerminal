// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import "testing"

// covers: TERM-KEY-001 (key events match the reference CLI's, as traced)
func TestParseKeyMatchesReference(t *testing.T) {
	cases := map[string]KeyEvent{
		"enter":        {Key: "enter", Action: "press"},
		"ctrl+c":       {Key: "key_c", Mods: "ctrl", UnshiftedCodepoint: 99, Action: "press"},
		"ctrl+shift+a": {Key: "key_a", Mods: "shift+ctrl", UnshiftedCodepoint: 97, Action: "press"},
		"alt+x":        {Key: "key_x", Mods: "alt", UnshiftedCodepoint: 120, Action: "press"},
		"shift+tab":    {Key: "tab", Mods: "shift", Action: "press"},
		"f5":           {Key: "f5", Action: "press"},
		"G":            {Key: "key_g", Text: "g", UnshiftedCodepoint: 103, Action: "press"},
		"page_down":    {Key: "page_down", Action: "press"},
		"cmd+k":        {Key: "key_k", Mods: "super", UnshiftedCodepoint: 107, Action: "press"},
		"space":        {Key: "space", Text: " ", UnshiftedCodepoint: 32, Action: "press"},
		"ctrl+[":       {Key: "bracket_left", Mods: "ctrl", UnshiftedCodepoint: 91, Action: "press"},
	}
	for in, want := range cases {
		got, err := ParseKey(in)
		if err != nil || got != want {
			t.Errorf("ParseKey(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	if _, err := ParseKey("ctrl+nosuch"); err == nil {
		t.Error("unknown key accepted")
	}
}

// covers: TERM-KEYNAME-001
func TestTypedPhysicalKeys(t *testing.T) {
	for in, want := range map[string]KeyEvent{
		"shift+j":           {Key: "key_j", Mods: "shift", ConsumedMods: "shift", Text: "J", UnshiftedCodepoint: 'j', Action: "press"},
		"[KeyQ]":            {Key: "key_q", Text: "q", UnshiftedCodepoint: 'q', Action: "press"},
		"shift+[Slash]":     {Key: "slash", Text: "?", UnshiftedCodepoint: '/', Mods: "shift", ConsumedMods: "shift", Action: "press"},
		"shift+1":           {Key: "digit_1", Text: "!", UnshiftedCodepoint: '1', Mods: "shift", ConsumedMods: "shift", Action: "press"},
		"shift+space":       {Key: "space", Text: " ", UnshiftedCodepoint: ' ', Mods: "shift", ConsumedMods: "shift", Action: "press"},
		"ctrl++":            {Key: "unidentified", Mods: "ctrl", UnshiftedCodepoint: '+', Action: "press"},
		"ctrl+shift+[KeyC]": {Key: "key_c", Mods: "shift+ctrl", UnshiftedCodepoint: 'c', Action: "press"},
		"[NumpadAdd]":       {Key: "numpad_add", Action: "press"},
		"media_play_pause":  {Key: "media_play_pause", Action: "press"},
		"arrow_left":        {Key: "arrow_left", Action: "press"},
		"f25":               {Key: "f25", Action: "press"},
	} {
		got, err := ParseKey(in)
		if err != nil || got != want {
			t.Errorf("%s = %+v (%v), want %+v", in, got, err, want)
		}
		want.Action = "release"
		want.Text, want.ConsumedMods = "", ""
		if got.WithAction("release") != want {
			t.Errorf("release of %s is %+v", in, got.WithAction("release"))
		}
	}
	for _, bad := range []string{"f26", "f0", "return", "shift+?", "[AltRight]", "foo/j", "a>b"} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
