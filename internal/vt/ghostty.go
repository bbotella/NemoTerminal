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
	"runtime"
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
	// reads counts the calls that read the whole scrollback. Reading
	// compressed history restores it without changing the library's
	// compression activity token, so compressLoop watches this too.
	reads uint64
	// effects sets this terminal's callbacks on a libghostty-vt terminal.
	effects func(*libghostty.Terminal)
	// cellW and cellH are the cell size in pixels (SetCellSize).
	cellW, cellH int

	// osc maps OSC numbers to the handlers of Options.OSC. libghostty-vt
	// parses some of them itself (7501 is its program status protocol) and
	// reports only unknown ones, so Write finds the raw strings with
	// VTWriteUntil instead and hands each finished one to its handler.
	osc        map[int]func([]byte)
	inOSC      bool
	oscBuf     []byte
	view       ghosttyView // View's render state
	scrollView ghosttyView // ViewAt's, apart from View's dirty rows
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
	g := &ghosttyTerm{replies: newReplyQueue(o.Replies), osc: o.OSC, stop: make(chan struct{}), cellW: 8, cellH: 16}
	// The effects are set on every terminal g uses: this one and those
	// rebuild makes.
	g.effects = func(t *libghostty.Terminal) {
		t.SetEffectWritePty(func(_ *libghostty.Terminal, data []byte) {
			g.replies.push(data)
		})
		t.SetEffectTitleChanged(func(t *libghostty.Terminal) {
			s, _ := t.Title() // called inside Write, with g.mu held
			g.title = s
			if o.OnTitle != nil {
				o.OnTitle(s)
			}
		})
		t.SetEffectBell(func(*libghostty.Terminal) {
			if o.OnBell != nil {
				o.OnBell()
			}
		})
		// Size reports (XTWINOPS and mode 2048), with g's cell size; called
		// inside Write or Resize, with g.mu held (TERM-RESIZE-001).
		t.SetEffectSize(func(t *libghostty.Terminal) (libghostty.SizeReportSize, bool) {
			c, _ := t.Cols()
			r, _ := t.Rows()
			return libghostty.SizeReportSize{Rows: r, Columns: c, CellWidth: uint32(g.cellW), CellHeight: uint32(g.cellH)}, true
		})
		t.SetEffectColorScheme(func(*libghostty.Terminal) (libghostty.ColorScheme, bool) {
			if g.theme.dark() { // inside Write, with g.mu held
				return libghostty.ColorSchemeDark, true
			}
			return libghostty.ColorSchemeLight, true
		})
	}
	t, err := libghostty.NewTerminal(
		libghostty.WithSize(uint16(min(o.Cols, 1000)), uint16(min(o.Rows, 500))),
		libghostty.WithMaxScrollbackLines(uint(o.ScrollbackLines)),
		libghostty.WithMaxScrollbackBytes(uint(MaxScrollbackBytes)),
		// NativeSnapshot works inside an unfinished sequence only when the
		// library keeps its bytes; past this many it fails, as the
		// reference's does (DATA-TERM-001).
		libghostty.WithContinuationMaxBytes(NativeContinuationBytes),
		// The reference reports grapheme clustering on by default.
		libghostty.WithModeDefault(libghostty.ModeGraphemeCluster, true),
	)
	if err != nil {
		panic(fmt.Sprintf("vt: libghostty-vt terminal: %v", err))
	}
	g.effects(t)
	g.t = t
	go g.compressLoop()
	g.SetTheme(Theme{})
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
	_ = g.t.Resize(uint16(min(cols, 1000)), uint16(min(rows, 500)), uint32(g.cellW), uint32(g.cellH))
}

func (g *ghosttyTerm) SetCellSize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cellW, g.cellH = w, h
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
		// Without trim the vt format keeps every row; with it the blank
		// rows at the end are left out. Either way the spaces a program
		// wrote stay, as TERM-FORMAT-006 asks.
		opts = append(opts, libghostty.WithFormatterFormat(libghostty.FormatterFormatVT),
			libghostty.WithFormatterExtras(ex), libghostty.WithFormatterTrim(o.Trim))
	default:
		opts = append(opts, libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
			libghostty.WithFormatterTrim(o.Trim))
	}
	g.mu.Lock()
	if o.Area != nil {
		sel, err := g.selection(o.Area)
		if err != nil {
			g.mu.Unlock()
			return "", err
		}
		opts = append(opts, libghostty.WithFormatterSelection(sel))
	}
	if o.Format == FormatVT && o.Extras&ExtraPwd != 0 {
		_ = g.t.SetPwd(o.Pwd)
	}
	g.reads++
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
	th = th.defaults()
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

// ClearSequence follows TERM-CLEAR-001 like the cvt engine.
func (g *ghosttyTerm) ClearSequence() []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.altScreen() {
		return nil
	}
	x, _ := g.t.CursorX()
	y, _ := g.t.CursorY()
	return clearBytes(int(x), int(y))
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
	writeInputModes(&b, func(n int) bool {
		set, err := g.t.Mode(libghostty.NewMode(uint16(n), false))
		return err == nil && set
	})
	writeTitle(&b, g.title)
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
	g.reads++
	return g.t.Snapshot()
}

// Idle compression of the scrollback (spec/architecture/libghostty-vt.md,
// Memory). libghostty-vt keeps history pages uncompressed until asked, so a
// full 64 MiB scrollback would otherwise stay that size; compressed, it takes
// about 1 MiB, in about 10 ms of steps of some 50 µs each.
const (
	// compressTick is how often a terminal's activity token is read.
	compressTick = 250 * time.Millisecond
	// compressIdle is how long the token must stay the same before the
	// terminal counts as quiet and its history is compressed.
	compressIdle = time.Second
	// compressStale bounds how long a terminal that never goes quiet (a
	// program printing a line a second, say) keeps history uncompressed:
	// its pass then runs even though output goes on. The work is what the
	// next quiet pass would do anyway.
	compressStale = 30 * time.Second
	// compressMaxSteps bounds one pass, in case writes keep it pending.
	compressMaxSteps = 4096
	// rebuildMinPages is how many uncompressed history pages (about 400
	// KiB each) a quiet terminal needs for rebuild to be worth its cost.
	rebuildMinPages = 8
)

// rebuildOnQuiet tells whether a quiet terminal is rebuilt (rebuild)
// rather than only compressed. On macOS the library gives a compressed page
// back with madvise(MADV_FREE_REUSABLE), which the kernel ignores for memory
// a fork(2) has shared with a child since it was written: the server forks
// for every program it starts, so compression alone frees almost nothing
// there. On Linux, MADV_DONTNEED frees the pages whatever the forks.
var rebuildOnQuiet = runtime.GOOS == "darwin"

// compressLoop compresses the scrollback once the terminal is quiet, and
// at least every compressStale while it is not. A busy terminal pays only
// for reading its activity token four times a second. Quiet means that
// neither output (the activity token) nor a reader of the whole scrollback
// (reads), which restores compressed pages, has touched it for
// compressIdle.
func (g *ghosttyTerm) compressLoop() {
	tick := time.NewTicker(compressTick)
	defer tick.Stop()
	var seen, seenReads uint64
	changed := time.Now() // when seen or seenReads last changed
	done := true          // the last pass finished and nothing changed since
	lastPass := time.Now()
	for {
		select {
		case <-g.stop:
			return
		case now := <-tick.C:
			g.mu.Lock()
			if g.closed {
				g.mu.Unlock()
				return
			}
			act, err := g.t.CompressionActivity()
			reads := g.reads
			g.mu.Unlock()
			if err != nil {
				return
			}
			if act != seen || reads != seenReads {
				seen, seenReads, changed, done = act, reads, now, false
			}
			quiet := now.Sub(changed) >= compressIdle
			if done || !quiet && now.Sub(lastPass) < compressStale {
				continue
			}
			lastPass = now
			if quiet && rebuildOnQuiet && !g.rebuildIfWorthIt(seen) {
				return
			}
			act, complete, alive := g.compressPass(seen, quiet)
			if !alive {
				return
			}
			if act != seen {
				seen, changed = act, time.Now()
			}
			done = quiet && complete
		}
	}
}

// rebuildIfWorthIt rebuilds the terminal when it is still quiet (its
// activity token is seen) and holds enough uncompressed history. It returns
// false once the terminal is closed.
func (g *ghosttyTerm) rebuildIfWorthIt(seen uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	if act, _ := g.t.CompressionActivity(); act != seen {
		return true
	}
	mu, err := g.t.MemoryUsage()
	if err != nil || !mu.CompressionSupported || mu.Primary.Pages-mu.Primary.CompressedPages < rebuildMinPages {
		return true
	}
	g.rebuild()
	return true
}

// rebuildBuf holds the snapshots rebuild decodes, one at a time: a full
// scrollback's is about 6.5 MiB, which a fresh buffer for each rebuild would
// leave to the garbage collector.
var rebuildBuf struct {
	sync.Mutex
	b []byte
}

// rebuild replaces the library's terminal with one decoded from its
// snapshot, its history compressed page by page as it is decoded, and
// closes the old one, which unmaps its pages. The snapshot keeps the whole
// state (screens, history, modes and their defaults, colors, scrolling
// region, tab stops, title, directory, scrollback limits); only the effects
// are set again. Freshly mapped pages are not yet shared with any child, so
// their compression frees them. A full 64 MiB history takes about 35 ms.
// When the snapshot cannot be taken (inside an unfinished sequence longer
// than NativeContinuationBytes, say) nothing changes. Called with g.mu held.
func (g *ghosttyTerm) rebuild() {
	if g.effects == nil {
		return // a viewer from RestoreNativeSnapshot
	}
	rebuildBuf.Lock()
	defer rebuildBuf.Unlock()
	n, err := g.t.SnapshotBuf(rebuildBuf.b)
	if err != nil && n > len(rebuildBuf.b) {
		rebuildBuf.b = make([]byte, n+n/4)
		n, err = g.t.SnapshotBuf(rebuildBuf.b)
	}
	if err != nil {
		return
	}
	dec, err := libghostty.NewSnapshotDecoderBytes(rebuildBuf.b[:n])
	if err != nil {
		return
	}
	defer dec.Close()
	// The new terminal keeps tracking an unfinished sequence, with the same
	// limit, so that NativeSnapshot goes on working inside one.
	if dec.SetCompressHistory(true) != nil || dec.SetMaxContinuationBytes(NativeContinuationBytes) != nil ||
		dec.SetRetainContinuation(true) != nil {
		return
	}
	t, err := dec.Decode()
	if err != nil {
		return
	}
	g.effects(t)
	old := g.t
	g.t = t
	old.Close()
}

// compressPass runs incremental compression steps, each under the lock, so
// that output waits at most one step. A pass that began on a quiet terminal
// stops as soon as output changes the activity token from seen; a stale one
// carries on. It returns the token it last saw, whether the pass completed,
// and false once the terminal is closed.
func (g *ghosttyTerm) compressPass(seen uint64, quiet bool) (act uint64, complete, alive bool) {
	act = seen
	for range compressMaxSteps {
		g.mu.Lock()
		if g.closed {
			g.mu.Unlock()
			return act, false, false
		}
		act, _ = g.t.CompressionActivity()
		if quiet && act != seen {
			g.mu.Unlock()
			return act, false, true
		}
		r, err := g.t.Compress(libghostty.TerminalCompressionIncremental)
		g.mu.Unlock()
		if err != nil || r != libghostty.TerminalCompressionPending {
			return act, err == nil, true
		}
	}
	return act, false, true
}

func (g *ghosttyTerm) Close() error {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		close(g.stop)
		g.view.close()
		g.scrollView.close()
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

// selection uses untracked grid references only under the terminal lock.
func (g *ghosttyTerm) selection(a *Area) (*libghostty.Selection, error) {
	w, err := g.t.Cols()
	if err != nil {
		return nil, err
	}
	h, err := g.t.Rows()
	if err != nil {
		return nil, err
	}
	hx, err := g.t.ScrollbackRows()
	if err != nil {
		return nil, err
	}
	x, err := g.t.CursorX()
	if err != nil {
		return nil, err
	}
	y, err := g.t.CursorY()
	if err != nil {
		return nil, err
	}
	r, err := a.resolve(int(w), int(h), int(hx), int(x), int(y))
	if err != nil {
		return nil, err
	}
	grid := func(p cellPos) (*libghostty.GridRef, error) {
		return g.t.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(p.x), Y: uint32(p.y)})
	}
	start, err := grid(r.start)
	if err != nil {
		return nil, err
	}
	end, err := grid(r.end)
	if err != nil {
		return nil, err
	}
	return &libghostty.Selection{Start: *start, End: *end, Rectangle: r.rectangle}, nil
}

// PageMemory returns pages, resident and virtual page bytes, and image
// storage separately. Sampling never forces a decompression.
func (g *ghosttyTerm) PageMemory() (uint64, uint64, uint64, uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, 0, 0, 0
	}
	u, err := g.t.MemoryUsage()
	if err != nil {
		return 0, 0, 0, 0
	}
	m := u.Total()
	return m.Pages, m.ResidentBytes, m.VirtualBytes, m.ImageBytes
}
