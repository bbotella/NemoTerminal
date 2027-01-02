// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"fmt"
	"strings"
	"unicode"
)

// Binding keys are written "mods+key", joined into sequences with ">" and
// optionally prefixed by "mode/" (KEY-NOTATION-001, KEY-SEQ-001,
// KEY-MODE-001).

// modifier aliases and their canonical names.
var modAliases = map[string]string{
	"ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "opt": "alt", "option": "alt",
	"shift": "shift",
	"cmd":   "cmd", "command": "cmd", "super": "cmd", "meta": "cmd", "win": "cmd",
}

// modOrder is the order modifiers are written in canonical keys.
var modOrder = []string{"ctrl", "alt", "shift", "cmd"}

// Key codes available by name or physical position, excluding
// printable keys and standalone modifiers (client.key).
const nonprintingCodes = `backspace caps_lock context_menu enter space tab convert kana_mode non_convert
delete end help home insert page_down page_up arrow_down arrow_left arrow_right
arrow_up num_lock numpad_0 numpad_1 numpad_2 numpad_3 numpad_4 numpad_5 numpad_6
numpad_7 numpad_8 numpad_9 numpad_add numpad_backspace numpad_clear
numpad_clear_entry numpad_comma numpad_decimal numpad_divide numpad_enter
numpad_equal numpad_memory_add numpad_memory_clear numpad_memory_recall
numpad_memory_store numpad_memory_subtract numpad_multiply numpad_paren_left
numpad_paren_right numpad_subtract numpad_separator numpad_up numpad_down
numpad_right numpad_left numpad_begin numpad_home numpad_end numpad_insert
numpad_delete numpad_page_up numpad_page_down escape fn fn_lock print_screen
scroll_lock pause browser_back browser_favorites browser_forward browser_home
browser_refresh browser_search browser_stop eject launch_app_1 launch_app_2
launch_mail media_play_pause media_select media_stop media_track_next
media_track_previous power sleep audio_volume_down audio_volume_mute audio_volume_up
wake_up copy cut paste`

var bindingKeyNames = func() map[string]bool {
	m := map[string]bool{"esc": true, "left": true, "right": true, "up": true, "down": true, "pageup": true, "pagedown": true}
	for _, code := range strings.Fields(nonprintingCodes) {
		m[code] = true
	}
	for i := 1; i <= 25; i++ {
		m[fmt.Sprintf("f%d", i)] = true
	}
	return m
}()

// physicalKeys maps the W3C KeyboardEvent.code names used inside
// brackets to the wire codes used by client.key.
var physicalKeys = func() map[string]string {
	m := map[string]string{}
	add := func(code string) { m[PhysicalCode(code)] = code }
	for c := 'a'; c <= 'z'; c++ {
		add("key_" + string(c))
	}
	for c := '0'; c <= '9'; c++ {
		add("digit_" + string(c))
	}
	for i := 1; i <= 25; i++ {
		add(fmt.Sprintf("f%d", i))
	}
	for k := range punctChars {
		add(k)
	}
	for _, k := range []string{"intl_backslash", "intl_ro", "intl_yen"} {
		add(k)
	}
	for _, code := range strings.Fields(nonprintingCodes) {
		add(code)
	}
	return m
}()

// ParsedBinding is a parsed binding key.
type ParsedBinding struct {
	Mode string   // "" outside modes
	Keys []string // canonical keys of the sequence, at least one
}

// String writes the key as the config file would, canonicalised:
// "mode/a>b".
func (p ParsedBinding) String() string {
	s := strings.Join(p.Keys, ">")
	if p.Mode != "" {
		return p.Mode + "/" + s
	}
	return s
}

// Display is the key as keymap listings show it: "mode/a b".
func (p ParsedBinding) Display() string {
	s := strings.Join(p.Keys, " ")
	if p.Mode != "" {
		return p.Mode + "/" + s
	}
	return s
}

// ValidModeName reports whether name is a valid mode name (KEY-MODE-001).
func ValidModeName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// ModeNameError is the error for an invalid mode name.
func ModeNameError(name string) error {
	return fmt.Errorf("mode name %q has a character outside a-z, 0-9, \"_\" and \"-\"", name)
}

// ParseBinding parses a binding key such as "shift+cmd+d", "ctrl+b>c" or
// "resize/left".
func ParseBinding(s string) (ParsedBinding, error) {
	var p ParsedBinding
	rest := s
	if i := strings.Index(s, "/"); i > 0 && i < len(s)-1 && !strings.ContainsAny(s[:i], "+>") {
		p.Mode, rest = s[:i], s[i+1:]
		if !ValidModeName(p.Mode) {
			return p, ModeNameError(p.Mode)
		}
	}
	parts := splitSequence(rest)
	for _, part := range parts {
		k, err := normalizeKey(strings.TrimSpace(part))
		if err != nil {
			if err == errEmptyKey {
				return p, fmt.Errorf("key sequence %q has an empty key", s)
			}
			return p, err
		}
		p.Keys = append(p.Keys, k)
	}
	return p, nil
}

// splitSequence splits on ">" separators. A ">" right after "+" (or alone)
// is the key itself.
func splitSequence(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '>' {
			continue
		}
		prev := strings.TrimRightFunc(s[start:i], unicode.IsSpace) // as normalizeKey trims
		if prev == "" || strings.HasSuffix(prev, "+") {
			continue // ">" is the key
		}
		parts = append(parts, s[start:i])
		start = i + 1
	}
	return append(parts, s[start:])
}

var errEmptyKey = fmt.Errorf("empty key")

// NormalizeKey canonicalises one key: "cmd+shift+T" is "shift+cmd+t".
func NormalizeKey(s string) (string, error) { return normalizeKey(s) }

// normalizeKey canonicalises one key: modifiers in canonical order, the key
// in lower case (physical [Code] keys keep their case).
func normalizeKey(s string) (string, error) {
	if s == "" {
		return "", errEmptyKey
	}
	var mods []string
	key := s
	switch {
	case s == "+":
		key = "+"
	case strings.HasSuffix(s, "++"):
		key = "+"
		mods = strings.Split(s[:len(s)-2], "+")
	case strings.Contains(s, "+"):
		f := strings.Split(s, "+")
		key = f[len(f)-1]
		mods = f[:len(f)-1]
		if key == "" {
			return "", fmt.Errorf("invalid key binding %q", s)
		}
	}
	have := map[string]bool{}
	for _, m := range mods {
		c, ok := modAliases[strings.ToLower(strings.TrimSpace(m))]
		if !ok {
			if m == "" {
				return "", fmt.Errorf("invalid key binding %q", s)
			}
			return "", fmt.Errorf("unknown key %q", strings.ToLower(m))
		}
		have[c] = true
	}
	k, err := canonicalKeyName(key)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, m := range modOrder {
		if have[m] {
			b.WriteString(m)
			b.WriteByte('+')
		}
	}
	b.WriteString(k)
	return b.String(), nil
}

func canonicalKeyName(k string) (string, error) {
	if strings.HasPrefix(k, "[") && strings.HasSuffix(k, "]") && len(k) > 2 {
		if physicalKeys[k[1:len(k)-1]] == "" {
			return "", fmt.Errorf("unknown physical key %q", k)
		}
		return k, nil
	}
	l := strings.ToLower(k)
	if len(l) == 1 && l[0] > ' ' && l[0] < 0x7f && !strings.ContainsRune(shiftedSymbols, rune(l[0])) {
		return l, nil
	}
	if a, ok := keyAliases[l]; ok {
		return a, nil
	}
	if bindingKeyNames[l] {
		return l, nil
	}
	return "", fmt.Errorf("unknown key %q", k)
}

// shiftedSymbols are the characters typed with shift on a US layout. They
// are not key names: write the key and shift instead, as `shift+5` for
// "%" (KEY-NOTATION-002, observed). "+" and ">" stay, as the reference
// accepts them.
const shiftedSymbols = "!@#$%^&*()_{}|:\"<?~"

// keyAliases are other spellings the reference accepts for a key.
var keyAliases = map[string]string{
	"arrow_up": "up", "arrow_down": "down", "arrow_left": "left", "arrow_right": "right", "escape": "esc",
	"plus": "+", "bracketleft": "[", "bracketright": "]", "page_up": "pageup", "page_down": "pagedown",
}
