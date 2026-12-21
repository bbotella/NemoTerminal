// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package vt is the terminal emulator a block keeps on the server
// (TERM-VT-001). The Terminal interface hides the engine so that it can move
// from charm.land/cvt to libghostty-vt later (architecture.md, spike S3).
package vt

import (
	"fmt"
	"image/color"
	"io"
	"strings"
	"sync"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/third_party/cvt"
	"github.com/charmbracelet/x/ansi"
)

// DefaultScrollbackLines bounds the scrollback (TERM-VT-001: at least 100,000
// lines).
const DefaultScrollbackLines = 100_000

// MaxScrollbackBytes bounds the memory the scrollback's lines take
// (TERM-VT-001: 64 MiB): their text, cell widths and styles, and a header
// for each. 100,000 lines fit within it unless they average about 600
// bytes, such as lines of hundreds of wide characters, or of over 600
// columns.
const MaxScrollbackBytes = cvt.DefaultScrollbackBytes

// TextOptions select how Text renders the terminal (TERM-FORMAT-001).
type TextOptions struct {
	Trim   bool // drop the spaces that end each line
	Unwrap bool // join rows that continue onto the next row
}

// Terminal is one emulated terminal. It is safe for concurrent use.
type Terminal interface {
	// Write feeds program output to the emulator.
	Write(p []byte) (int, error)
	// Resize changes the screen size.
	Resize(cols, rows int)
	// SetCellSize sets the size of a cell in pixels, which size reports
	// and the next Resize use; it is 8×16 until set (TERM-RESIZE-001).
	SetCellSize(w, h int)
	// Size returns the screen size.
	Size() (cols, rows int)
	// Text renders the scrollback followed by the screen as plain text, or
	// returns "" when it is larger than MaxFormatBytes.
	Text(opts TextOptions) string
	// Format renders the scrollback and the screen as text, HTML or
	// escape sequences (TERM-FORMAT-001). It fails with ErrTooLarge when
	// the output would pass opts.Limit (TERM-FORMAT-008).
	Format(opts FormatOptions) (string, error)
	// SetTheme replaces the default colors (TERM-THEME-001).
	SetTheme(th Theme)
	// Modes lists the terminal modes (TERM-MODES-001).
	Modes() []ModeInfo
	// ClearSequence returns the bytes that clear the screen above the
	// cursor's row and the scrollback, or nil (TERM-CLEAR-001).
	ClearSequence() []byte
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

// KeyEncoder is a Terminal that turns key events into input bytes itself,
// from its own modes (TERM-KEY-001). EncodeKey reports false when it cannot
// encode the event; the caller then uses keyenc.
type KeyEncoder interface {
	EncodeKey(k keyenc.Key) ([]byte, bool)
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
	// Engine names the engine to use, one of KnownEngines; "", or one
	// this build lacks (see Available), means the default, Engine.
	Engine string
}

// KnownEngines names every terminal engine nemo has, whether or not this
// build has it. internal/lua keeps the same list (CFG-SET-005).
var KnownEngines = []string{"cvt", "libghostty-vt"}

// EngineOf names the engine behind t, or "" for another Terminal.
func EngineOf(t Terminal) string {
	if e, ok := t.(interface{ engine() string }); ok {
		return e.engine()
	}
	return ""
}

func (*cvtTerm) engine() string { return "cvt" }

// Available reports whether this build has the engine name.
func Available(name string) bool {
	_, ok := engines[name]
	return ok
}

type cvtTerm struct {
	mu         sync.Mutex
	e          *cvt.Emulator
	title      string
	done       chan struct{}
	theme      Theme
	oscPalette map[int]color.Color // set by the program with OSC 4

	// What View last saw, to tell when every row must be given again.
	viewW, viewH int
	viewAlt      bool
	viewed       bool
	viewRow      []Cell
}

// New returns a Terminal backed by the engine compiled in (Engine):
// charm.land/cvt by default, libghostty-vt with the ghostty build tag.
func New(o Options) Terminal {
	if f, ok := engines[o.Engine]; ok {
		return f(o)
	}
	return engines[Engine](o)
}

// newCVT returns a Terminal backed by charm.land/cvt.
func newCVT(o Options) Terminal {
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
	t.e.Scrollback().SetMaxBytes(MaxScrollbackBytes)
	// Without a theme the terminal has no default colors to report, so
	// color queries go unanswered (TERM-THEME-001, observed).
	t.e.SetDefaultColors(nil, nil, nil)
	t.e.RegisterOscHandler(4, func(data []byte) bool {
		t.handlePalette(false, oscBody(data, "4;"))
		return true
	})
	t.e.RegisterOscHandler(104, func(data []byte) bool {
		t.handlePalette(true, oscBody(data, "104;"))
		return true
	})
	// RIS also drops the palette the program set.
	t.e.RegisterEscHandler('c', func() bool {
		t.oscPalette = nil
		return false
	})
	// Operating status: CSI 5 n is answered CSI 0 n, as the reference does
	// (cvt answers it in DEC form).
	t.e.RegisterCsiHandler('n', func(params ansi.Params) bool {
		if n, _, _ := params.Param(0, 0); n != 5 || len(params) != 1 {
			return false
		}
		t.e.Reply("\x1b[0n")
		return true
	})
	// Size reports (XTWINOPS): the text area and a cell in pixels, the
	// grid and the screen in cells (TERM-RESIZE-001).
	t.e.RegisterCsiHandler('t', func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		if len(params) != 1 {
			return false
		}
		cols, rows := t.e.Width(), t.e.Height()
		cw, ch := t.e.CellSize()
		switch n {
		case 14:
			t.e.Reply(fmt.Sprintf("\x1b[4;%d;%dt", rows*ch, cols*cw))
		case 16:
			t.e.Reply(fmt.Sprintf("\x1b[6;%d;%dt", ch, cw))
		case 18:
			t.e.Reply(fmt.Sprintf("\x1b[8;%d;%dt", rows, cols))
		case 19:
			t.e.Reply(fmt.Sprintf("\x1b[9;%d;%dt", rows, cols))
		default:
			return false
		}
		return true
	})
	// Color scheme query: CSI ? 996 n.
	t.e.RegisterCsiHandler(ansi.Command('?', 0, 'n'), func(params ansi.Params) bool {
		if n, _, _ := params.Param(0, 0); n != 996 || len(params) != 1 {
			return false
		}
		if t.theme.dark() {
			t.e.Reply("\x1b[?997;1n")
		} else {
			t.e.Reply("\x1b[?997;2n")
		}
		return true
	})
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

func (t *cvtTerm) SetCellSize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.e.SetCellSize(w, h)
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
	t.snapshotRows(&b)
	pos := t.e.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", pos.Y+1, pos.X+1)
	if t.e.CursorHidden() {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	writeInputModes(&b, func(n int) bool { return t.modeSet(mode{number: n}) })
	writeTitle(&b, t.title)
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

// Text renders the text format (TERM-FORMAT-001).
func (t *cvtTerm) Text(o TextOptions) string {
	s, _ := t.Format(FormatOptions{Format: FormatText, Trim: o.Trim, Unwrap: o.Unwrap})
	return s
}

// oscBody strips the "N;" prefix from an OSC body.
func oscBody(data []byte, prefix string) []byte {
	if len(data) >= len(prefix) && string(data[:len(prefix)]) == prefix {
		return data[len(prefix):]
	}
	return nil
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
