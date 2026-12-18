// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package vt

import (
	"bytes"
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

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

// A quiet terminal's history is compressed in the background: a full
// scrollback of 64 MiB in pages takes a few MiB once it has been quiet for
// compressIdle, and again after a reader restored it.
func TestGhosttyIdleCompression(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	g := term.(*ghosttyTerm)
	chunk := []byte(strings.Repeat("00000001 abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNO\r\n", 1000))
	for i := 0; i < 300; i++ {
		term.Write(chunk)
	}
	resident := func() uint64 {
		g.mu.Lock()
		defer g.mu.Unlock()
		mu, err := g.t.MemoryUsage()
		if err != nil {
			t.Fatal(err)
		}
		if !mu.CompressionSupported {
			t.Skip("compression is not supported on this platform")
		}
		return mu.Primary.ResidentBytes
	}
	if r := resident(); r < 32<<20 {
		t.Fatalf("%d bytes resident before compression", r)
	}
	waitCompressed := func(what string) {
		t.Helper()
		deadline := time.Now().Add(compressIdle + 5*time.Second)
		for resident() > 4<<20 {
			if time.Now().After(deadline) {
				t.Fatalf("still %d bytes resident %s", resident(), what)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitCompressed("after going quiet")
	// Reading the text back restores the pages (it is the same), and they
	// are compressed again once nothing reads them.
	if got := term.Text(TextOptions{Trim: true}); !strings.HasSuffix(got, "0123456789ABCDEFGHIJKLMNO") {
		t.Fatalf("text after compression ends %q", got[max(0, len(got)-40):])
	}
	if r := resident(); r < 32<<20 {
		t.Logf("reading left %d bytes resident: the library no longer restores pages to read them", r)
	}
	waitCompressed("after a read")
}

// rebuild keeps the whole terminal state, and the new terminal answers and
// reports as the old one did.
func TestGhosttyRebuildKeepsState(t *testing.T) {
	var replies syncBuf
	var titles []string
	term := New(Options{Cols: 30, Rows: 6, ScrollbackLines: 500, Replies: &replies,
		OnTitle: func(s string) { titles = append(titles, s) }})
	defer term.Close()
	g := term.(*ghosttyTerm)
	term.SetTheme(Theme{Foreground: color.RGBA{1, 2, 3, 255}, Palette: map[int]color.Color{5: color.RGBA{9, 9, 9, 255}}})
	for i := 0; i < 200; i++ {
		fmt.Fprintf(term, "line %d \x1b[3%dmcolour\x1b[0m\r\n", i, i%8)
	}
	term.Write([]byte("\x1b]0;before\x07\x1b[?2004h\x1b[4h\x1b[2;5r\x1b)0\x0e\x1b[3g\x1b[5G\x1bH" +
		"\x1b]4;3;rgb:10/20/30\x07\x1b]8;;http://x\x1b\\link\x1b[1;31m\x1b[4;7H"))
	all := ExtraModes | ExtraScrollingRegion | ExtraCursor | ExtraStyle | ExtraCharsets |
		ExtraTabstops | ExtraPalette | ExtraHyperlink
	state := func() string {
		vt, _ := term.Format(FormatOptions{Format: FormatVT, Extras: all})
		html, _ := term.Format(FormatOptions{Format: FormatHTML})
		cols, rows := term.Size()
		return fmt.Sprint(vt, html, term.Modes(), term.Title(), string(term.Snapshot()),
			term.AltScreen(), cols, rows)
	}
	before := state()
	g.mu.Lock()
	old := g.t
	g.rebuild()
	rebuilt := g.t != old
	g.mu.Unlock()
	if !rebuilt {
		t.Fatal("not rebuilt")
	}
	if after := state(); after != before {
		t.Fatalf("state changed:\n%q\nwant\n%q", after, before)
	}
	// Effects: replies, title changes.
	term.Write([]byte("\x1b[6n\x1b]0;after\x07"))
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(replies.String(), "R") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(replies.String(), "\x1b[4;7R") {
		t.Errorf("replies after rebuild: %q", replies.String())
	}
	if len(titles) < 2 || titles[1] != "after" || term.Title() != "after" {
		t.Errorf("titles %q", titles)
	}
	// A rebuild inside an unfinished sequence: the rest of it still lands.
	term.Write([]byte("\x1b]0;tit"))
	g.mu.Lock()
	old = g.t
	g.rebuild()
	rebuilt = g.t != old
	g.mu.Unlock()
	term.Write([]byte("le\x07"))
	if !rebuilt || term.Title() != "title" {
		t.Errorf("rebuilt %v inside a sequence; title %q", rebuilt, term.Title())
	}
	// The scrollback limit survives too.
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(term, "more %d\r\n", i)
	}
	if lines := strings.Count(term.Text(TextOptions{}), "\n"); lines > 1200+6 {
		t.Errorf("%d lines kept after rebuild", lines)
	}
}
