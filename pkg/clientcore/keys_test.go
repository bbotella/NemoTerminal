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
