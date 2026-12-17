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
	if all := term.Text(TextOptions{}); strings.Count(all, "\n") != 3 {
		t.Fatalf("untrimmed text should keep 4 rows, got %q", all)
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
