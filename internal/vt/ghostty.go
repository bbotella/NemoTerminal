// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

// This file is the libghostty-vt engine, built only with the ghostty tag
// (spike S3, spec/architecture/libghostty-vt.md). It needs cgo and a
// libghostty-vt built by tools/ghostty/build-libghostty-vt.sh, found through
// PKG_CONFIG_PATH. Default builds use cvt and stay pure Go.

package vt

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mitchellh.com/libghostty"
)

// Engine names the build's default terminal engine. A build with the
// ghostty tag has cvt too, which Options.Engine can ask for
// (CFG-SET-005).
const Engine = "libghostty-vt"

var engines = map[string]func(Options) Terminal{"libghostty-vt": newGhostty, "cvt": newCVT}

func (*ghosttyTerm) engine() string { return "libghostty-vt" }

type ghosttyTerm struct {
	mu      sync.Mutex
	t       *libghostty.Terminal
	theme   Theme
	title   string
	replies *replyQueue
	closed  bool
	stop    chan struct{} // ends compressLoop

	// osc maps OSC numbers to the handlers of Options.OSC. libghostty-vt
	// parses some of them itself (7501 is its program status protocol) and
	// reports only unknown ones, so Write finds the raw strings with
	// VTWriteUntil instead and hands each finished one to its handler.
	osc    map[int]func([]byte)
	inOSC  bool
	oscBuf []byte
}

// maxOSCBytes bounds the OSC string Write keeps for a handler; a longer one
// is dropped.
const maxOSCBytes = 1 << 20

// NativeSnapshotter is implemented by engines that can serialise their whole
// state (screen, scrollback, modes, parser state) in libghostty-vt's own
// snapshot format, the one the reference sends first on
// rex.data.terminal.v1 (DATA-TERM-001, DEV-005).
type NativeSnapshotter interface {
	NativeSnapshot() ([]byte, error)
}

// NativeContinuationBytes bounds the unfinished sequence a native snapshot
// can carry (DATA-TERM-001).
const NativeContinuationBytes = 64 << 10

func newGhostty(o Options) Terminal {
	if o.Cols <= 0 {
		o.Cols = 80
	}
	if o.Rows <= 0 {
		o.Rows = 24
	}
	if o.ScrollbackLines <= 0 {
		o.ScrollbackLines = DefaultScrollbackLines
	}
	g := &ghosttyTerm{replies: newReplyQueue(o.Replies), osc: o.OSC, stop: make(chan struct{})}
	opts := []libghostty.TerminalOption{
		libghostty.WithSize(uint16(min(o.Cols, 1000)), uint16(min(o.Rows, 500))),
		libghostty.WithMaxScrollbackLines(uint(o.ScrollbackLines)),
		libghostty.WithMaxScrollbackBytes(uint(MaxScrollbackBytes)),
		// NativeSnapshot works inside an unfinished sequence only when the
		// library keeps its bytes; past this many it fails, as the
		// reference's does (DATA-TERM-001).
		libghostty.WithContinuationMaxBytes(NativeContinuationBytes),
		// The reference reports grapheme clustering on by default.
		libghostty.WithModeDefault(libghostty.ModeGraphemeCluster, true),
		libghostty.WithWritePty(func(_ *libghostty.Terminal, data []byte) {
			g.replies.push(data)
		}),
		libghostty.WithTitleChanged(func(t *libghostty.Terminal) {
			s, _ := t.Title() // called inside Write, with g.mu held
			g.title = s
			if o.OnTitle != nil {
				o.OnTitle(s)
			}
		}),
		libghostty.WithBell(func(*libghostty.Terminal) {
			if o.OnBell != nil {
				o.OnBell()
			}
		}),
		libghostty.WithColorScheme(func(*libghostty.Terminal) (libghostty.ColorScheme, bool) {
			if g.theme.dark() { // inside Write, with g.mu held
				return libghostty.ColorSchemeDark, true
			}
			return libghostty.ColorSchemeLight, true
		}),
	}
	t, err := libghostty.NewTerminal(opts...)
	if err != nil {
		panic(fmt.Sprintf("vt: libghostty-vt terminal: %v", err))
	}
	g.t = t
	go g.compressLoop()
	// The reference's first 16 colors (theme.go); the rest are xterm's.
	var pal libghostty.Palette
	for i := range pal {
		pal[i] = toRGB(builtinColor(i))
	}
	_ = t.SetColorPalette(&pal)
	return g
}

func toRGB(c color.Color) libghostty.ColorRGB {
	r, g, b := rgb8(c)
	return libghostty.ColorRGB{R: r, G: g, B: b}
}

func (g *ghosttyTerm) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, io.ErrClosedPipe
	}
	if len(g.osc) == 0 {
		g.t.VTWrite(p)
		return len(p), nil
	}
	want := libghostty.TerminalBoundaryOSCStart | libghostty.TerminalBoundaryOSCEnd
	for rest := p; len(rest) > 0; {
		stop, err := g.t.VTWriteUntil(rest, want)
		if err != nil {
			return len(p) - len(rest), err
		}
		seg := rest[:stop.Consumed]
		rest = rest[stop.Consumed:]
		if g.inOSC && len(g.oscBuf) <= maxOSCBytes {
			g.oscBuf = append(g.oscBuf, seg...)
		}
		if stop.Reached&libghostty.TerminalBoundaryOSCEnd != 0 && g.inOSC {
			g.inOSC = false
			g.dispatchOSC(g.oscBuf)
		}
		if stop.Reached&libghostty.TerminalBoundaryOSCStart != 0 {
			g.inOSC, g.oscBuf = true, g.oscBuf[:0]
		}
	}
	return len(p), nil
}

// dispatchOSC hands a finished OSC string, "N;payload" plus its
// terminator, to the handler for N.
func (g *ghosttyTerm) dispatchOSC(s []byte) {
	if len(s) > maxOSCBytes {
		return
	}
	switch {
	case bytes.HasSuffix(s, []byte("\x1b\\")):
		s = s[:len(s)-2]
	case len(s) > 0 && (s[len(s)-1] == 0x07 || s[len(s)-1] == 0x9c):
		s = s[:len(s)-1]
	}
	num, payload, _ := bytes.Cut(s, []byte{';'})
	n, err := strconv.Atoi(string(num))
	if err != nil {
		return
	}
	if h := g.osc[n]; h != nil {
		h(append([]byte(nil), payload...))
	}
}

func (g *ghosttyTerm) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// The same grid clamp as the cvt engine (DEV-007).
	_ = g.t.Resize(uint16(min(cols, 1000)), uint16(min(rows, 500)), 0, 0)
}

func (g *ghosttyTerm) Size() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, _ := g.t.Cols()
	r, _ := g.t.Rows()
	return int(c), int(r)
}

func (g *ghosttyTerm) AltScreen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.altScreen()
}

func (g *ghosttyTerm) altScreen() bool {
	s, err := g.t.ActiveScreen()
	return err == nil && s == libghostty.ScreenAlternate
}

func (g *ghosttyTerm) Title() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.title
}

func (g *ghosttyTerm) Text(o TextOptions) string {
	s, _ := g.Format(FormatOptions{Format: FormatText, Trim: o.Trim, Unwrap: o.Unwrap})
	return s
}

var ghosttyExtras = []struct {
	ours   Extra
	theirs libghostty.FormatterExtras
}{
	{ExtraCharsets, libghostty.FormatterExtraCharsets},
	{ExtraCursor, libghostty.FormatterExtraCursor},
	{ExtraHyperlink, libghostty.FormatterExtraHyperlink},
	{ExtraKeyboard, libghostty.FormatterExtraKeyboard},
	{ExtraKittyKeyboard, libghostty.FormatterExtraKittyKeyboard},
	{ExtraModes, libghostty.FormatterExtraModes},
	{ExtraPalette, libghostty.FormatterExtraPalette},
	{ExtraProtection, libghostty.FormatterExtraProtection},
	{ExtraPwd, libghostty.FormatterExtraPwd},
	{ExtraScrollingRegion, libghostty.FormatterExtraScrollingRegion},
	{ExtraStyle, libghostty.FormatterExtraStyle},
	{ExtraTabstops, libghostty.FormatterExtraTabstops},
}

// Format renders through libghostty-vt's formatter, streamed into the
// output, which stops at the limit (TERM-FORMAT-008).
func (g *ghosttyTerm) Format(o FormatOptions) (string, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = MaxFormatBytes
	}
	opts := []libghostty.FormatterOption{libghostty.WithFormatterUnwrap(o.Unwrap)}
	switch o.Format {
	case FormatHTML:
		opts = append(opts, libghostty.WithFormatterFormat(libghostty.FormatterFormatHTML),
			libghostty.WithFormatterExtras(libghostty.FormatterExtrasNone))
	case FormatVT:
		var ex libghostty.FormatterExtras
		for _, e := range ghosttyExtras {
			if o.Extras&e.ours != 0 {
				ex |= e.theirs
			}
		}
		// Without trim the vt format keeps every row and the spaces a
		// program wrote, as TERM-FORMAT-006 asks.
		opts = append(opts, libghostty.WithFormatterFormat(libghostty.FormatterFormatVT),
			libghostty.WithFormatterExtras(ex), libghostty.WithFormatterTrim(false))
	default:
		opts = append(opts, libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
			libghostty.WithFormatterTrim(o.Trim))
	}
	g.mu.Lock()
	if o.Format == FormatVT && o.Extras&ExtraPwd != 0 {
		_ = g.t.SetPwd(o.Pwd)
	}
	f, err := libghostty.NewFormatter(g.t, opts...)
	if err != nil {
		g.mu.Unlock()
		return "", err
	}
	var b strings.Builder
	// libghostty-vt 1.1.0 writes the directory of the pwd extra with its
	// C string terminator, a NUL before the ST; no other output of the vt
	// format holds a NUL (cells and OSC 8 URIs cannot), so drop them.
	lw := &limitWriter{b: &b, limit: limit, dropNUL: o.Format == FormatVT && o.Extras&ExtraPwd != 0}
	_, err = f.WriteTo(lw)
	f.Close()
	g.mu.Unlock()
	if lw.over {
		return "", ErrTooLarge
	}
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

// limitWriter fails once more than limit bytes are written to it, which
// stops the formatter early. With dropNUL it leaves out NUL bytes, which do
// not count towards the limit.
type limitWriter struct {
	b       *strings.Builder
	limit   int
	over    bool
	dropNUL bool
}

func (w *limitWriter) Write(p []byte) (int, error) {
	n := len(p)
	if w.dropNUL && bytes.IndexByte(p, 0) >= 0 {
		p = bytes.ReplaceAll(p, []byte{0}, nil)
	}
	if w.b.Len()+len(p) > w.limit {
		w.over = true
		return 0, ErrTooLarge
	}
	w.b.Write(p)
	return n, nil
}

// SetTheme sets the default colors and palette (TERM-THEME-001).
func (g *ghosttyTerm) SetTheme(th Theme) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.theme = th
	set := func(c color.Color, f func(*libghostty.ColorRGB) error) {
		if c == nil {
			_ = f(nil)
			return
		}
		v := toRGB(c)
		_ = f(&v)
	}
	set(th.Foreground, g.t.SetColorForeground)
	set(th.Background, g.t.SetColorBackground)
	set(th.Cursor, g.t.SetColorCursor)
	var pal libghostty.Palette
	for i := range pal {
		c, ok := th.Palette[i]
		if !ok {
			c = builtinColor(i)
		}
		pal[i] = toRGB(c)
	}
	_ = g.t.SetColorPalette(&pal)
}

// Modes lists the modes of modeTable as libghostty-vt reports them.
func (g *ghosttyTerm) Modes() []ModeInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ModeInfo, 0, len(modeTable))
	for _, m := range modeTable {
		set, err := g.t.Mode(libghostty.NewMode(uint16(m.number), m.ansi))
		if err != nil {
			set = m.def
		}
		out = append(out, ModeInfo{Name: m.name, Number: m.number, ANSI: m.ansi, Set: set, Default: m.def})
	}
	return out
}

// ClearSequence follows TERM-CLEAR-001 like the cvt engine, except that the
// C API does not expose the scrolling region, so a region set by the
// program is not restored after the move (a gap of this engine).
func (g *ghosttyTerm) ClearSequence() []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.altScreen() {
		return nil
	}
	x, _ := g.t.CursorX()
	y, _ := g.t.CursorY()
	var b strings.Builder
	if y > 0 {
		fmt.Fprintf(&b, "\x1b[r\x1b[H\x1b[%dM", y)
	}
	fmt.Fprintf(&b, "\x1b[1;%dH\x1b[3J", x+1)
	return []byte(b.String())
}

// Snapshot repaints the active screen (DATA-TERM-002) with the VT
// formatter limited to the screen's rows by a selection.
func (g *ghosttyTerm) Snapshot() []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	var b strings.Builder
	b.WriteString("\x1b[0m")
	alt := g.altScreen()
	if alt {
		b.WriteString("\x1b[?1049h")
	}
	b.WriteString("\x1b[H\x1b[2J")
	cols, _ := g.t.Cols()
	rows, _ := g.t.Rows()
	start, err1 := g.t.GridRef(libghostty.Point{Tag: libghostty.PointTagActive})
	end, err2 := g.t.GridRef(libghostty.Point{Tag: libghostty.PointTagActive, X: cols - 1, Y: uint32(rows - 1)})
	if err1 == nil && err2 == nil {
		sel := libghostty.Selection{Start: *start, End: *end}
		f, err := libghostty.NewFormatter(g.t,
			libghostty.WithFormatterFormat(libghostty.FormatterFormatVT),
			libghostty.WithFormatterExtras(libghostty.FormatterExtrasNone),
			libghostty.WithFormatterSelection(&sel))
		if err == nil {
			if out, err := f.Format(); err == nil {
				// Rows end in CRLF; the last one must not scroll the screen.
				b.Write(bytes.TrimRight(out, "\r\n"))
			}
			f.Close()
		}
	}
	x, _ := g.t.CursorX()
	y, _ := g.t.CursorY()
	fmt.Fprintf(&b, "\x1b[0m\x1b[%d;%dH", y+1, x+1)
	if vis, _ := g.t.CursorVisible(); vis {
		b.WriteString("\x1b[?25h")
	} else {
		b.WriteString("\x1b[?25l")
	}
	return []byte(b.String())
}

// NativeSnapshot encodes the whole terminal in libghostty-vt's snapshot
// format (it begins with "GHOSTSNP").
func (g *ghosttyTerm) NativeSnapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, io.ErrClosedPipe
	}
	return g.t.Snapshot()
}

// compressLoop compresses the scrollback in small steps while the terminal
// is idle: libghostty-vt keeps history pages uncompressed until asked, and
// a full 64 MiB scrollback otherwise stays that size.
func (g *ghosttyTerm) compressLoop() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last uint64
	for {
		select {
		case <-g.stop:
			return
		case <-tick.C:
		}
		for i := 0; i < 64; i++ {
			g.mu.Lock()
			if g.closed {
				g.mu.Unlock()
				return
			}
			act, _ := g.t.CompressionActivity()
			if i == 0 && act == last {
				g.mu.Unlock()
				break
			}
			r, err := g.t.Compress(libghostty.TerminalCompressionIncremental)
			last, _ = g.t.CompressionActivity()
			g.mu.Unlock()
			if err != nil || r != libghostty.TerminalCompressionPending {
				break
			}
		}
	}
}

func (g *ghosttyTerm) Close() error {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		close(g.stop)
		g.t.Close()
	}
	g.mu.Unlock()
	g.replies.close()
	return nil
}

// replyQueue hands the emulator's replies to the program from a goroutine
// of its own, so a program that does not read them never blocks Write
// (TERM-VT-001).
type replyQueue struct {
	mu   sync.Mutex
	cond *sync.Cond
	buf  [][]byte
	done bool
	out  io.Writer
	exit chan struct{}
}

func newReplyQueue(w io.Writer) *replyQueue {
	q := &replyQueue{out: w, exit: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	go q.run()
	return q
}

func (q *replyQueue) push(p []byte) {
	if q.out == nil || len(p) == 0 {
		return
	}
	q.mu.Lock()
	q.buf = append(q.buf, append([]byte(nil), p...))
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *replyQueue) run() {
	defer close(q.exit)
	for {
		q.mu.Lock()
		for len(q.buf) == 0 && !q.done {
			q.cond.Wait()
		}
		if q.done {
			q.mu.Unlock()
			return
		}
		batch := q.buf
		q.buf = nil
		q.mu.Unlock()
		for _, p := range batch {
			_, _ = q.out.Write(p)
		}
	}
}

func (q *replyQueue) close() {
	q.mu.Lock()
	q.done = true
	q.mu.Unlock()
	q.cond.Broadcast()
	<-q.exit
}
