// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

// rex.data.terminal.v1 (DATA-TERM-001, DATA-TERM-004..007): a native
// snapshot, then the program's output as it was written, with the stream's
// own events carried in-band. Served only for blocks whose engine can write
// the native snapshot (libghostty-vt); others refuse the subprotocol
// (DEV-005).

// nativeSnapshotter is the engine side: vt's libghostty-vt engine has it.
type nativeSnapshotter interface {
	NativeSnapshot() ([]byte, error)
}

const (
	// eventDeadline is how long an in-band event may wait for the stream
	// to leave a sequence before the connection is closed (DATA-TERM-005).
	eventDeadline = 250 * time.Millisecond

	closeBlockClosed = websocket.StatusCode(4000) // DATA-TERM-007
)

// Close reasons of rex.data.terminal.v1 connections (DATA-TERM-007).
const (
	reasonBlockClosed = "block closed"
	reasonReconnect   = "data reconnect required"
	reasonCanceled    = "data provider canceled"
	reasonFailed      = "data provider failed"
)

var errStreamBusy = errors.New("the client already streams this block")

// errBlockEnded is subscribeRex's answer once the block is closing.
var errBlockEnded = errors.New("the block is closing")

// nativeSnapshots reports whether the block's engine can serve
// rex.data.terminal.v1.
func (t *termBlock) nativeSnapshots() bool {
	_, ok := t.vt.(nativeSnapshotter)
	return ok
}

// rexEvent builds the in-band message ESC _ rex1 ; NONCE ; JSON ESC \.
func rexEvent(nonce uint64, v any) []byte {
	j, _ := json.Marshal(v)
	b := make([]byte, 0, len(j)+40)
	b = append(b, "\x1b_rex1;"...)
	b = strconv.AppendUint(b, nonce, 10)
	b = append(b, ';')
	b = append(b, j...)
	return append(b, "\x1b\\"...)
}

type rexResize struct {
	Type         string  `json:"type"`
	Cols         int     `json:"cols"`
	Rows         int     `json:"rows"`
	CellWidthPx  int     `json:"cell_width_px"`
	CellHeightPx int     `json:"cell_height_px"`
	Owner        *string `json:"owner"`
}

type rexChildExited struct {
	Type     string `json:"type"`
	ExitCode int    `json:"exit_code"`
}

// subscribeRex registers a rex.data.terminal.v1 connection of client c and
// takes its snapshot, atomically with the output that follows. A client
// holds at most one such connection to a block (errStreamBusy).
func (t *termBlock) subscribeRex(c *conn, nonce uint64) ([]byte, *subscriber, error) {
	t.outMu.Lock()
	defer t.outMu.Unlock()
	if t.ended {
		return nil, nil, errBlockEnded
	}
	for sub := range t.subs {
		if sub.rex && sub.client == c && c != nil {
			return nil, nil, errStreamBusy
		}
	}
	ns, _ := t.vt.(nativeSnapshotter)
	if ns == nil {
		return nil, nil, errors.New("the engine has no native snapshot")
	}
	snap, err := ns.NativeSnapshot()
	if err != nil {
		return nil, nil, err
	}
	sub := newSubscriber()
	sub.rex, sub.client, sub.nonce = true, c, nonce
	if t.outDone {
		sub.pushEvent(rexEvent(nonce, rexChildExited{"child_exited", t.exitCode()}))
	}
	if t.subs == nil {
		t.subs = map[*subscriber]bool{}
	}
	t.subs[sub] = true
	return snap, sub, nil
}

func (t *termBlock) exitCode() int {
	if info := t.exitInfo(); info != nil {
		return info.ExitCode
	}
	return -1
}

// rexEventLocked hands an event to every rex.data.terminal.v1 connection:
// at once when the stream is between sequences, otherwise when it next is
// (fanout), within eventDeadline. Called with t.outMu held.
func (t *termBlock) rexEventLocked(build func(nonce uint64) []byte) {
	ground := t.esc.Ground()
	for sub := range t.subs {
		if !sub.rex {
			continue
		}
		ev := build(sub.nonce)
		if ground {
			sub.pushEvent(ev)
			continue
		}
		sub.mu.Lock()
		if len(sub.waiting) == 0 {
			sub.waitingSince = time.Now()
		}
		sub.waiting = append(sub.waiting, ev)
		sub.mu.Unlock()
		t.eventsWaiting = true
		if !t.eventTimer {
			t.eventTimer = true
			time.AfterFunc(eventDeadline, t.expireEvents)
		}
	}
}

// flushEventsLocked delivers the events waiting for the stream to reach
// the point it has now reached. Called with t.outMu held.
func (t *termBlock) flushEventsLocked() {
	t.eventsWaiting = false
	for sub := range t.subs {
		if !sub.rex {
			continue
		}
		sub.mu.Lock()
		evs := sub.waiting
		sub.waiting = nil
		sub.mu.Unlock()
		for _, ev := range evs {
			sub.pushEvent(ev)
		}
	}
}

// expireEvents closes the connections whose events still wait, so their
// clients reconnect and start again from a snapshot (DATA-TERM-005).
func (t *termBlock) expireEvents() {
	t.outMu.Lock()
	defer t.outMu.Unlock()
	t.eventTimer = false
	now := time.Now()
	var next time.Duration
	for sub := range t.subs {
		sub.mu.Lock()
		waiting, since := len(sub.waiting) > 0, sub.waitingSince
		sub.mu.Unlock()
		switch {
		case !waiting:
		case now.Sub(since) >= eventDeadline:
			sub.closeWith(websocket.StatusTryAgainLater, reasonReconnect)
			delete(t.subs, sub)
		default:
			if d := eventDeadline - now.Sub(since); next == 0 || d < next {
				next = d
			}
		}
	}
	if next > 0 {
		t.eventTimer = true
		time.AfterFunc(next, t.expireEvents)
	}
}

// resizeAnnounced resizes the block and tells its rex.data.terminal.v1
// connections, before the program can redraw for the new size
// (DATA-TERM-004). Every resize is announced, a repeated size too.
func (t *termBlock) resizeAnnounced(cols, rows int) {
	owner := t.ownerID()
	cw, ch := t.cellSize()
	t.resizeThen(cols, rows, func() {
		t.outMu.Lock()
		defer t.outMu.Unlock()
		t.rexEventLocked(func(nonce uint64) []byte {
			return rexEvent(nonce, rexResize{"resize", cols, rows, cw, ch, owner})
		})
	})
}

// cellSize is the cell size in pixels last given with a resize, 8×16 until
// one is (TERM-RESIZE-001).
func (t *termBlock) cellSize() (int, int) {
	if w, h := t.cellW.Load(), t.cellH.Load(); w > 0 && h > 0 {
		return int(w), int(h)
	}
	return 8, 16
}

// ownerID is the block's owning client, or nil.
func (t *termBlock) ownerID() *string {
	if t.srv == nil || t.block == nil {
		return nil
	}
	t.srv.mu.Lock()
	defer t.srv.mu.Unlock()
	if t.block.owner == nil {
		return nil
	}
	id := t.block.owner.id
	return &id
}

// rexExitLocked ends the program's part of each rex.data.terminal.v1
// stream: a CAN when the output stopped inside a sequence, so the client's
// parser is back between sequences, then child_exited. The connections stay
// open (DATA-TERM-006). Called with t.outMu held.
func (t *termBlock) rexExitLocked() {
	if !t.esc.Ground() && t.nativeSnapshots() {
		can := []byte{0x18}
		_, _ = t.vt.Write(can)
		for sub := range t.subs {
			if sub.rex {
				sub.pushEvent(can) // a message of its own, as observed
			}
		}
		t.esc.Feed(can)
		t.flushEventsLocked()
	}
	code := t.exitCode()
	t.rexEventLocked(func(nonce uint64) []byte {
		return rexEvent(nonce, rexChildExited{"child_exited", code})
	})
}

// endRexStreams closes every rex.data.terminal.v1 connection to the block
// and refuses new ones (the block is closing), after what each has queued.
func (t *termBlock) endRexStreams(code websocket.StatusCode, reason string) {
	if t == nil {
		return
	}
	t.outMu.Lock()
	defer t.outMu.Unlock()
	t.ended = true
	for sub := range t.subs {
		if sub.rex {
			sub.closeAfter(code, reason)
			delete(t.subs, sub)
		}
	}
}

// dropClient closes client c's rex.data.terminal.v1 connections to the
// block: the client left the session (DATA-TERM-007).
func (t *termBlock) dropClient(c *conn) {
	if t == nil {
		return
	}
	t.outMu.Lock()
	defer t.outMu.Unlock()
	for sub := range t.subs {
		if sub.rex && sub.client == c {
			sub.closeWith(websocket.StatusGoingAway, reasonCanceled)
			delete(t.subs, sub)
		}
	}
}

// dropClientStreams closes c's rex.data.terminal.v1 connections in every
// session it is attached to. Called with s.mu held, before c leaves them.
func (s *Server) dropClientStreams(c *conn) {
	for _, sess := range s.sessions {
		if !sess.clients[c] {
			continue
		}
		for _, b := range sess.allBlocks() {
			if b.remote != nil {
				b.remote.dropStreams(c)
			}
			b.term.dropClient(c)
		}
	}
}

// serveRexTerminal runs rex.data.terminal.v1 after ACCEPT: the snapshot,
// then output and events. What the client sends is read and ignored; input
// and resize go through the control connection (DATA-TERM-004).
func (s *Server) serveRexTerminal(ctx context.Context, ws *websocket.Conn, t *termBlock, snap []byte, sub *subscriber) {
	defer t.unsubscribe(sub)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}()
	if err := ws.Write(ctx, websocket.MessageBinary, snap); err != nil {
		ws.CloseNow()
		return
	}
	var pace pacer
	for {
		if wait := pace.wait(); wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				ws.CloseNow()
				return
			}
		}
		segs, code, reason := sub.takeSegs()
		if len(segs) > 0 {
			n := 0
			for _, seg := range segs {
				n += len(seg.data)
			}
			pace.sent(n)
		}
		for _, seg := range segs {
			data := seg.data
			if seg.event {
				if err := ws.Write(ctx, websocket.MessageBinary, data); err != nil {
					ws.CloseNow()
					return
				}
				continue
			}
			for len(data) > 0 {
				n := min(len(data), maxOutputFrame)
				if err := ws.Write(ctx, websocket.MessageBinary, data[:n]); err != nil {
					ws.CloseNow()
					return
				}
				data = data[n:]
			}
		}
		if code != 0 {
			ws.Close(code, reason)
			return
		}
		select {
		case <-sub.wake:
		case <-ctx.Done():
			ws.CloseNow()
			return
		}
	}
}
