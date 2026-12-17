// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"testing"
	"time"
)

// FuzzParseKey checks that ParseKey never panics and that the canonical
// form of an accepted key parses to itself.
// covers: KEY-NOTATION-001, KEY-SEQ-001, KEY-MODE-001
func FuzzParseKey(f *testing.F) {
	for _, s := range []string{"cmd+k", "Cmd+Shift+D", "ctrl+b > c", "resize/left", "cmd++", "ctrl+>", "ctrl+[KeyA]", "", ">", "a>>b", "m/", "/x", "cmd+", "+", "x/y/z"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, err := ParseKey(s)
		if err != nil {
			return
		}
		q, err := ParseKey(p.String())
		if err != nil {
			t.Fatalf("canonical %q of %q does not parse: %v", p.String(), s, err)
		}
		if q.String() != p.String() {
			t.Fatalf("canonical form not stable: %q -> %q -> %q", s, p.String(), q.String())
		}
	})
}

// FuzzLoadConfig checks that no config source panics the loader and that
// every load ends, with an error diagnostic when it failed.
// covers: CFG-LOAD-002
func FuzzLoadConfig(f *testing.F) {
	for _, s := range []string{
		`rex.bind("cmd+k", "x")`,
		`rex.bind({}, 1, 2)`,
		`rex.unbind{ mode = "m" } rex.mode("m", { exclusive = 1 })`,
		`rex.action{ name = "a", title = "A", args = { x = "number?" }, run = function() end }`,
		`error("x")`,
		`rex.bind(`,
		`rex.set("resume.x", {}) rex.on("x", 1)`,
		`while true do end`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		c := LoadConfigSource("init.lua", src, LoadOptions{LoadTimeout: 200 * time.Millisecond})
		defer c.Close()
		if c.Failed && !HasErrors(c.Diagnostics) {
			t.Fatalf("failed load without an error diagnostic: %q", src)
		}
	})
}
