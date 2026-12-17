// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"bytes"
	"testing"

	"go.mitchellh.com/libghostty"
)

// The libghostty-vt engine can write the snapshot the reference sends first
// on rex.data.terminal.v1 (DATA-TERM-001, DEV-005), and a terminal decoded
// from it shows the same text, scrollback included. (Built only with the
// ghostty tag, so it does not count as coverage for spectrace.)
func TestGhosttyNativeSnapshot(t *testing.T) {
	term := New(Options{Cols: 20, Rows: 4})
	defer term.Close()
	for i := 0; i < 10; i++ {
		term.Write([]byte("line \x1b[31mred\x1b[0m\r\n"))
	}
	term.Write([]byte("\x1b]0;title\x07\x1b[?2004h> "))
	snap, err := term.(NativeSnapshotter).NativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(snap, []byte("GHOSTSNP")) {
		t.Fatalf("snapshot starts with %q", snap[:min(len(snap), 8)])
	}
	dec, err := libghostty.NewSnapshotDecoderBytes(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	back, err := dec.Decode()
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	f, err := libghostty.NewFormatter(back, libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, _ := f.FormatString()
	if want := term.Text(TextOptions{Trim: true}); got != want {
		t.Fatalf("decoded text =\n%q\nwant\n%q", got, want)
	}
	if on, _ := back.Mode(libghostty.ModeBracketedPaste); !on {
		t.Fatal("bracketed paste lost")
	}
	if title, _ := back.Title(); title != "title" {
		t.Fatalf("title %q", title)
	}
}

// Snapshot's repaint, written to a new terminal of the same size, shows the
// same screen and cursor (DATA-TERM-002).
func TestGhosttySnapshotRepaint(t *testing.T) {
	for _, in := range []string{
		"a\r\n\x1b[1;32mbold green\x1b[0m\r\n  x\x1b[2;3H",
		"\x1b[?1049h\x1b[3;2Halt\x1b[?25l",
		"1\r\n2\r\n3\r\n4\r\n5\r\n6\x1b[1;1H",
	} {
		a := New(Options{Cols: 12, Rows: 4})
		a.Write([]byte(in))
		b := New(Options{Cols: 12, Rows: 4})
		b.Write(a.Snapshot())
		ga, gb := a.(*ghosttyTerm), b.(*ghosttyTerm)
		screen := func(g *ghosttyTerm) string {
			s, _ := g.Format(FormatOptions{Format: FormatVT})
			if !g.AltScreen() {
				// Only the screen is repainted: compare its last rows.
				lines := bytes.Split([]byte(s), []byte("\r\n"))
				s = string(bytes.Join(lines[max(0, len(lines)-4):], []byte("\r\n")))
			}
			x, _ := g.t.CursorX()
			y, _ := g.t.CursorY()
			v, _ := g.t.CursorVisible()
			return s + string(rune('0'+x)) + string(rune('0'+y)) + map[bool]string{true: "v", false: "h"}[v]
		}
		if sa, sb := screen(ga), screen(gb); sa != sb || a.AltScreen() != b.AltScreen() {
			t.Errorf("input %q:\nrepaint %q\ngave %q\nwant %q", in, a.Snapshot(), sb, sa)
		}
		a.Close()
		b.Close()
	}
}
