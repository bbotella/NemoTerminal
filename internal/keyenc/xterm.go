// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import "strings"

// Xterm returns the bytes an xterm-like terminal with no keyboard protocol
// sends for a key the user typed, or nil when it sends nothing (releases,
// super shortcuts, unknown keys). nemo attach uses it to type into a pane
// keys its own terminal reported in the kitty protocol: unlike EncodeModes,
// which matches the reference's server for keys that arrive without text,
// it keeps the C0 codes a person expects, such as ESC for Ctrl+[
// (TUI-KEY-001).
func Xterm(k Key) []byte {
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
			c, ok := xtermCtrlByte(r)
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

// xtermCtrlByte maps a key to its C0 control code under Ctrl.
func xtermCtrlByte(r rune) (byte, bool) {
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
