// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package vt is the terminal emulator a block keeps on the server
// (TERM-VT-001). The Terminal interface hides the engine so that it can move
// from charm.land/cvt to libghostty-vt later (architecture.md, spike S3).
package vt

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/cvt"
)

// DefaultScrollbackLines bounds the scrollback (TERM-VT-001: at least 100,000
// lines).
const DefaultScrollbackLines = 100_000

// TextOptions select how Text renders the terminal (TERM-FORMAT-001).
type TextOptions struct {
	Trim   bool // drop trailing blank lines
	Unwrap bool // join rows that continue onto the next row
}

// Terminal is one emulated terminal. It is safe for concurrent use.
type Terminal interface {
	// Write feeds program output to the emulator.
	Write(p []byte) (int, error)
	// Resize changes the screen size.
	Resize(cols, rows int)
	// Size returns the screen size.
	Size() (cols, rows int)
	// Text renders the scrollback followed by the screen as plain text.
	Text(opts TextOptions) string
	// AltScreen reports whether the alternate screen is active.
	AltScreen() bool
	// Title is the last title the program set.
	Title() string
	// Snapshot returns bytes that repaint the current screen (main or
	// alternate), its styles and the cursor on a freshly reset terminal of
	// the same size (DATA-TERM-002). Scrollback is not included.
	Snapshot() []byte
	// Close releases the emulator; pending replies are dropped.
	Close() error
}

// Options configure a new Terminal.
type Options struct {
	Cols, Rows      int
	ScrollbackLines int
	// Replies receives the bytes the emulator answers with (DA, DSR, ...).
	// They must be written to the program's input. May be nil.
	Replies io.Writer
	// OnTitle is called when the program changes the title. May be nil.
	OnTitle func(string)
	// OnBell is called when the program rings the bell. May be nil.
	OnBell func()
	// OSC registers extra OSC handlers by number (for OSC 7501/7577). The
	// handler gets the bytes after "NUMBER;".
	OSC map[int]func(payload []byte)
}

type cvtTerm struct {
	mu    sync.Mutex
	e     *cvt.Emulator
	title string
	done  chan struct{}
}

// New returns a Terminal backed by charm.land/cvt.
func New(o Options) Terminal {
	if o.Cols <= 0 {
		o.Cols = 80
	}
	if o.Rows <= 0 {
		o.Rows = 24
	}
	if o.ScrollbackLines <= 0 {
		o.ScrollbackLines = DefaultScrollbackLines
	}
	t := &cvtTerm{e: cvt.NewEmulator(o.Cols, o.Rows), done: make(chan struct{})}
	t.e.SetScrollbackSize(o.ScrollbackLines)
	t.e.SetCallbacks(cvt.Callbacks{
		Title: func(s string) {
			t.title = s // called with t.mu held (inside Write)
			if o.OnTitle != nil {
				o.OnTitle(s)
			}
		},
		Bell: func() {
			if o.OnBell != nil {
				o.OnBell()
			}
		},
	})
	for n, h := range o.OSC {
		h := h
		prefix := len(itoa(n)) + 1
		t.e.RegisterOscHandler(n, func(data []byte) bool {
			// data is the whole OSC body, "N;payload".
			if len(data) >= prefix {
				h(append([]byte(nil), data[prefix:]...))
			} else {
				h(nil)
			}
			return true
		})
	}
	// The emulator's reply pipe is synchronous: it must always be drained,
	// or Write would block forever.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := t.e.Read(buf)
			if n > 0 && o.Replies != nil {
				_, _ = o.Replies.Write(buf[:n])
			}
			if err != nil {
				close(t.done)
				return
			}
		}
	}()
	return t
}

func (t *cvtTerm) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.e.Write(p)
}

func (t *cvtTerm) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.e.Resize(cols, rows)
}

func (t *cvtTerm) Size() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.e.Width(), t.e.Height()
}

func (t *cvtTerm) AltScreen() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.e.IsAltScreen()
}

func (t *cvtTerm) Snapshot() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	b.WriteString("\x1b[0m")
	if t.e.IsAltScreen() {
		b.WriteString("\x1b[?1049h")
	}
	b.WriteString("\x1b[H\x1b[2J")
	lines := strings.Split(t.e.Render(), "\n")
	for y, line := range lines {
		if y >= t.e.Height() {
			break
		}
		// Rendered rows are padded to the width; unstyled padding is dropped.
		line = strings.TrimRight(line, "\r ")
		if line == "" {
			continue
		}
		// Each row is placed absolutely, so a full-width row cannot wrap
		// into the next one.
		fmt.Fprintf(&b, "\x1b[%d;1H%s\x1b[0m", y+1, line)
	}
	pos := t.e.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", pos.Y+1, pos.X+1)
	if t.e.CursorHidden() {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	return []byte(b.String())
}

func (t *cvtTerm) Title() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.title
}

func (t *cvtTerm) Close() error {
	t.mu.Lock()
	err := t.e.Close()
	t.mu.Unlock()
	<-t.done
	return err
}

// Text implements TERM-FORMAT-001. cvt does not record soft wraps, so Unwrap
// joins a row with the next when the row is filled to the last column
// (deviation DEV-003, until the libghostty-vt engine).
func (t *cvtTerm) Text(o TextOptions) string {
	t.mu.Lock()
	width := t.e.Width()
	var rows []string
	var full []bool
	add := func(line string, cellsUsed int) {
		rows = append(rows, strings.TrimRight(line, " "))
		full = append(full, cellsUsed >= width)
	}
	if !t.e.IsAltScreen() {
		sb := t.e.Scrollback()
		for i := 0; i < sb.Len(); i++ {
			l := sb.Line(i)
			add(l.String(), usedCells(l.String()))
		}
	}
	for y := 0; y < t.e.Height(); y++ {
		var b strings.Builder
		for x := 0; x < width; x++ {
			c := t.e.CellAt(x, y)
			if c == nil || c.Width == 0 {
				if c == nil {
					b.WriteByte(' ')
				}
				continue
			}
			if c.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(c.Content)
			}
		}
		s := b.String()
		add(s, usedCells(s))
	}
	t.mu.Unlock()

	if o.Unwrap {
		var joined []string
		var cur strings.Builder
		for i, r := range rows {
			cur.WriteString(r)
			if full[i] && i+1 < len(rows) {
				continue
			}
			joined = append(joined, cur.String())
			cur.Reset()
		}
		rows = joined
	}
	if o.Trim {
		for len(rows) > 0 && rows[len(rows)-1] == "" {
			rows = rows[:len(rows)-1]
		}
	}
	return strings.Join(rows, "\n")
}

// usedCells counts the cells of a rendered row up to its last non-space rune.
func usedCells(s string) int {
	s = strings.TrimRight(s, " ")
	return utf8.RuneCountInString(s)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
