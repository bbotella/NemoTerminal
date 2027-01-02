// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BlockKey parses the logical key seen by a block (LUA-BLOCKKEY-001).
// Block methods see characters, unlike send-key's key names. A config
// can additionally use physical keys matched in the attached client.
func BlockKey(input string, client bool) (string, error) {
	var m keyMods
	key := input
	for key != "+" && strings.Contains(key, "+") {
		var mod string
		mod, key, _ = strings.Cut(key, "+")
		switch strings.ToLower(mod) {
		case "ctrl", "control":
			m.Ctrl = true
		case "shift":
			m.Shift = true
		case "alt", "option", "opt":
			m.Alt = true
		case "super", "cmd", "command":
			m.Super = true
		default:
			return "", fmt.Errorf("unknown modifier %q", mod)
		}
	}
	if client && len(key) > 2 && strings.HasPrefix(key, "[") && strings.HasSuffix(key, "]") && physicalKeys[key[1:len(key)-1]] != "" {
		return blockPrefix(m) + key, nil
	}
	if r, n := utf8.DecodeRuneInString(key); n == len(key) && r != utf8.RuneError && unicode.IsGraphic(r) && !unicode.IsSpace(r) {
		if m.Shift {
			if !asciiLetter(r) {
				return "", fmt.Errorf("use the character typed instead of shift+%s", key)
			}
			key = strings.ToUpper(key)
			m.Shift = false
		}
		return blockPrefix(m) + key, nil
	}
	name := strings.ToLower(key)
	switch name {
	case "pgup", "pageup", "page_up":
		name = "pgup"
	case "pgdown", "pgdn", "pagedown", "page_down":
		name = "pgdown"
	case "esc", "escape":
		name = "esc"
	case "del":
		name = "delete"
	case "ins":
		name = "insert"
	case "return":
		name = "enter"
	case "plus":
		name = "+"
	case "enter", "space", "backspace", "tab", "delete", "insert", "home", "end", "left", "right", "up", "down":
	default:
		if alias, ok := strings.CutPrefix(name, "arrow_"); ok && bindingNames[name] == alias {
			name = alias
		} else if number, ok := strings.CutPrefix(name, "f"); ok && isDigits(number) {
			n, err := strconv.Atoi(number)
			if err != nil || n < 1 || n > 25 || (n > 12 && !client) {
				return "", fmt.Errorf("unavailable function key %q", name)
			}
			if n > 12 {
				name = "[" + strings.ToUpper(name) + "]"
			}
		} else if client && bindingKeyNames[name] && physicalKeys[PhysicalCode(name)] != "" {
			name = "[" + PhysicalCode(name) + "]"
		} else {
			return "", fmt.Errorf("unknown block key %q", key)
		}
	}
	return blockPrefix(m) + name, nil
}

func asciiLetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

func blockPrefix(m keyMods) string {
	return strings.Replace(modPrefix(m), "cmd+", "super+", 1)
}

// BlockEventKey is the spelling delivered to key(self, event). Prefer the
// character produced by the user's layout over a US physical key position.
func BlockEventKey(k KeyEvent) string {
	m := parseKeyMods(k.Mods)
	if !m.Ctrl && !m.Alt && !m.Super && k.Text != "" && k.Text != " " {
		return k.Text
	}
	name := codeName(k.Key)
	if cp := rune(k.UnshiftedCodepoint); cp > ' ' && cp != unicode.ReplacementChar && unicode.IsGraphic(cp) {
		name = string(unicode.ToLower(cp))
	}
	if len(name) == 1 && m.Shift && asciiLetter(rune(name[0])) {
		m.Shift = false
		name = strings.ToUpper(name)
	}
	if name == "" {
		return ""
	}
	return modPrefix(m) + name
}
