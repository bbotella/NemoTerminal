// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"bytes"
	"strings"
	"testing"
)

// checkState checks the engine's bookkeeping (cvt's CheckState) and that the
// scrollback stays within lines.
func checkState(t *testing.T, term Terminal, lines int) {
	t.Helper()
	ct := term.(*cvtTerm)
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if err := ct.e.CheckState(); err != nil {
		t.Fatal(err)
	}
	if n := ct.e.ScrollbackLen(); n > lines {
		t.Fatalf("scrollback holds %d lines, limit %d", n, lines)
	}
}

// FuzzReflow feeds a terminal program output interleaved with resizes. In
// data, 0xff W H resizes to 1+W%120 columns by 1+H%40 rows; other bytes are
// output. The scrollback holds 1+sb%200 lines. After every step the screens
// must have one wrap state and one used bound per row and a buffer of the
// terminal's size, and the scrollback must stay within its limit.
//
// covers: TERM-RESIZE-003, TERM-RESIZE-004
func FuzzReflow(f *testing.F) {
	f.Add([]byte("hello world\r\n\xff\x05\x03"+strings.Repeat("long line ", 30)+"\xff\x77\x27\x1b[2J\x1b[H\xff\x00\x00"), uint8(3))
	f.Add([]byte("a界b界\r\n\x1b[31mred\x1b[0m\xff\x02\x05\x1b[?1049hALT\xff\x50\x10\x1b[?1049l\xff\x01\x01"), uint8(0))
	f.Add([]byte(strings.Repeat("0123456789", 50)+"\r\n\x1b[5;1H\xff\x13\x09\xff\x77\x27\xff\x00\x27"), uint8(199))
	f.Fuzz(func(t *testing.T, data []byte, sb uint8) {
		lines := 1 + int(sb)%200
		term := New(Options{Cols: 80, Rows: 24, ScrollbackLines: lines})
		defer term.Close()
		for len(data) > 0 {
			if data[0] == 0xff {
				if len(data) < 3 {
					return
				}
				w, h := 1+int(data[1])%120, 1+int(data[2])%40
				term.Resize(w, h)
				if c, r := term.Size(); c != w || r != h {
					t.Fatalf("size %dx%d after resizing to %dx%d", c, r, w, h)
				}
				checkState(t, term, lines)
				data = data[3:]
				continue
			}
			n := bytes.IndexByte(data, 0xff)
			if n < 0 {
				n = len(data)
			}
			_, _ = term.Write(data[:n])
			checkState(t, term, lines)
			data = data[n:]
		}
	})
}
