// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import "testing"

// covers: KEY-MATCH-001
func TestKeyNames(t *testing.T) {
	cases := []struct {
		k                 KeyEvent
		logical, physical string
		has, hasNot       []string
	}{
		{KeyEvent{Key: "key_g", Mods: "ctrl", UnshiftedCodepoint: 'g'}, "ctrl+g", "ctrl+[KeyG]", []string{"ctrl+g", "ctrl+[KeyG]"}, []string{"g"}},
		{KeyEvent{Key: "key_a", Mods: "shift", Text: "A", UnshiftedCodepoint: 'a'}, "shift+a", "shift+[KeyA]", []string{"shift+a"}, []string{"a"}},
		{KeyEvent{Key: "digit_5", Mods: "shift", Text: "%", UnshiftedCodepoint: '5'}, "shift+5", "shift+[Digit5]", []string{"shift+5", "%"}, nil},
		{KeyEvent{Key: "escape"}, "esc", "[Escape]", []string{"esc", "escape"}, nil},
		{KeyEvent{Key: "tab", UnshiftedCodepoint: 9}, "\t", "[Tab]", []string{"tab"}, nil},
		{KeyEvent{Key: "space", UnshiftedCodepoint: ' '}, "space", "[Space]", []string{"space"}, nil},
		{KeyEvent{Key: "arrow_up", Mods: "ctrl,shift"}, "ctrl+shift+up", "ctrl+shift+[ArrowUp]", nil, nil},
		{KeyEvent{Key: "page_down", Mods: "super"}, "cmd+pagedown", "cmd+[PageDown]", nil, nil},
		{KeyEvent{Key: "f5", Mods: "alt"}, "alt+f5", "alt+[F5]", nil, nil},
	}
	for _, c := range cases {
		n := KeyNames(c.k)
		if n.Logical != c.logical || n.Physical != c.physical {
			t.Errorf("%+v: names %q %q, want %q %q", c.k, n.Logical, n.Physical, c.logical, c.physical)
		}
		for _, h := range c.has {
			if !n.Has(h) {
				t.Errorf("%+v: %q missing from %q", c.k, h, n.All)
			}
		}
		for _, h := range c.hasNot {
			if n.Has(h) {
				t.Errorf("%+v: %q wrongly in %q", c.k, h, n.All)
			}
		}
	}
}
