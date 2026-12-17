// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"fmt"
	"strings"
	"unicode"
)

// KeyEvent is the key object of client.key, as clients send it.
type KeyEvent struct {
	Key                string `json:"key"`
	Mods               string `json:"mods"`
	ConsumedMods       string `json:"consumed_mods"`
	Text               string `json:"text"`
	UnshiftedCodepoint int    `json:"unshifted_codepoint"`
	Composing          bool   `json:"composing"`
	Action             string `json:"action"`
}

var namedKeys = map[string]string{
	"enter": "enter", "return": "enter", "tab": "tab", "space": "space",
	"escape": "escape", "esc": "escape", "backspace": "backspace", "delete": "delete",
	"insert": "insert", "home": "home", "end": "end",
	"pageup": "page_up", "page_up": "page_up", "pagedown": "page_down", "page_down": "page_down",
	"up": "arrow_up", "down": "arrow_down", "left": "arrow_left", "right": "arrow_right",
}

var punct = map[rune]string{
	'`': "backquote", '\\': "backslash", '[': "bracket_left", ']': "bracket_right",
	',': "comma", '=': "equal", '-': "minus", '.': "period", '\'': "quote",
	';': "semicolon", '/': "slash",
}

// ParseKey turns key notation such as "ctrl+c", "enter" or "G" into a press
// event, matching what the reference CLI sends (TERM-KEY-001). Letters are
// case-insensitive.
func ParseKey(s string) (KeyEvent, error) {
	if s == "" {
		return KeyEvent{}, fmt.Errorf("invalid key %q: empty", s)
	}
	parts := strings.Split(s, "+")
	name := parts[len(parts)-1]
	if name == "" && len(parts) > 1 { // "ctrl++"
		name = "+"
		parts = parts[:len(parts)-1]
	}
	var shift, ctrl, alt, super bool
	for _, p := range parts[:len(parts)-1] {
		switch strings.ToLower(p) {
		case "shift":
			shift = true
		case "ctrl", "control":
			ctrl = true
		case "alt", "opt", "option":
			alt = true
		case "cmd", "super", "meta", "command":
			super = true
		default:
			return KeyEvent{}, fmt.Errorf("invalid key %q: unknown modifier %q", s, p)
		}
	}
	ev := KeyEvent{Action: "press"}
	lower := strings.ToLower(name)
	switch {
	case namedKeys[lower] != "":
		ev.Key = namedKeys[lower]
		if ev.Key == "space" {
			ev.UnshiftedCodepoint = ' '
		}
	case len(lower) >= 2 && lower[0] == 'f' && isDigits(lower[1:]):
		ev.Key = lower
	case len([]rune(name)) == 1:
		r := unicode.ToLower([]rune(name)[0])
		switch {
		case r >= 'a' && r <= 'z':
			ev.Key = "key_" + string(r)
		case r >= '0' && r <= '9':
			ev.Key = "digit_" + string(r)
		case punct[r] != "":
			ev.Key = punct[r]
		default:
			return KeyEvent{}, fmt.Errorf("invalid key %q: unknown key %q", s, name)
		}
		ev.UnshiftedCodepoint = int(r)
	default:
		return KeyEvent{}, fmt.Errorf("invalid key %q: unknown key %q", s, name)
	}
	var mods []string
	if shift {
		mods = append(mods, "shift")
	}
	if ctrl {
		mods = append(mods, "ctrl")
	}
	if alt {
		mods = append(mods, "alt")
	}
	if super {
		mods = append(mods, "super")
	}
	ev.Mods = strings.Join(mods, "+")
	// Text is what an unmodified press would type.
	if !shift && !ctrl && !alt && !super && ev.UnshiftedCodepoint != 0 {
		ev.Text = string(rune(ev.UnshiftedCodepoint))
	}
	return ev, nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
