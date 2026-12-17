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
}

var ss3 = map[string]byte{"f1": 'P', "f2": 'Q', "f3": 'R', "f4": 'S'}

// Encode returns the bytes for a key event, or nil when the event sends
// nothing (releases, super-only shortcuts, unknown keys).
func Encode(k Key) []byte {
	if k.Action == "release" || k.Composing {
		return nil
	}
	m := ParseMods(k.Mods)
	if m.Super {
		return nil // Cmd/Super shortcuts belong to the window manager.
	}
	// Plain text input.
	if k.Text != "" && !m.Ctrl && !m.Alt {
		return []byte(k.Text)
	}
	if b, ok := csiLetter[k.Key]; ok {
		if p := m.param(); p > 1 {
			return []byte("\x1b[1;" + itoa(p) + string(b))
		}
		return []byte{0x1b, '[', b}
	}
	if n, ok := csiTilde[k.Key]; ok {
		if p := m.param(); p > 1 {
			return []byte("\x1b[" + itoa(n) + ";" + itoa(p) + "~")
		}
		return []byte("\x1b[" + itoa(n) + "~")
	}
	if b, ok := ss3[k.Key]; ok {
		if p := m.param(); p > 1 {
			return []byte("\x1b[1;" + itoa(p) + string(b))
		}
		return []byte{0x1b, 'O', b}
	}
	var base []byte
	switch k.Key {
	case "enter", "numpad_enter":
		base = []byte{'\r'}
	case "tab":
		if m.Shift {
			return []byte("\x1b[Z")
		}
		base = []byte{'\t'}
	case "backspace":
		if m.Ctrl {
			base = []byte{0x08}
		} else {
			base = []byte{0x7f}
		}
	case "escape":
		base = []byte{0x1b}
	case "space":
		if m.Ctrl {
			base = []byte{0}
		} else {
			base = []byte{' '}
		}
	default:
		r := rune(k.UnshiftedCodepoint)
		if r <= 0 {
			return nil
		}
		if m.Ctrl {
			c, ok := ctrlByte(r)
			if !ok {
				return nil
			}
			base = []byte{c}
		} else {
			s := string(r)
			if m.Shift {
				s = strings.ToUpper(s)
			}
			base = []byte(s)
		}
	}
	if m.Alt {
		return append([]byte{0x1b}, base...)
	}
	return base
}

// ctrlByte maps a key to its C0 control code under Ctrl.
func ctrlByte(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	}
	switch r {
	case '@', ' ', '2':
		return 0, true
	case '[', '3':
		return 0x1b, true
	case '\\', '4':
		return 0x1c, true
	case ']', '5':
		return 0x1d, true
	case '^', '6':
		return 0x1e, true
	case '_', '-', '7':
		return 0x1f, true
	case '?', '8':
		return 0x7f, true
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
