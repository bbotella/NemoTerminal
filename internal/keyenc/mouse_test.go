// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import "testing"

// covers: TUI-MOUSE-001
func TestDecodeSGRMouse(t *testing.T) {
	cases := []struct {
		in   string
		want Mouse
	}{
		{"\x1b[<0;1;1M", Mouse{Button: 0, X: 0, Y: 0}},
		{"\x1b[<0;10;5m", Mouse{Button: 0, X: 9, Y: 4, Release: true}},
		{"\x1b[<2;3;4M", Mouse{Button: 2, X: 2, Y: 3}},
		{"\x1b[<32;7;8M", Mouse{Button: 0, X: 6, Y: 7, Motion: true}},
		{"\x1b[<35;7;8M", Mouse{Button: 3, X: 6, Y: 7, Motion: true}},
		{"\x1b[<64;2;2M", Mouse{Button: 64, X: 1, Y: 1}},
		{"\x1b[<65;2;2M", Mouse{Button: 65, X: 1, Y: 1}},
		{"\x1b[<4;1;1M", Mouse{Button: 0, Shift: true}},
		{"\x1b[<8;1;1M", Mouse{Button: 0, Alt: true}},
		{"\x1b[<16;1;1M", Mouse{Button: 0, Ctrl: true}},
		{"\x1b[<28;300;200M", Mouse{Button: 0, X: 299, Y: 199, Shift: true, Alt: true, Ctrl: true}},
		{"\x1b[<128;1;1M", Mouse{Button: 128}},
	}
	for _, c := range cases {
		var d Decoder
		toks := d.Feed([]byte(c.in))
		if len(toks) != 1 || toks[0].Kind != TokMouse {
			t.Errorf("%q: tokens %s, want one mouse report", c.in, describe(toks))
			continue
		}
		if toks[0].Mouse != c.want {
			t.Errorf("%q: %+v, want %+v", c.in, toks[0].Mouse, c.want)
		}
		if string(toks[0].Raw) != c.in {
			t.Errorf("%q: Raw = %q", c.in, toks[0].Raw)
		}
	}
	if !(Mouse{Button: 65}).Wheel() || (Mouse{Button: 2}).Wheel() || (Mouse{Button: 128}).Wheel() {
		t.Error("Wheel wrong")
	}
}

// Malformed reports stay raw bytes, and a report split across reads is
// put together.
//
// covers: TUI-MOUSE-001
func TestDecodeSGRMouseEdges(t *testing.T) {
	for _, in := range []string{"\x1b[<0;0;1M", "\x1b[<0;1M", "\x1b[<0;1;1;1M", "\x1b[<-1;1;1M"} {
		var d Decoder
		toks := d.Feed([]byte(in))
		if len(toks) != 1 || toks[0].Kind != TokRaw || string(toks[0].Raw) != in {
			t.Errorf("%q: tokens %s, want it raw", in, describe(toks))
		}
	}
	var d Decoder
	if toks := d.Feed([]byte("\x1b[<0;1")); len(toks) != 0 {
		t.Fatalf("a partial report gave %s", describe(toks))
	}
	toks := d.Feed([]byte("2;3Mx"))
	if len(toks) != 2 || toks[0].Kind != TokMouse || toks[0].Mouse.X != 11 || toks[1].Kind != TokKey {
		t.Errorf("split report: %s", describe(toks))
	}
}

// covers: TUI-MOUSE-002
func TestEncodeMouse(t *testing.T) {
	cases := []struct {
		m        Mouse
		sgr, old string
	}{
		{Mouse{Button: 0, X: 4, Y: 2}, "\x1b[<0;5;3M", "\x1b[M %#"},
		{Mouse{Button: 0, X: 4, Y: 2, Release: true}, "\x1b[<0;5;3m", "\x1b[M#%#"},
		{Mouse{Button: 2, X: 0, Y: 0, Shift: true, Ctrl: true}, "\x1b[<22;1;1M", "\x1b[M6!!"},
		{Mouse{Button: 0, X: 1, Y: 1, Motion: true}, "\x1b[<32;2;2M", "\x1b[M@\"\""},
		{Mouse{Button: 65, X: 9, Y: 9}, "\x1b[<65;10;10M", "\x1b[Ma**"},
		{Mouse{Button: 0, X: 300, Y: 1}, "\x1b[<0;301;2M", ""},
	}
	for _, c := range cases {
		if got := string(EncodeMouse(c.m, true)); got != c.sgr {
			t.Errorf("%+v SGR: %q, want %q", c.m, got, c.sgr)
		}
		if got := string(EncodeMouse(c.m, false)); got != c.old {
			t.Errorf("%+v legacy: %q, want %q", c.m, got, c.old)
		}
		// What is encoded decodes back.
		var d Decoder
		if toks := d.Feed(EncodeMouse(c.m, true)); len(toks) != 1 || toks[0].Mouse != c.m {
			t.Errorf("%+v: decodes as %s", c.m, describe(toks))
		}
	}
}
