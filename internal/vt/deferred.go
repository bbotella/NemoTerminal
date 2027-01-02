// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"io"
	"sync"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
)

// NewPanel delays allocating terminal state for blocks that might never
// have a viewer. Size negotiation and service diagnostics are passive.
// The wrapper preserves optional native snapshots only on supporting
// engines, so a client can pick a data format before drawing a frame.
func NewPanel(opts Options) Terminal {
	if !Available(opts.Engine) {
		opts.Engine = Engine
	}
	if opts.Cols <= 0 {
		opts.Cols = 80
	}
	if opts.Rows <= 0 {
		opts.Rows = 24
	}
	p := &deferred{opts: opts}
	if opts.Engine == "libghostty-vt" {
		return &nativePanel{p}
	}
	return p
}

type deferred struct {
	mu           sync.Mutex
	opts         Options
	active       Terminal
	cellW, cellH int
	theme        *Theme
	closed       bool
}

func (p *deferred) engine() string { return p.opts.Engine }

func (p *deferred) allocated() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.active != nil }

func (p *deferred) screen() Terminal {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.active == nil {
		t := New(p.opts)
		if p.cellW > 0 && p.cellH > 0 {
			t.SetCellSize(p.cellW, p.cellH)
		}
		if p.theme != nil {
			t.SetTheme(*p.theme)
			p.theme = nil
		}
		p.active = t
	}
	return p.active
}

func (p *deferred) Size() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		return p.active.Size()
	}
	return p.opts.Cols, p.opts.Rows
}

func (p *deferred) Resize(w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || w <= 0 || h <= 0 {
		return
	}
	p.opts.Cols, p.opts.Rows = w, h
	if p.active != nil {
		p.active.Resize(w, h)
	}
}

func (p *deferred) SetCellSize(w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.cellW, p.cellH = w, h
	if p.active != nil {
		p.active.SetCellSize(w, h)
	}
}

func (p *deferred) SetTheme(th Theme) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.active != nil {
		p.active.SetTheme(th)
	} else {
		p.theme = &th
	}
}

func (p *deferred) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	t := p.active
	p.active = nil
	p.mu.Unlock()
	if t != nil {
		return t.Close()
	}
	return nil
}

func (p *deferred) Write(b []byte) (int, error) {
	if t := p.screen(); t != nil {
		return t.Write(b)
	}
	return 0, io.ErrClosedPipe
}

func (p *deferred) Text(o TextOptions) string {
	if t := p.screen(); t != nil {
		return t.Text(o)
	}
	return ""
}

func (p *deferred) Format(o FormatOptions) (string, error) {
	if t := p.screen(); t != nil {
		return t.Format(o)
	}
	return "", io.ErrClosedPipe
}

func (p *deferred) Modes() []ModeInfo {
	if t := p.screen(); t != nil {
		return t.Modes()
	}
	return nil
}

func (p *deferred) ClearSequence() []byte {
	if t := p.screen(); t != nil {
		return t.ClearSequence()
	}
	return nil
}

func (p *deferred) AltScreen() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active != nil && p.active.AltScreen()
}

func (p *deferred) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		return p.active.Title()
	}
	return ""
}

func (p *deferred) Snapshot() []byte {
	if t := p.screen(); t != nil {
		return t.Snapshot()
	}
	return nil
}

func (p *deferred) EncodeKey(k keyenc.Key) ([]byte, bool) {
	if t, ok := p.screen().(KeyEncoder); ok {
		return t.EncodeKey(k)
	}
	return nil, false
}

type nativePanel struct{ *deferred }

func (p *nativePanel) NativeSnapshot() ([]byte, error) {
	if t, ok := p.screen().(interface{ NativeSnapshot() ([]byte, error) }); ok {
		return t.NativeSnapshot()
	}
	return nil, io.ErrClosedPipe
}

func (p *nativePanel) PageMemory() (uint64, uint64, uint64, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.active.(interface {
		PageMemory() (uint64, uint64, uint64, uint64)
	}); ok {
		return t.PageMemory()
	}
	return 0, 0, 0, 0
}
