// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
)

// legacyKeys are the keys TestKeyencMatchesGhostty tries: every key keyenc
// names, and printable keys with the text a client sends for them.
var legacyKeys = []keyenc.Key{
	{Key: "enter"}, {Key: "numpad_enter"}, {Key: "tab"}, {Key: "backspace"}, {Key: "escape"},
	{Key: "space", Text: " ", UnshiftedCodepoint: ' '},
	{Key: "arrow_up"}, {Key: "arrow_down"}, {Key: "arrow_left"}, {Key: "arrow_right"},
	{Key: "home"}, {Key: "end"}, {Key: "insert"}, {Key: "delete"}, {Key: "page_up"}, {Key: "page_down"},
	{Key: "f1"}, {Key: "f2"}, {Key: "f3"}, {Key: "f4"}, {Key: "f5"}, {Key: "f6"}, {Key: "f7"}, {Key: "f8"},
	{Key: "f9"}, {Key: "f10"}, {Key: "f11"}, {Key: "f12"}, {Key: "f13"}, {Key: "f14"}, {Key: "f15"},
	{Key: "f16"}, {Key: "f17"}, {Key: "f18"}, {Key: "f19"}, {Key: "f20"},
	{Key: "key_a", Text: "a", UnshiftedCodepoint: 'a'}, {Key: "key_z", Text: "z", UnshiftedCodepoint: 'z'},
	{Key: "digit_1", Text: "1", UnshiftedCodepoint: '1'}, {Key: "digit_2", Text: "2", UnshiftedCodepoint: '2'},
	{Key: "digit_6", Text: "6", UnshiftedCodepoint: '6'}, {Key: "minus", Text: "-", UnshiftedCodepoint: '-'},
	{Key: "bracket_left", Text: "[", UnshiftedCodepoint: '['}, {Key: "backslash", Text: "\\", UnshiftedCodepoint: '\\'},
	{Key: "slash", Text: "/", UnshiftedCodepoint: '/'}, {Key: "comma", Text: ",", UnshiftedCodepoint: ','},
}

// TestKeyencMatchesGhostty checks that keyenc, the cvt engine's encoder,
// gives the bytes libghostty-vt's encoder gives, which are the reference's,
// for every modifier set, with and without application cursor keys
// (TERM-KEY-001).
func TestKeyencMatchesGhostty(t *testing.T) {
	var bad []string
	for _, cursor := range []bool{false, true} {
		g := newGhostty(Options{Cols: 80, Rows: 24}).(*ghosttyTerm)
		if cursor {
			g.Write([]byte("\x1b[?1h"))
		}
		for _, k := range legacyKeys {
			for m := 0; m < 16; m++ {
				mods := keyenc.Mods{Shift: m&1 != 0, Ctrl: m&2 != 0, Alt: m&4 != 0, Super: m&8 != 0}
				for _, action := range []string{"press", "release"} {
					ev := k
					ev.Mods, ev.Action = mods.String(), action
					if mods.Ctrl || mods.Alt || mods.Super {
						ev.Text = "" // as clients send them
					} else if mods.Shift && ev.Text != "" {
						ev.Text = strings.ToUpper(ev.Text)
					}
					want, _ := g.EncodeKey(ev)
					got := keyenc.EncodeModes(ev, keyenc.Modes{CursorKeys: cursor})
					if string(got) != string(want) {
						bad = append(bad, fmt.Sprintf("cursor=%v %s %s %s: keyenc %q, ghostty %q", cursor, ev.Key, ev.Mods, action, got, want))
					}
				}
			}
		}
		g.Close()
	}
	for _, b := range bad {
		t.Error(b)
	}
}
