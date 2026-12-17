// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"strings"
	"testing"
)

// covers: CFG-SET-005
func TestEngineChoice(t *testing.T) {
	if !Available(Engine) || !Available("cvt") {
		t.Fatalf("this build lacks its default %q or cvt", Engine)
	}
	for _, c := range []struct{ ask, want string }{
		{"", Engine},
		{"cvt", "cvt"},
		{"no-such-engine", Engine},
		{"libghostty-vt", map[bool]string{true: "libghostty-vt", false: Engine}[Available("libghostty-vt")]},
	} {
		term := New(Options{Cols: 20, Rows: 3, Engine: c.ask})
		if got := EngineOf(term); got != c.want {
			t.Errorf("Engine %q: got %q, want %q", c.ask, got, c.want)
		}
		if _, err := term.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if txt := term.Text(TextOptions{}); !strings.Contains(txt, "hello") {
			t.Errorf("Engine %q: text %q", c.ask, txt)
		}
		term.Close()
	}
}
