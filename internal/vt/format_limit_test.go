// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// colorful returns a cols-wide terminal whose scrollback holds lines rows of
// cells that each change color.
func colorful(t testing.TB, cols, lines int) Terminal {
	var line strings.Builder
	for i := 0; i < cols; i++ {
		fmt.Fprintf(&line, "\x1b[3%dm%c", i%8, 'a'+i%26)
	}
	line.WriteString("\x1b[0m\r\n")
	term := New(Options{Cols: cols, Rows: 50, ScrollbackLines: lines})
	t.Cleanup(func() { term.Close() })
	chunk := []byte(strings.Repeat(line.String(), 1000))
	for i := 0; i < lines/1000; i++ {
		term.Write(chunk)
	}
	return term
}

func allocated(f func()) uint64 {
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// Rendering stops at the limit, and takes memory in proportion to the limit
// rather than to the scrollback.
//
// covers: TERM-FORMAT-008
func TestFormatStopsAtTheLimit(t *testing.T) {
	const lines, limit = 20_000, 1 << 20
	term := colorful(t, 200, lines)
	// The snapshot: a row header per line and a copy of the screen.
	snapshot := uint64(lines*64 + 200*50*200)
	for _, f := range []string{FormatText, FormatHTML, FormatVT} {
		var err error
		got := allocated(func() { _, err = term.Format(FormatOptions{Format: f, Limit: limit}) })
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("%s: err = %v, want ErrTooLarge", f, err)
		}
		if max := snapshot + 4*limit; got > max {
			t.Errorf("%s: allocated %d bytes, want at most %d", f, got, max)
		}
	}
	// Within the limit, the output is the same whatever the limit.
	whole, err := term.Format(FormatOptions{Format: FormatText, Limit: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := term.Format(FormatOptions{Format: FormatText, Limit: len(whole)}); err != nil || got != whole {
		t.Fatalf("at the exact limit: err %v, same %v", err, got == whole)
	}
	if _, err := term.Format(FormatOptions{Format: FormatText, Limit: len(whole) - 1}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("one byte under: err = %v", err)
	}
}

// Format renders a snapshot while the program goes on writing (run with
// -race): the scrollback lines it reads are never written over.
//
// covers: TERM-FORMAT-008
func TestFormatWhileWriting(t *testing.T) {
	knownGap(t, 1, "the scrollback line limit is kept a page at a time")
	term := New(Options{Cols: 40, Rows: 5, ScrollbackLines: 50})
	defer term.Close()
	for i := 0; i < 100; i++ {
		fmt.Fprintf(term, "line %03d %s\r\n", i, strings.Repeat("x", i%30))
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			fmt.Fprintf(term, "\x1b[3%dmmore %04d %s\r\n", i%8, i, strings.Repeat("y", i%35))
		}
	}()
	for i := 0; i < 200; i++ {
		s, err := term.Format(FormatOptions{Format: FormatVT})
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(s, "\r\n"); n != 54 {
			t.Fatalf("%d rows, want 55", n+1)
		}
	}
	<-done
}

func BenchmarkFormatColorfulScrollback(b *testing.B) {
	term := colorful(b, 200, 100_000)
	for _, f := range []string{FormatText, FormatHTML, FormatVT} {
		b.Run(f, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = term.Format(FormatOptions{Format: f})
			}
		})
	}
}

// BenchmarkFormatPlainScrollback renders a full 100,000-line scrollback of
// 76-column text.
func BenchmarkFormatPlainScrollback(b *testing.B) {
	term := New(Options{Cols: 80, Rows: 24, ScrollbackLines: 100_000})
	b.Cleanup(func() { term.Close() })
	line := strings.Repeat("abcdefghijklmnopqrstuvwxyz0123456789ABCD", 2)[:76] + "\r\n"
	chunk := []byte(strings.Repeat(line, 1000))
	for i := 0; i < 101; i++ {
		term.Write(chunk)
	}
	for _, f := range []string{FormatText, FormatVT} {
		b.Run(f, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := term.Format(FormatOptions{Format: f}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
