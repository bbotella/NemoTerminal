// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// covers: DATA-TERM-005
func TestEscTracker(t *testing.T) {
	for _, c := range []struct {
		in     string
		ground bool
	}{
		{"plain text\r\n", true},
		{"\x1b", false},
		{"\x1b[", false},
		{"\x1b[3", false},
		{"\x1b[31m", true},
		{"\x1b[?1049h", true},
		{"\x1b[3\n;", false},   // C0 inside CSI executes; the sequence goes on
		{"\x1b[3\x1b[m", true}, // ESC restarts
		{"\x1b(", false},
		{"\x1b(B", true},
		{"\x1b7", true},
		{"\x1b]0;title", false},
		{"\x1b]0;title\a", true},
		{"\x1b]0;title\x1b", false},
		{"\x1b]0;title\x1b\\", true},
		{"\x1b]0;ti\x1b[m", true}, // ESC that is not ST ends the string
		{"\x1bP1;2q#0", false},
		{"\x1bP1;2q#0\a", false}, // BEL does not end a DCS
		{"\x1bP1;2q#0\x1b\\", true},
		{"\x1b_rex1;1;{}\x1b\\", true},
		{"\x1b^pm", false},
		{"\x1bXsos\x1b\\", true},
		{"\x1b]0;ab\x18", true}, // CAN ends anything
		{"\x1b[3\x1a", true},    // so does SUB
		{"\xe2", false},
		{"\xe2\x82", false},
		{"\xe2\x82\xac", true},
		{"\xf0\x9f\x98", false},
		{"\xf0\x9f\x98\x80", true},
		{"\xe2x", true}, // a broken character does not stall the stream
		{"\xe2\x1b", false},
		{"\xff", true},
	} {
		var e escTracker
		e.Feed([]byte(c.in))
		if e.Ground() != c.ground {
			t.Errorf("%q: ground %v, want %v", c.in, e.Ground(), c.ground)
		}
	}
}

func TestEscTrackerGroundAfter(t *testing.T) {
	var e escTracker
	e.Feed([]byte("\x1b]0;ab"))
	if n := e.GroundAfter([]byte("cd")); n != -1 {
		t.Errorf("inside the OSC: %d", n)
	}
	if n := e.GroundAfter([]byte("cd\afour")); n != 3 {
		t.Errorf("after the BEL: %d, want 3", n)
	}
	if e.Ground() {
		t.Error("GroundAfter moved the tracker")
	}
}

// FuzzEscTracker checks that GroundAfter agrees with feeding byte by byte,
// on any output.
func FuzzEscTracker(f *testing.F) {
	for _, s := range []string{"\x1b]0;ab\acd", "\x1b[31mred", "\xe2\x82\xac", "\x1bP1q\x1b\\", "\x1b]0;\x1b[m"} {
		f.Add([]byte(s), []byte("x\x1b\\y"))
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		var e escTracker
		e.Feed(a)
		n := e.GroundAfter(b)
		x := e
		first := -1
		for i := range b {
			x.step(b[i])
			if x.Ground() {
				first = i + 1
				break
			}
		}
		if n != first {
			t.Fatalf("GroundAfter = %d, stepping finds %d", n, first)
		}
	})
}
