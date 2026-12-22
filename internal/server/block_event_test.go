// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// covers: TERM-EVENT-003
func TestPasteBytes(t *testing.T) {
	for _, c := range []struct {
		text      string
		bracketed bool
		want      string
	}{
		{"", true, ""},
		{"a\nb\r\nc", false, "a\rb\r\rc"},
		{"a\nb", true, "\x1b[200~a\nb\x1b[201~"},
		{"x\x1b[201~y\x03\x01\t\x7fé", true, "\x1b[200~x [201~y \x01\t é\x1b[201~"},
		{"\x00\x04\x1a\u0085", false, "   \u0085"},
	} {
		if got := string(pasteBytes(c.text, c.bracketed)); got != c.want {
			t.Errorf("pasteBytes(%q, %v) = %q, want %q", c.text, c.bracketed, got, c.want)
		}
	}
}

// covers: TERM-EVENT-004, TERM-EVENT-005
func TestMouseBytes(t *testing.T) {
	press := mouseEvent{Action: "press", Button: "left", X: 3, Y: 5}
	release := mouseEvent{Action: "release", Button: "left", X: 3, Y: 5}
	drag := mouseEvent{Action: "motion", X: 1, Y: 1, Buttons: map[string]bool{"middle": true}}
	hover := mouseEvent{Action: "motion", X: 1, Y: 1}
	for _, c := range []struct {
		name string
		mm   mouseModes
		ev   mouseEvent
		want string
	}{
		{"no tracking", mouseModes{}, press, ""},
		{"x10 press", mouseModes{track: 9}, press, "\x1b[M $&"},
		{"x10 no release", mouseModes{track: 9}, release, ""},
		{"x10 no mods", mouseModes{track: 9}, mouseEvent{Action: "press", Button: "left", Mods: "ctrl"}, "\x1b[M !!"},
		{"default release", mouseModes{track: 1000}, release, "\x1b[M#$&"},
		{"default mods", mouseModes{track: 1000}, mouseEvent{Action: "press", Button: "right", Mods: "alt"}, "\x1b[M*!!"},
		{"default too far", mouseModes{track: 1000}, mouseEvent{Action: "press", Button: "left", X: 223}, ""},
		{"utf8 far", mouseModes{track: 1000, format: 1005}, mouseEvent{Action: "press", Button: "left", X: 300}, "\x1b[M " + string(rune(333)) + "!"},
		{"urxvt", mouseModes{track: 1000, format: 1015}, release, "\x1b[35;4;6M"},
		{"sgr release", mouseModes{track: 1000, format: 1006}, release, "\x1b[<0;4;6m"},
		{"1000 no motion", mouseModes{track: 1000, format: 1006}, drag, ""},
		{"1002 drag", mouseModes{track: 1002, format: 1006}, drag, "\x1b[<33;2;2M"},
		{"1002 no hover", mouseModes{track: 1002, format: 1006}, hover, ""},
		{"1003 hover", mouseModes{track: 1003, format: 1006}, hover, "\x1b[<35;2;2M"},
		{"unknown button", mouseModes{track: 1000, format: 1006}, mouseEvent{Action: "press", Button: "fifth"}, ""},
	} {
		if got := string(mouseBytes(c.mm, c.ev)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	sgr := mouseModes{track: 1000, format: 1006}
	// Both axes: only the vertical one is reported, as the reference does.
	if got := string(wheelBytes(sgr, wheelEvent{DeltaX: -1, DeltaY: 2, X: 0, Y: 0, Mods: "shift"})); got != "\x1b[<69;1;1M" {
		t.Errorf("wheel on both axes = %q", got)
	}
	if got := string(wheelBytes(sgr, wheelEvent{DeltaX: 1})); got != "\x1b[<67;1;1M" {
		t.Errorf("horizontal wheel = %q", got)
	}
	// Mode 1016: the centre of the cell in pixels.
	px := mouseModes{track: 1003, format: 1006, pixels: true, cellW: 10, cellH: 20}
	if got := string(mouseBytes(px, mouseEvent{Action: "press", Button: "left", X: 2, Y: 3})); got != "\x1b[<0;25;70M" {
		t.Errorf("pixel press = %q", got)
	}
	if got := wheelBytes(mouseModes{track: 9}, wheelEvent{DeltaY: 1}); got != nil {
		t.Errorf("x10 wheel = %q, want nothing", got)
	}
}
