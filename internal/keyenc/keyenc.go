// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package keyenc turns key events (client.key) into the bytes a terminal
// sends to the program, using the legacy xterm encoding (TERM-KEY-001).
package keyenc

import (
	"strings"
)

// Key is the key object of client.key.
type Key struct {
	Key                string `json:"key"`
	Mods               string `json:"mods"`
	ConsumedMods       string `json:"consumed_mods"`
	Text               string `json:"text"`
	UnshiftedCodepoint int    `json:"unshifted_codepoint"`
	Composing          bool   `json:"composing"`
	Action             string `json:"action"`
}

// Mods is a parsed modifier set.
type Mods struct{ Shift, Ctrl, Alt, Super bool }

// ParseMods reads a "shift+ctrl" style modifier list.
func ParseMods(s string) Mods {
	var m Mods
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '+' || r == ',' }) {
		switch p {
		case "shift":
			m.Shift = true
		case "ctrl", "control":
			m.Ctrl = true
		case "alt", "option", "opt":
			m.Alt = true
		case "super", "cmd", "command", "meta":
			m.Super = true
		}
	}
	return m
}

// String renders mods in the canonical order shift, ctrl, alt, super.
func (m Mods) String() string {
	var p []string
	if m.Shift {
		p = append(p, "shift")
	}
	if m.Ctrl {
		p = append(p, "ctrl")
	}
	if m.Alt {
		p = append(p, "alt")
	}
	if m.Super {
		p = append(p, "super")
	}
	return strings.Join(p, "+")
}

// xterm modifier parameter: 1 + shift + 2*alt + 4*ctrl + 8*super.
func (m Mods) param() int {
	p := 1
	if m.Shift {
		p++
	}
	if m.Alt {
		p += 2
	}
	if m.Ctrl {
		p += 4
	}
	if m.Super {
		p += 8
	}
	return p
}

var csiLetter = map[string]byte{
	"arrow_up": 'A', "arrow_down": 'B', "arrow_right": 'C', "arrow_left": 'D',
	"home": 'H', "end": 'F',
}

var csiTilde = map[string]int{
	"insert": 2, "delete": 3, "page_up": 5, "page_down": 6,
	"f5": 15, "f6": 17, "f7": 18, "f8": 19, "f9": 20, "f10": 21, "f11": 23, "f12": 24,
	"f13": 25, "f14": 26, "f15": 28, "f16": 29, "f17": 31, "f18": 32, "f19": 33, "f20": 34,
}

var ss3 = map[string]byte{"f1": 'P', "f2": 'Q', "f3": 'R', "f4": 'S'}

// Modes are the terminal modes that change how keys are encoded.
type Modes struct {
	CursorKeys bool // application cursor keys (DECCKM, mode 1)
}

// Encode returns the bytes for a key event with the terminal's modes at
// their defaults; see EncodeModes.
func Encode(k Key) []byte { return EncodeModes(k, Modes{}) }

// EncodeModes returns the bytes for a key event, or nil when the event sends
// nothing. It is the legacy encoding the reference uses when the program
// has asked for no keyboard protocol, checked key by key against
// libghostty-vt's encoder (TestKeyencMatchesGhostty in internal/vt); the
// kitty keyboard protocol and modifyOtherKeys need that engine's encoder
// (TERM-KEY-001).
func EncodeModes(k Key, modes Modes) []byte {
	if k.Action == "release" || k.Composing {
		return nil
	}
	m := ParseMods(k.Mods)
	if k.Text != "" && ParseMods(k.ConsumedMods).Alt {
		// The client used alt to compose the text: it no longer
		// modifies the key (observed).
		m.Alt = false
	}
	p := m.param() // super counts on function keys
	if b, ok := csiLetter[k.Key]; ok {
		if p > 1 {
			return []byte("\x1b[1;" + itoa(p) + string(b))
		}
		if modes.CursorKeys {
			return []byte{0x1b, 'O', b}
		}
		return []byte{0x1b, '[', b}
	}
	if b, ok := ss3[k.Key]; ok {
		switch {
		case p > 1 && b == 'R':
			// A modified F3 would read as a cursor position report.
			return []byte("\x1b[13;" + itoa(p) + "~")
		case p > 1:
			return []byte("\x1b[1;" + itoa(p) + string(b))
		}
		return []byte{0x1b, 'O', b}
	}
	if n, ok := csiTilde[k.Key]; ok {
		if p > 1 {
			return []byte("\x1b[" + itoa(n) + ";" + itoa(p) + "~")
		}
		return []byte("\x1b[" + itoa(n) + "~")
	}
	// Enter, Tab and Escape with modifiers that have no legacy form are
	// sent as CSI 27 ; mods ; code ~.
	plain := Mods{}
	altOnly := Mods{Alt: true}
	switch k.Key {
	case "numpad_enter":
		return []byte{'\r'}
	case "enter":
		return special(m, p, '\r', 13, plain, altOnly)
	case "tab":
		if m == (Mods{Shift: true}) {
			return []byte("\x1b[Z")
		}
		return special(m, p, '\t', 9, plain, altOnly)
	case "escape":
		return special(m, p, 0x1b, 27, plain, altOnly)
	}
	if k.Key == "backspace" {
		base := []byte{0x7f}
		if m.Ctrl {
			base = []byte{0x08}
		}
		return altPrefix(m, base)
	}
	if m.Super {
		// With super, only alt still sends anything: ESC and the key.
		r := rune(k.UnshiftedCodepoint)
		if !m.Alt || r <= 0 || r >= 0x7f {
			return nil
		}
		return []byte{0x1b, byte(r)}
	}
	switch k.Key {
	case "space":
		switch {
		case m.Ctrl && m.Shift && !m.Alt:
			return nil
		case m.Ctrl && !m.Shift:
			return altPrefix(m, []byte{0})
		}
		return altPrefix(m, []byte{' '})
	}
	if k.Text != "" && !m.Ctrl && !m.Alt {
		return []byte(k.Text)
	}
	r := rune(k.UnshiftedCodepoint)
	if r <= 0 || r >= 0x7f || !(m.Ctrl || m.Alt) {
		return nil
	}
	if m.Ctrl && m.Shift {
		if !m.Alt {
			return nil
		}
		return []byte{0x1b, byte(r)}
	}
	if m.Ctrl {
		if c, ok := ctrlByte(r); ok {
			return altPrefix(m, []byte{c})
		}
		if !m.Alt && (r < '0' || r > '9') {
			return nil
		}
	}
	return altPrefix(m, []byte{byte(r)})
}

// special encodes Enter, Tab or Escape: b alone, ESC b with alt alone, else
// CSI 27 ; p ; code ~.
func special(m Mods, p int, b byte, code int, plain, altOnly Mods) []byte {
	switch m {
	case plain:
		return []byte{b}
	case altOnly:
		return []byte{0x1b, b}
	}
	return []byte("\x1b[27;" + itoa(p) + ";" + itoa(code) + "~")
}

func altPrefix(m Mods, b []byte) []byte {
	if m.Alt {
		return append([]byte{0x1b}, b...)
	}
	return b
}

// ctrlByte maps a key to the control code ctrl sends with it. Ctrl+I and
// Ctrl+M send nothing, unlike Tab and Enter, and neither do digits and
// punctuation without a code of their own.
func ctrlByte(r rune) (byte, bool) {
	switch {
	case r == 'i' || r == 'm':
		return 0, false
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= '2' && r <= '8':
		return []byte{0, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x7f}[r-'2'], true
	}
	switch r {
	case ' ':
		return 0, true
	case ']':
		return 0x1d, true
	case '\\':
		return 0x1c, true
	case '/':
		return 0x1f, true
	}
	return 0, false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
