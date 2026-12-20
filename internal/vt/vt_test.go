// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

// covers: TERM-VT-001, TERM-FORMAT-001
func TestTextBasic(t *testing.T) {
	term := New(Options{Cols: 20, Rows: 4})
	defer term.Close()
	term.Write([]byte("hello\r\nworld\r\n"))
	got := term.Text(TextOptions{Trim: true})
	if got != "hello\nworld" {
		t.Fatalf("Text = %q", got)
	}
	// Rows with no text at the end are left out (TERM-FORMAT-001).
	if all := term.Text(TextOptions{}); all != "hello\nworld" {
		t.Fatalf("untrimmed text = %q", all)
	}
}

// covers: TERM-VT-001
func TestScrollbackKeepsOldLines(t *testing.T) {
	term := New(Options{Cols: 10, Rows: 3})
	defer term.Close()
	for i := 0; i < 10; i++ {
		term.Write([]byte("line" + string(rune('0'+i)) + "\r\n"))
	}
	got := term.Text(TextOptions{Trim: true})
	if !strings.HasPrefix(got, "line0\n") || !strings.HasSuffix(got, "line9") {
		t.Fatalf("scrollback lost lines: %q", got)
	}
}

// covers: TERM-FORMAT-001
func TestUnwrapJoinsFullRows(t *testing.T) {
	term := New(Options{Cols: 5, Rows: 4})
	defer term.Close()
	term.Write([]byte("abcdefgh\r\nxy"))
	if got := term.Text(TextOptions{Trim: true, Unwrap: true}); got != "abcdefgh\nxy" {
		t.Fatalf("unwrap = %q", got)
	}
	if got := term.Text(TextOptions{Trim: true}); got != "abcde\nfgh\nxy" {
		t.Fatalf("wrapped = %q", got)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The scrollback keeps 100,000 lines by default, and its lines take at most
// MaxScrollbackBytes; one long soft-wrapped line is bounded the same way.
//
// covers: TERM-VT-001
func TestScrollbackBounds(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 5})
	defer term.Close()
	sb := asCVT(t, term).e.Scrollback()
	if sb.MaxLines() != DefaultScrollbackLines || sb.MaxBytes() != MaxScrollbackBytes {
		t.Fatalf("limits %d lines, %d bytes", sb.MaxLines(), sb.MaxBytes())
	}

	// One line of 512 KiB wraps into 6,554 rows; 2,000 are kept besides
	// the screen's, and they unwrap into one line.
	term = New(Options{Cols: 80, Rows: 5, ScrollbackLines: 2000})
	defer term.Close()
	term.Write([]byte(strings.Repeat("0123456789abcdef", 32<<10)))
	sb = asCVT(t, term).e.Scrollback()
	if sb.Len() != 2000 || sb.Bytes() > 2000*200 {
		t.Fatalf("long line: %d rows in %d bytes", sb.Len(), sb.Bytes())
	}
	text, err := term.Format(FormatOptions{Unwrap: true, Limit: 1 << 20})
	if err != nil || len(text) != 2004*80+(512<<10)%80 || strings.Contains(text, "\n") {
		t.Fatalf("unwrapped long line: %d bytes, err %v", len(text), err)
	}

	// Past the byte limit, the oldest lines go even when fewer than the
	// line limit are kept.
	ct := asCVT(t, term)
	ct.mu.Lock()
	ct.e.Scrollback().SetMaxBytes(64 << 10)
	ct.mu.Unlock()
	for i := 0; i < 100; i++ {
		term.Write([]byte(strings.Repeat("x", 70) + "\r\n"))
	}
	if sb.Len() >= 2000 || sb.Bytes() > 64<<10 {
		t.Fatalf("byte limit: %d lines in %d bytes", sb.Len(), sb.Bytes())
	}
}

// One long soft-wrapped line is bounded row by row like any other, on every
// engine, and the rows kept unwrap into the end of that line.
//
// covers: TERM-VT-001
func TestScrollbackLongLine(t *testing.T) {
	const limit = 2000
	term := New(Options{Cols: 80, Rows: 5, ScrollbackLines: limit})
	defer term.Close()
	line := strings.Repeat("0123456789abcdef", 32<<10) // 512 KiB, 6,554 rows
	term.Write([]byte(line))
	text, err := term.Format(FormatOptions{Unwrap: true, Limit: 1 << 20})
	if err != nil || strings.Contains(text, "\n") || !strings.HasSuffix(line, text) {
		t.Fatalf("unwrapped long line: %d bytes, err %v", len(text), err)
	}
	lo, hi := scrollbackRange(term, limit)
	if rows := (len(text)+79)/80 - 5; rows < lo || rows > hi {
		t.Fatalf("%d rows of scrollback, want %d to %d", rows, lo, hi)
	}
}

// covers: TERM-VT-001 (replies are written back and never block Write)
func TestRepliesDoNotBlock(t *testing.T) {
	var replies syncBuf
	term := New(Options{Cols: 20, Rows: 4, Replies: &replies})
	defer term.Close()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			term.Write([]byte("\x1b[c\x1b[6n")) // DA1 and cursor position report
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Write blocked on replies")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(replies.String(), "\x1b[") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(replies.String(), "\x1b[") {
		t.Fatalf("no replies received: %q", replies.String())
	}
}

// covers: TERM-VT-001 (custom OSC handlers receive the payload)
func TestOSCHandler(t *testing.T) {
	var got []byte
	term := New(Options{Cols: 20, Rows: 4, OSC: map[int]func([]byte){
		7501: func(p []byte) { got = p },
	}})
	defer term.Close()
	term.Write([]byte("\x1b]7501;state=working\x07"))
	if string(got) != "state=working" {
		t.Fatalf("OSC payload = %q", got)
	}
}

// covers: TERM-VT-001
func TestAltScreenAndTitle(t *testing.T) {
	term := New(Options{Cols: 20, Rows: 4})
	defer term.Close()
	term.Write([]byte("\x1b]0;my title\x07\x1b[?1049h"))
	if !term.AltScreen() {
		t.Fatal("alt screen not active")
	}
	if term.Title() != "my title" {
		t.Fatalf("title = %q", term.Title())
	}
}

// covers: DATA-TERM-002
func TestSnapshotRepaints(t *testing.T) {
	src := New(Options{Cols: 20, Rows: 5})
	defer src.Close()
	src.Write([]byte("hello\r\n\x1b[31mred\x1b[0m world\r\n\x1b[3;7Hxy"))
	// Replaying the snapshot into a fresh terminal gives the same screen.
	dst := New(Options{Cols: 20, Rows: 5})
	defer dst.Close()
	dst.Write(src.Snapshot())
	if got, want := dst.Text(TextOptions{Trim: true}), src.Text(TextOptions{Trim: true}); got != want {
		t.Fatalf("replayed screen\n%q\nwant\n%q", got, want)
	}
	snap := string(src.Snapshot())
	if !strings.Contains(snap, "\x1b[38;5;1m") {
		t.Errorf("snapshot lost the colour: %q", snap)
	}
	if !strings.HasSuffix(snap, "\x1b[3;9H\x1b[?25h") {
		t.Errorf("cursor not restored: %q", snap)
	}
}

// covers: DATA-TERM-002
func TestSnapshotAltScreen(t *testing.T) {
	src := New(Options{Cols: 10, Rows: 3})
	defer src.Close()
	src.Write([]byte("main\x1b[?1049h\x1b[Halt"))
	if !strings.Contains(string(src.Snapshot()), "\x1b[?1049h") {
		t.Fatal("snapshot does not enter the alternate screen")
	}
}

// asCVT returns the cvt engine behind term, or skips a test that checks
// cvt's own bookkeeping when another engine is built in (the ghostty tag).
func asCVT(t testing.TB, term Terminal) *cvtTerm {
	t.Helper()
	ct, ok := term.(*cvtTerm)
	if !ok {
		t.Skipf("checks the cvt engine's internals; built with %s", Engine)
	}
	return ct
}

// A client showing a program from a snapshot learns how it wants input.
//
// covers: DATA-TERM-002
func TestSnapshotInputModes(t *testing.T) {
	for _, e := range KnownEngines {
		t.Run(e, func(t *testing.T) {
			src := New(Options{Cols: 20, Rows: 5, Engine: e})
			defer src.Close()
			src.Write([]byte("\x1b[?1h\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b[?1004hvim"))
			dst := New(Options{Cols: 20, Rows: 5, Engine: e})
			defer dst.Close()
			dst.Write(src.Snapshot())
			set := map[int]bool{}
			for _, m := range dst.Modes() {
				if m.Set && !m.ANSI {
					set[m.Number] = true
				}
			}
			for _, n := range []int{1, 1002, 1006, 2004, 1004} {
				if !set[n] {
					t.Errorf("mode %d lost in the snapshot", n)
				}
			}
			for _, n := range []int{1000, 1003, 9} {
				if set[n] {
					t.Errorf("mode %d set by the snapshot", n)
				}
			}
			// And none when the program set none.
			plain := New(Options{Cols: 20, Rows: 5, Engine: e})
			defer plain.Close()
			plain.Write([]byte("sh$ "))
			if s := string(plain.Snapshot()); strings.Contains(s, "\x1b[?1h") || strings.Contains(s, "\x1b[?2004h") {
				t.Errorf("modes in a plain snapshot: %q", s)
			}
		})
	}
}

// The snapshot sets the title, so a client that opened after the program
// set it still has it; control characters in it are left out.
//
// covers: DATA-TERM-002
func TestSnapshotTitle(t *testing.T) {
	src := New(Options{Cols: 10, Rows: 3})
	defer src.Close()
	src.Write([]byte("x\x1b]2;my \u0085title\x07"))
	var got string
	dst := New(Options{Cols: 10, Rows: 3, OnTitle: func(s string) { got = s }})
	defer dst.Close()
	dst.Write(src.Snapshot())
	if got != "my title" || dst.Title() != "my title" {
		t.Errorf("title %q / %q", got, dst.Title())
	}
	empty := New(Options{Cols: 10, Rows: 3})
	defer empty.Close()
	if strings.Contains(string(empty.Snapshot()), "\x1b]2;") {
		t.Error("an empty title was written")
	}
}
