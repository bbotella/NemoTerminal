// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import "testing"

// covers: KEY-NOTATION-001, KEY-SEQ-001, KEY-MODE-001
func TestParseKey(t *testing.T) {
	ok := []struct{ in, display string }{
		{"Cmd+Shift+D", "shift+cmd+d"},
		{"ctrl+a > c", "ctrl+a c"},
		{"command+option+control+super+x", "ctrl+alt+cmd+x"},
		{"meta+win+opt+alt+y", "alt+cmd+y"},
		{"cmd+alt+ctrl+shift+x", "ctrl+alt+shift+cmd+x"},
		{"ctrl+[KeyA]", "ctrl+[KeyA]"},
		{"[Digit1]", "[Digit1]"},
		{"cmd+shift+=", "shift+cmd+="},
		{"ENTER", "enter"},
		{"esc", "esc"},
		{"cmd+PageDown", "cmd+pagedown"},
		{"cmd++", "cmd++"},
		{"cmd+,", "cmd+,"},
		{"ctrl+x>ctrl+k>s", "ctrl+x ctrl+k s"},
		{"resize/g>g", "resize/g g"},
		{"cmd+A", "cmd+a"},
		{"cmd+f25", "cmd+f25"},
		{"cmd+shift+cmd+x", "shift+cmd+x"},
		{"ctrl+/", "ctrl+/"},
		{"ctrl+>", "ctrl+>"},
		{"resize/left", "resize/left"},
		{"vi-mode_2/h", "vi-mode_2/h"},
	}
	for _, c := range ok {
		p, err := ParseKey(c.in)
		if err != nil {
			t.Errorf("ParseKey(%q): %v", c.in, err)
			continue
		}
		if got := p.Display(); got != c.display {
			t.Errorf("ParseKey(%q) = %q, want %q", c.in, got, c.display)
		}
	}
	bad := []struct{ in, msg string }{
		{"cmd+return", `unknown key "return"`},
		{"cmd+arrowleft", `unknown key "arrowleft"`},
		{"cmd+del", `unknown key "del"`},
		{"cmd+é", `unknown key "é"`},
		{"hyper+x", `unknown key "hyper"`},
		{"cmd+[Foo]", `unknown physical key "[Foo]"`},
		{"cmd+", `invalid key binding "cmd+"`},
		{"", `key sequence "" has an empty key`},
		{"a>", `key sequence "a>" has an empty key`},
		{"Resize/x", `mode name "Resize" may contain only lowercase letters, digits, underscores and hyphens`},
		{"re size/x", `mode name "re size" may contain only lowercase letters, digits, underscores and hyphens`},
		{"foo", `unknown key "foo"`},
	}
	for _, c := range bad {
		_, err := ParseKey(c.in)
		if err == nil || err.Error() != c.msg {
			t.Errorf("ParseKey(%q) error = %v, want %q", c.in, err, c.msg)
		}
	}
}
