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

// Index the canonical names in the same vocabulary as key bindings.
// Numpad codes keep their identity even if a binding also matches Enter.
var namedKeys = func() map[string]string {
	m := map[string]string{"+": "unidentified"}
	for _, code := range physicalKeys {
		if strings.HasPrefix(code, "numpad_") {
			continue
		}
		if name := codeName(code); name != "" {
			m[name] = code
		}
	}
	return m
}()

// shiftedUS supplies the text for a synthetic event without a live keyboard.
// Real client events already carry the text produced by the user's layout.
func shiftedUS(r rune) rune {
	const plain = "`1234567890-=[]\\;',./"
	const shifted = "~!@#$%^&*()_+{}|:\"<>?"
	if n := strings.IndexRune(plain, r); n >= 0 {
		return rune(shifted[n])
	}
	return unicode.ToUpper(r)
}

// ParseKey translates a single logical or physical name into a press.
func ParseKey(s string) (KeyEvent, error) {
	name, err := NormalizeKey(s)
	if err != nil {
		return KeyEvent{}, fmt.Errorf("invalid key %q: %w", s, err)
	}
	var modifiers []string
	for _, m := range modOrder {
		if rest, ok := strings.CutPrefix(name, m+"+"); ok {
			modifiers = append(modifiers, m)
			name = rest
		}
	}
	ev := KeyEvent{Action: "press", Mods: NormalizeMods(strings.Join(modifiers, "+"))}
	switch {
	case len(name) > 2 && name[0] == '[':
		ev.Key = physicalKeys[name[1:len(name)-1]]
	case namedKeys[name] != "":
		ev.Key = namedKeys[name]
	default:
		ev.Key = name
	}
	text := codeName(ev.Key)
	switch ev.Key {
	case "space":
		text = " "
	case "unidentified":
		text = name
	}
	if len(text) == 1 {
		r := rune(text[0])
		ev.UnshiftedCodepoint = int(r)
		switch ev.Mods {
		case "":
			ev.Text = text
		case "shift":
			ev.ConsumedMods = "shift"
			ev.Text = string(shiftedUS(r))
		}
	}
	return ev, nil
}

// WithAction derives a press, repeat or release from a synthetic press.
// Releases do not type text or consume a modifier.
func (k KeyEvent) WithAction(action string) KeyEvent {
	k.Action = action
	if action == "release" {
		k.Text = ""
		k.ConsumedMods = ""
	}
	return k
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
