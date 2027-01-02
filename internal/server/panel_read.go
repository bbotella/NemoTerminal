// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
)

type folderRead struct {
	cancel context.CancelFunc
}

func (p *panel) cancelReadLocked() {
	if p.reading != nil {
		p.reading.cancel()
		p.reading = nil
		p.model.(*blockui.Browser).Loading = false
	}
}

// Local folders usually finish in the first frame. If a reader takes
// longer, return control to the client and let Escape cancel it. A
// superseded read can never commit, even if a filesystem call finishes
// late or ignores the cancellation.
func (p *panel) readFolderLocked(load func(context.Context) (*blockui.Browser, error)) {
	p.cancelReadLocked()
	ctx, cancel := context.WithCancel(context.Background())
	r := &folderRead{cancel: cancel}
	p.reading = r
	b := p.model.(*blockui.Browser)
	b.Loading = true
	var next *blockui.Browser
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		next, err = load(ctx)
	}()
	commit := func() {
		if p.reading != r || p.closed.Load() {
			return
		}
		p.cancelReadLocked()
		if err != nil {
			p.status = err.Error()
			return
		}
		*b = *next
		p.status = ""
		p.clicked = ""
		p.remember()
		p.t.srv.requestSave()
	}
	select {
	case <-done:
		commit()
	case <-time.After(16 * time.Millisecond):
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-done:
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.reading == r && !p.closed.Load() {
				commit()
				p.drawLocked()
			}
		}()
	}
}
