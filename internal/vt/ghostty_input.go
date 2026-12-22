// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"go.mitchellh.com/libghostty"
)

// EncodeKey encodes a key event with libghostty-vt's key encoder, set from
// the terminal's own modes: cursor and keypad application modes,
// modifyOtherKeys and the kitty keyboard flags the program asked for
// (TERM-KEY-001). It reports false for a key it cannot name and that types
// no text.
func (g *ghosttyTerm) EncodeKey(k keyenc.Key) ([]byte, bool) {
	key, err := libghostty.ParseKey(k.Key)
	if err != nil {
		if k.Text == "" {
			return nil, false
		}
		key = libghostty.KeyUnidentified
	}
	ev, err := libghostty.NewKeyEvent()
	if err != nil {
		return nil, false
	}
	defer ev.Close()
	action := libghostty.KeyActionPress
	switch k.Action {
	case "release":
		action = libghostty.KeyActionRelease
	case "repeat":
		action = libghostty.KeyActionRepeat
	}
	_ = ev.SetAction(action)
	_ = ev.SetKey(key)
	// An alt the client already used to compose the text (consumed) is
	// not a modifier of the key any more (observed).
	mods := keyenc.ParseMods(k.Mods)
	if keyenc.ParseMods(k.ConsumedMods).Alt && k.Text != "" {
		mods.Alt = false
	}
	_ = ev.SetMods(ghosttyMods(mods))
	_ = ev.SetConsumedMods(ghosttyMods(keyenc.ParseMods(k.ConsumedMods)))
	_ = ev.SetComposing(k.Composing)
	if k.Text != "" {
		_ = ev.SetUTF8(k.Text)
	}
	if k.UnshiftedCodepoint > 0 {
		_ = ev.SetUnshiftedCodepoint(rune(k.UnshiftedCodepoint))
	}
	enc, err := libghostty.NewKeyEncoder()
	if err != nil {
		return nil, false
	}
	defer enc.Close()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, true
	}
	if err := enc.SetFromTerminal(g.t); err != nil {
		return nil, false
	}
	// An alt key event is a meta key, as in the reference, even on macOS
	// where the client's Option key would otherwise compose a character.
	_ = enc.SetOptionAsAlt(libghostty.OptionAsAltTrue)
	out, err := enc.Encode(ev)
	if err != nil {
		return nil, false
	}
	return out, true
}

func ghosttyMods(m keyenc.Mods) libghostty.Mods {
	var out libghostty.Mods
	if m.Shift {
		out |= libghostty.ModShift
	}
	if m.Ctrl {
		out |= libghostty.ModCtrl
	}
	if m.Alt {
		out |= libghostty.ModAlt
	}
	if m.Super {
		out |= libghostty.ModSuper
	}
	return out
}
