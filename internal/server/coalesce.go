// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"sync"
	"time"
)

// coalesceGap is the shortest time between two program-driven events of
// one name from one block (TERM-RATE-001).
const coalesceGap = 50 * time.Millisecond

// coalescer limits events a program can raise at will (titles,
// notifications, progress) so that a loop printing them cannot fill the
// clients' queues: the first event goes out at once, later ones within the
// gap collapse into the latest, sent when the gap ends.
type coalescer struct {
	mu      sync.Mutex
	last    map[string]time.Time
	pending map[string]obj
}

// emitCoalesced sends a block event through the block's coalescer.
func (t *termBlock) emitCoalesced(name string, p obj) {
	c := &t.coalesce
	c.mu.Lock()
	if c.last == nil {
		c.last, c.pending = map[string]time.Time{}, map[string]obj{}
	}
	now := time.Now()
	if _, waiting := c.pending[name]; waiting {
		c.pending[name] = p // a flush is already scheduled; it sends the latest
		c.mu.Unlock()
		return
	}
	if since := now.Sub(c.last[name]); since < coalesceGap {
		c.pending[name] = p
		time.AfterFunc(coalesceGap-since, func() { t.flushCoalesced(name) })
		c.mu.Unlock()
		return
	}
	c.last[name] = now
	c.mu.Unlock()
	t.srv.blockEvent(t.block, name, p)
}

func (t *termBlock) flushCoalesced(name string) {
	c := &t.coalesce
	c.mu.Lock()
	p, ok := c.pending[name]
	delete(c.pending, name)
	c.last[name] = time.Now()
	c.mu.Unlock()
	if ok {
		t.srv.blockEvent(t.block, name, p)
	}
}
