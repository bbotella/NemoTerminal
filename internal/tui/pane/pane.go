// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package pane is one pane of the terminal UI: the data connection to a
// terminal block, the VT engine fed by it, and the way back for input and
// size (TUI-RENDER-001). The UI's event loop owns every Pane; a pane's own
// goroutines only read the stream and write to it, and tell the loop that
// something changed through Options.Notify.
package pane

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Opener opens a terminal block's data stream: a *clientcore.Conn
// attached to the block's session.
type Opener interface {
	OpenTerminal(ctx context.Context, sessionID, blockID string) (*clientcore.DataConn, error)
}

// State is where a pane's stream is.
type State int

const (
	// Opening: asking for the stream; the screen is what it was.
	Opening State = iota
	// Live: the screen follows the program.
	Live
	// Exited: the program ended; the screen is its last.
	Exited
	// Lost: the stream ended otherwise; Reopen starts it again.
	Lost
)

func (s State) String() string { return [...]string{"opening", "live", "exited", "lost"}[s] }

// Change says what Notify is about.
type Change int

const (
	// Screen: the screen changed; View shows how.
	Screen Change = iota
	// Title: the program set its title.
	Title
	// Bell: the program rang the bell.
	Bell
	// StateChanged: State changed.
	StateChanged
)

// Options configure a pane.
type Options struct {
	SessionID, BlockID string
	// Cols and Rows are the pane's size on screen; the block is asked to
	// take it.
	Cols, Rows int
	// Unsized: the pane has no place on screen yet. It takes the block's
	// own size and asks for none until Resize, so that other clients
	// showing the block do not see it change for a pane nobody sees.
	Unsized bool
	// Engine names the VT engine (vt.KnownEngines); "" is the default.
	Engine string
	// Notify is called from the pane's goroutines when something changed.
	// Screen changes are coalesced: after one, the next comes only once
	// View has been called. It must not block or call into the pane.
	Notify func(Change)
	// Timeout bounds opening the stream; default 10 s.
	Timeout time.Duration
}

// Pane is one pane. Its methods are for the UI's event loop.
type Pane struct {
	o Options

	mu       sync.Mutex
	term     vt.Terminal
	cols     int
	rows     int
	sized    bool // the block was asked to take cols×rows (Options.Unsized)
	state    State
	exitCode int
	err      error
	title    string
	data     *clientcore.DataConn
	gen      int // counts streams, so a stale reader's end is ignored
	closed   bool

	resizeNext *resizeReq // the latest size waiting for the block, sent in order
	resizing   bool       // a goroutine is sending resizeNext

	pending atomic.Bool // a Screen notification nobody has looked at
	input   chan []byte
	done    chan struct{}
}

// New makes a pane and opens its stream on op.
func New(op Opener, o Options) *Pane {
	if o.Cols <= 0 {
		o.Cols = 80
	}
	if o.Rows <= 0 {
		o.Rows = 24
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.Notify == nil {
		o.Notify = func(Change) {}
	}
	p := &Pane{o: o, cols: o.Cols, rows: o.Rows, sized: !o.Unsized, input: make(chan []byte, 64), done: make(chan struct{})}
	p.term = p.newTerm(o.Cols, o.Rows)
	go p.writeLoop()
	p.Reopen(op)
	return p
}

func (p *Pane) newTerm(cols, rows int) vt.Terminal {
	// Replies stay nil: the server's own engine answers the program.
	return vt.New(vt.Options{
		Cols: cols, Rows: rows, Engine: p.o.Engine,
		OnTitle: func(s string) {
			p.mu.Lock()
			p.title = s
			p.mu.Unlock()
			p.o.Notify(Title)
		},
		OnBell: func() { p.o.Notify(Bell) },
	})
}

// Reopen opens the stream again on op, as after the control connection
// came back (a new clientcore follower epoch). The screen stays until the
// new snapshot replaces it.
func (p *Pane) Reopen(op Opener) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.gen++
	gen := p.gen
	old := p.data
	p.data = nil
	p.state = Opening
	p.mu.Unlock()
	if old != nil {
		old.Close()
	}
	p.o.Notify(StateChanged)
	go p.run(op, gen)
}

// run opens the stream and reads it until it ends.
func (p *Pane) run(op Opener, gen int) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), p.o.Timeout)
		d, err := op.OpenTerminal(ctx, p.o.SessionID, p.o.BlockID)
		cancel()
		if err != nil {
			p.end(gen, Lost, 0, err)
			return
		}
		p.mu.Lock()
		if p.closed || gen != p.gen {
			p.mu.Unlock()
			d.Close()
			return
		}
		p.data = d
		// The block takes the pane's size (ATTACH-SIZE-001 rules apply),
		// through the same queue as Resize so the two keep their order.
		start := false
		if p.sized {
			p.resizeNext = &resizeReq{d, p.cols, p.rows}
			start = !p.resizing
			p.resizing = true
		}
		p.mu.Unlock()
		if start {
			go p.sendResizes()
		}
		retry, err := p.read(d, gen)
		if !retry {
			if err != nil {
				p.end(gen, Lost, 0, err)
			}
			return
		}
		// Too slow for the stream: the server closed it so that a fresh
		// snapshot can catch up (DATA-TERM-003).
	}
}

// read feeds the engine from d until the stream ends. It reports whether
// to open the stream again at once.
func (p *Pane) read(d *clientcore.DataConn, gen int) (retry bool, err error) {
	for {
		f, err := d.Read(context.Background())
		if err != nil {
			p.mu.Lock()
			stale := p.closed || gen != p.gen
			p.mu.Unlock()
			if stale {
				return false, nil
			}
			return clientcore.CloseCode(err) == 1008, err
		}
		switch f.Kind {
		case proto.FrameSnapshot:
			// A repaint from a reset terminal of the block's size.
			t := p.newTerm(f.Cols, f.Rows)
			t.Write(f.Data)
			p.mu.Lock()
			if p.closed || gen != p.gen {
				p.mu.Unlock()
				t.Close()
				return false, nil
			}
			old := p.term
			p.term = t
			if !p.sized {
				p.cols, p.rows = f.Cols, f.Rows
			} else if f.Cols != p.cols || f.Rows != p.rows {
				// The block has another size until our RESIZE lands.
				t.Resize(p.cols, p.rows)
			}
			p.state, p.err = Live, nil
			p.mu.Unlock()
			old.Close()
			p.o.Notify(StateChanged)
			p.changed()
		case proto.FrameOutput:
			p.mu.Lock()
			t := p.term
			p.mu.Unlock()
			t.Write(f.Data)
			p.changed()
		case proto.FrameExit:
			p.end(gen, Exited, f.ExitCode, nil)
			return false, nil
		}
	}
}

func (p *Pane) changed() {
	if p.pending.CompareAndSwap(false, true) {
		p.o.Notify(Screen)
	}
}

func (p *Pane) end(gen int, s State, code int, err error) {
	p.mu.Lock()
	if p.closed || gen != p.gen {
		p.mu.Unlock()
		return
	}
	p.state, p.exitCode, p.err = s, code, err
	d := p.data
	p.data = nil
	p.mu.Unlock()
	if d != nil {
		d.Close()
	}
	p.o.Notify(StateChanged)
}

// writeLoop sends input in order, without holding up the event loop.
func (p *Pane) writeLoop() {
	for {
		select {
		case b := <-p.input:
			p.mu.Lock()
			d := p.data
			p.mu.Unlock()
			if d != nil {
				ctx, cancel := context.WithTimeout(context.Background(), p.o.Timeout)
				_ = d.Input(ctx, b)
				cancel()
			}
		case <-p.done:
			return
		}
	}
}

// ErrBusy is returned by Input when the pane is not keeping up.
var ErrBusy = errors.New("pane: input queue full")

// Input sends b to the program. Input while the stream is not live is
// dropped.
func (p *Pane) Input(b []byte) error {
	p.mu.Lock()
	live := p.state == Live && !p.closed
	p.mu.Unlock()
	if !live || len(b) == 0 {
		return nil
	}
	select {
	case p.input <- append([]byte(nil), b...):
		return nil
	default:
		return ErrBusy
	}
}

// Resize gives the pane a new size on screen. The engine takes it at once,
// so drawing matches, and the block is asked to take it too.
func (p *Pane) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	p.mu.Lock()
	if p.closed || (p.sized && cols == p.cols && rows == p.rows) {
		p.mu.Unlock()
		return
	}
	p.cols, p.rows, p.sized = cols, rows, true
	t := p.term
	p.mu.Unlock()
	t.Resize(cols, rows)
	// The stream and the size are read again: a new stream may have opened
	// meanwhile, or another resize come, and the queue must hold the
	// current ones.
	p.mu.Lock()
	start := false
	if d := p.data; d != nil && !p.closed {
		p.resizeNext = &resizeReq{d, p.cols, p.rows}
		start = !p.resizing
		p.resizing = true
	}
	p.mu.Unlock()
	if start {
		go p.sendResizes()
	}
	p.changed()
}

type resizeReq struct {
	d          *clientcore.DataConn
	cols, rows int
}

// sendResizes asks the block for each size in turn, skipping any that a
// newer one replaced while the last was in flight, so the block ends at
// the size asked last.
func (p *Pane) sendResizes() {
	for {
		p.mu.Lock()
		r := p.resizeNext
		p.resizeNext = nil
		if r == nil {
			p.resizing = false
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), p.o.Timeout)
		_ = r.d.Resize(ctx, r.cols, r.rows)
		cancel()
	}
}

// View calls f with the rows that changed since the last View, or every
// row when all is set; see vt.Viewer. It returns the cursor.
func (p *Pane) View(all bool, f func(y int, row []vt.Cell)) vt.Cursor {
	p.pending.Store(false)
	p.mu.Lock()
	t := p.term
	p.mu.Unlock()
	return vt.ViewOf(t).View(all, f)
}

// Size is the pane's size on screen.
func (p *Pane) Size() (cols, rows int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows
}

// State returns where the stream is, the exit code once Exited, and why
// it was Lost.
func (p *Pane) State() (State, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.exitCode, p.err
}

// Title is the title the program set, or "".
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.title
}

// Modes are the terminal modes that change how the UI sends the program
// keys, mouse reports and pastes.
type Modes struct {
	CursorKeys     bool // application cursor keys (DECCKM)
	Mouse          int  // 0, or 9, 1000, 1002 or 1003: which mouse reports
	MouseSGR       bool // SGR mouse encoding (1006)
	BracketedPaste bool
	FocusEvents    bool
	AltScreen      bool
}

// Modes returns the program's current modes.
func (p *Pane) Modes() Modes {
	p.mu.Lock()
	t := p.term
	p.mu.Unlock()
	var m Modes
	for _, mi := range t.Modes() {
		if !mi.Set || mi.ANSI {
			continue
		}
		switch mi.Number {
		case 1:
			m.CursorKeys = true
		case 9, 1000, 1002, 1003: // the highest wins: 9 (X10) only alone
			m.Mouse = max(m.Mouse, mi.Number)
		case 1006:
			m.MouseSGR = true
		case 2004:
			m.BracketedPaste = true
		case 1004:
			m.FocusEvents = true
		}
	}
	m.AltScreen = t.AltScreen()
	return m
}

// Close ends the stream and frees the engine. The block keeps running.
func (p *Pane) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	d, t := p.data, p.term
	p.data = nil
	p.mu.Unlock()
	close(p.done)
	if d != nil {
		d.Close()
	}
	t.Close()
}
