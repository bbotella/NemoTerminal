// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"strings"
	"unicode"
)

// Key names in binding notation (KEY-NOTATION-001) for a key event, used to
// match events against bindings (KEY-MATCH-001).

// namedBinding maps client.key key codes to binding names.
var bindingNames = map[string]string{
	"enter": "enter", "numpad_enter": "enter", "escape": "esc", "tab": "tab", "space": "space",
	"backspace": "backspace", "delete": "delete", "insert": "insert",
	"arrow_left": "left", "arrow_right": "right", "arrow_up": "up", "arrow_down": "down",
	"home": "home", "end": "end", "page_up": "pageup", "page_down": "pagedown",
}

// punctCode maps client.key punctuation codes to their character.
var punctChars = map[string]string{
	"backquote": "`", "backslash": "\\", "bracket_left": "[", "bracket_right": "]",
	"comma": ",", "equal": "=", "minus": "-", "period": ".", "quote": "'",
	"semicolon": ";", "slash": "/",
}

// keyMods is a parsed modifier set.
type keyMods struct{ Shift, Ctrl, Alt, Super bool }

// parseKeyMods reads a "shift+ctrl" (or "ctrl,shift") modifier list.
func parseKeyMods(s string) keyMods {
	var m keyMods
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

// NormalizeMods writes a client.key modifier list in the order
// shift+ctrl+alt+super.
func NormalizeMods(s string) string {
	m := parseKeyMods(s)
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

// modPrefix writes mods in binding order: ctrl, alt, shift, cmd.
func modPrefix(m keyMods) string {
	var b strings.Builder
	if m.Ctrl {
		b.WriteString("ctrl+")
	}
	if m.Alt {
		b.WriteString("alt+")
	}
	if m.Shift {
		b.WriteString("shift+")
	}
	if m.Super {
		b.WriteString("cmd+")
	}
	return b.String()
}

// codeName is the key's own name from its code, without modifiers: "a" for
// key_a, "5" for digit_5, "esc" for escape, "f5" for f5. Empty when the
// code has no binding name.
func codeName(code string) string {
	if n, ok := bindingNames[code]; ok {
		return n
	}
	if p, ok := punctChars[code]; ok {
		return p
	}
	if strings.HasPrefix(code, "key_") && len(code) == 5 {
		return code[4:]
	}
	if strings.HasPrefix(code, "digit_") && len(code) == 7 {
		return code[6:]
	}
	if len(code) >= 2 && code[0] == 'f' && strings.Trim(code[1:], "0123456789") == "" {
		return code
	}
	return ""
}

// PhysicalCode is the W3C KeyboardEvent.code name of a client.key code:
// key_a → KeyA, arrow_up → ArrowUp. Empty for unidentified.
func PhysicalCode(code string) string {
	if code == "" || code == "unidentified" {
		return ""
	}
	var b strings.Builder
	for _, part := range strings.Split(code, "_") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// Names are the spellings of a key event in binding notation.
type Names struct {
	// Logical is the layout-dependent key with its modifiers, as a function
	// binding sees it in ev.keybinding: from the unshifted code point when
	// there is one, else from the key code ("ctrl+g", "shift+5", "up").
	Logical string
	// Physical is the key by position, "ctrl+[KeyG]"; empty when unknown.
	Physical string
	// All lists every spelling a binding may use for this event, Logical and
	// Physical included.
	All []string
}

// Has reports whether key, a canonical binding key, names this event.
func (n Names) Has(key string) bool {
	for _, s := range n.All {
		if s == key {
			return true
		}
	}
	return false
}

// KeyNames returns the binding spellings of k.
func KeyNames(k KeyEvent) Names {
	m := parseKeyMods(k.Mods)
	pre := modPrefix(m)
	var n Names
	add := func(s string) {
		if s == "" {
			return
		}
		for _, x := range n.All {
			if x == s {
				return
			}
		}
		n.All = append(n.All, s)
	}
	base := ""
	switch r := rune(k.UnshiftedCodepoint); {
	case r == ' ':
		base = "space"
	case r > 0 && r != unicode.ReplacementChar:
		base = string(unicode.ToLower(r))
	default:
		base = codeName(k.Key)
	}
	if base != "" {
		n.Logical = pre + base
	}
	add(n.Logical)
	if bindingKeyNames[k.Key] {
		add(pre + k.Key)
	}
	if c := codeName(k.Key); c != "" {
		add(pre + c)
		if c == "esc" {
			add(pre + "escape")
		}
	}
	if p := PhysicalCode(k.Key); p != "" {
		n.Physical = pre + "[" + p + "]"
		add(n.Physical)
	}
	// A shifted character can also be bound by itself: "%" for shift+5.
	if rs := []rune(k.Text); len(rs) == 1 && rs[0] > ' ' && rs[0] < 0x7f && !unicode.IsLetter(rs[0]) && m.Shift && !m.Ctrl && !m.Alt {
		m2 := m
		m2.Shift = false
		add(modPrefix(m2) + k.Text)
	}
	return n
}
