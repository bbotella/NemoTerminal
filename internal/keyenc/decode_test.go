// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package keyenc

import (
	"fmt"
	"strings"
	"testing"
)

func describe(toks []Token) string {
	var p []string
	for _, t := range toks {
		switch t.Kind {
		case TokKey:
			p = append(p, fmt.Sprintf("key(%s|%s|%q|%d|%s)", t.Key.Key, t.Key.Mods, t.Key.Text, t.Key.UnshiftedCodepoint, t.Key.Action))
		case TokPaste:
			p = append(p, fmt.Sprintf("paste(%q)", t.Raw))
		default:
			p = append(p, fmt.Sprintf("raw(%q)", t.Raw))
		}
	}
	return strings.Join(p, " ")
}

// covers: ATTACH-KEYS-002
func TestDecode(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a", `key(key_a||"a"|97|press)`},
		{"A", `key(key_a|shift|"A"|97|press)`},
		{"%", `key(digit_5|shift|"%"|53|press)`},
		{"\x02", `key(key_b|ctrl|""|98|press)`},
		{"\r\t\x7f", `key(enter||""|0|press) key(tab||""|0|press) key(backspace||""|0|press)`},
		{"\x1d", `key(bracket_right|ctrl|""|93|press)`},
		{"\x00", `key(space|ctrl|""|32|press)`},
		{"\x1bx", `key(key_x|alt|""|120|press)`},
		{"\x1b\x1b", `key(escape|alt|""|0|press)`},
		{"é", `key(unidentified||"é"|233|press)`},
		{"\x1b[A\x1bOB\x1b[1;5C", `key(arrow_up||""|0|press) key(arrow_down||""|0|press) key(arrow_right|ctrl|""|0|press)`},
		{"\x1b[5~\x1b[3;2~\x1bOP\x1b[15~", `key(page_up||""|0|press) key(delete|shift|""|0|press) key(f1||""|0|press) key(f5||""|0|press)`},
		{"\x1b[Z", `key(tab|shift|""|0|press)`},
		// kitty keyboard protocol
		{"\x1b[103;5u", `key(key_g|ctrl|""|103|press)`},
		{"\x1b[97;1:3u", `key(key_a||"a"|97|release)`},
		{"\x1b[27u\x1b[13;2u", `key(escape||""|0|press) key(enter|shift|""|0|press)`},
		{"\x1b[1;5:2A", `key(arrow_up|ctrl|""|0|repeat)`},
		{"\x1b[57399u", `raw("\x1b[57399u")`},
		// reports pass as raw bytes
		{"\x1b[<0;10;5M", `raw("\x1b[<0;10;5M")`},
		{"\x1b[M !!", `raw("\x1b[M !!")`},
		{"\x1b[I", `raw("\x1b[I")`},
		{"\x1b]11;rgb:0/0/0\x07", `raw("\x1b]11;rgb:0/0/0\a")`},
		{"\x1b[?1;2c", `raw("\x1b[?1;2c")`},
		// bracketed paste is one piece, control bytes and all
		{"\x1b[200~a\x02b\x1b[201~c", `paste("\x1b[200~") paste("a\x02b\x1b[201~") key(key_c||"c"|99|press)`},
	}
	for _, c := range cases {
		var d Decoder
		got := describe(append(d.Feed([]byte(c.in)), d.Flush()...))
		if got != c.want {
			t.Errorf("Decode(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
	}
}

// covers: ATTACH-KEYS-002
func TestDecodeSplitInput(t *testing.T) {
	var d Decoder
	if toks := d.Feed([]byte("\x1b")); len(toks) != 0 || !d.Pending() {
		t.Fatalf("a lone ESC was not held: %s", describe(toks))
	}
	if got := describe(d.Feed([]byte("[1;5"))); got != "" {
		t.Fatalf("partial CSI decoded early: %s", got)
	}
	if got := describe(d.Feed([]byte("D"))); got != `key(arrow_left|ctrl|""|0|press)` {
		t.Fatalf("split CSI = %s", got)
	}
	d.Feed([]byte("\x1b"))
	if got := describe(d.Flush()); got != `key(escape||""|0|press)` {
		t.Fatalf("flushed ESC = %s", got)
	}
	// A paste split across reads keeps its end marker whole.
	got := describe(d.Feed([]byte("\x1b[200~ab\x1b[2")))
	got += " " + describe(d.Feed([]byte("01~x")))
	if want := `paste("\x1b[200~") paste("ab") paste("\x1b[201~") key(key_x||"x"|120|press)`; got != want {
		t.Fatalf("split paste\n got %s\nwant %s", got, want)
	}
	// Split UTF-8.
	d.Feed([]byte{0xc3})
	if got := describe(d.Feed([]byte{0xa9})); got != `key(unidentified||"é"|233|press)` {
		t.Fatalf("split UTF-8 = %s", got)
	}
}
