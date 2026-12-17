// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// Data stream limits (spec/protocols/data-stream.md).
const (
	ticketLifetime   = 60 * time.Second
	dataHelloTimeout = 10 * time.Second
	maxPendingOutput = 8 << 20   // DATA-TERM-003
	maxOutputFrame   = 256 << 10 // the largest OUTPUT frame sent
	outputInterval   = 2 * time.Millisecond
)

var reDataName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ticket is a one-time data connection grant (DATA-TICKET-001/002).
type ticket struct {
	uid         int
	sessionID   string
	blockID     string
	dataRef     string
	subprotocol string
	expires     time.Time
}

func (s *Server) mDataConnect(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID   string `json:"session_id"`
		BlockID     string `json:"block_id"`
		DataRefID   string `json:"data_ref_id"`
		Subprotocol string `json:"subprotocol"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if !reDataName.MatchString(req.DataRefID) {
		return nil, proto.Errorf("bad_request", "invalid data_ref_id %q", req.DataRefID)
	}
	if req.Subprotocol != "" && !reDataName.MatchString(req.Subprotocol) {
		return nil, proto.Errorf("bad_request", "invalid subprotocol %q", req.Subprotocol)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	if !sess.clients[c] {
		return nil, proto.Errorf("conflict", "attach to session %s first", sess.ID)
	}
	if b, _ := findAnyBlock(sess, req.BlockID); b == nil || b.term == nil {
		return nil, proto.Errorf("not_found", "block %s not found in session %s", req.BlockID, sess.ID)
	}
	raw := make([]byte, proto.TicketBytes)
	_, _ = rand.Read(raw)
	if s.tickets == nil {
		s.tickets = map[string]*ticket{}
	}
	now := time.Now()
	for k, t := range s.tickets {
		if now.After(t.expires) {
			delete(s.tickets, k)
		}
	}
	s.tickets[string(raw)] = &ticket{
		uid: c.principal.UID, sessionID: sess.ID, blockID: req.BlockID,
		dataRef: req.DataRefID, subprotocol: req.Subprotocol, expires: now.Add(ticketLifetime),
	}
	return o("ticket", base64.RawURLEncoding.EncodeToString(raw), "expires_in_ms", ticketLifetime.Milliseconds()), nil
}

// handleData serves /api/data (DATA-HS-001..003).
func (s *Server) handleData(w http.ResponseWriter, r *http.Request) {
	nc, _ := r.Context().Value(peerKey{}).(net.Conn)
	principal, err := peerPrincipal(nc)
	if err != nil {
		http.Error(w, "unidentified peer", http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{proto.DataTerminalNemo, proto.DataTerminalRex},
		InsecureSkipVerify: true, // local socket (PROTO-WS-002)
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(proto.MaxMessageBytes)
	ctx := r.Context()
	hctx, cancel := context.WithTimeout(ctx, dataHelloTimeout)
	typ, hello, err := ws.Read(hctx)
	cancel()
	if err != nil {
		ws.CloseNow()
		return
	}
	reject := func(reason byte, code websocket.StatusCode) {
		_ = ws.Write(ctx, websocket.MessageBinary, []byte{proto.DataReject, reason})
		ws.Close(code, "data handshake rejected")
	}
	if typ != websocket.MessageBinary || len(hello) < 1+proto.TicketBytes || hello[0] != proto.DataHello {
		reject(proto.RejectMalformed, websocket.StatusProtocolError)
		return
	}
	key := string(hello[1 : 1+proto.TicketBytes])
	s.mu.Lock()
	tk := s.tickets[key]
	delete(s.tickets, key) // used up, whatever happens next
	var b *Block
	if tk != nil {
		if sess, perr := s.session(tk.sessionID); perr == nil {
			b, _ = findAnyBlock(sess, tk.blockID)
		}
	}
	s.mu.Unlock()
	switch {
	case tk == nil || time.Now().After(tk.expires) || tk.uid != principal.UID:
		reject(proto.RejectTicket, websocket.StatusPolicyViolation)
		return
	case tk.subprotocol != "" && tk.subprotocol != ws.Subprotocol(),
		ws.Subprotocol() != proto.DataTerminalNemo: // DATA-TERM-001, DEV-005
		reject(proto.RejectSubprotocol, websocket.StatusPolicyViolation)
		return
	}
	if b == nil || b.term == nil || tk.dataRef != proto.DataRefTerminal {
		ws.Close(websocket.StatusPolicyViolation, "no such data source")
		return
	}
	var acc proto.Accept
	_, _ = rand.Read(acc.ChannelID[:])
	acc.Lifetime = uint32(ticketLifetime.Milliseconds())
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	acc.Nonce = binary.LittleEndian.Uint64(nonce[:]) | 1
	if err := ws.Write(ctx, websocket.MessageBinary, acc.Marshal()); err != nil {
		ws.CloseNow()
		return
	}
	s.serveTerminalData(ctx, ws, b.term)
}

// serveTerminalData runs nemo.data.terminal.v1 (DATA-TERM-002/003).
func (s *Server) serveTerminalData(ctx context.Context, ws *websocket.Conn, t *termBlock) {
	snap, cols, rows, sub := t.subscribe()
	defer t.unsubscribe(sub)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Client frames: input and resize.
	go func() {
		defer cancel()
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil || typ != websocket.MessageBinary || len(b) == 0 {
				return
			}
			switch b[0] {
			case proto.FrameInput:
				if len(b) > 1 {
					// No timeout here: backpressure instead (TERM-WRITE-002).
					if _, err := t.writeCtx(ctx, append([]byte(nil), b[1:]...)); err != nil {
						return
					}
				}
			case proto.FrameResize:
				if c, r, _, err := proto.ParseSize(b); err == nil {
					t.resize(c, r)
				}
			}
		}
	}()
	if err := ws.Write(ctx, websocket.MessageBinary, proto.SizeFrame(proto.FrameSnapshot, cols, rows, snap)); err != nil {
		ws.CloseNow()
		return
	}
	var lastWrite time.Time
	for {
		// While output streams, frames go out at most every outputInterval,
		// each with everything queued since the last one, in frames of at
		// most maxOutputFrame bytes (DATA-TERM-003). Output after a quiet
		// spell, such as the echo of a key, goes out at once.
		if wait := outputInterval - time.Since(lastWrite); wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				ws.CloseNow()
				return
			}
		}
		data, closed, overflow := sub.take()
		if overflow {
			ws.Close(websocket.StatusPolicyViolation, "client too slow")
			return
		}
		if len(data) > 0 {
			lastWrite = time.Now()
		}
		for len(data) > 0 {
			n := min(len(data), maxOutputFrame)
			if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{proto.FrameOutput}, data[:n]...)); err != nil {
				ws.CloseNow()
				return
			}
			data = data[n:]
		}
		if closed {
			code := int32(-1)
			if info := t.exitInfo(); info != nil {
				code = int32(info.ExitCode)
			}
			frame := []byte{proto.FrameExit, 0, 0, 0, 0}
			binary.LittleEndian.PutUint32(frame[1:], uint32(code))
			_ = ws.Write(ctx, websocket.MessageBinary, frame)
			ws.Close(websocket.StatusNormalClosure, "")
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

// subscriber receives a block's output after its snapshot.
// subscriber is one data connection's queue of output not yet sent. It
// queues bytes, not reads: some kernels hand output over in reads of a few
// dozen bytes, and the limit is on the bytes (DATA-TERM-003).
type subscriber struct {
	mu       sync.Mutex
	buf      []byte
	closed   bool
	overflow bool
	wake     chan struct{} // capacity 1: the writer has something to do
}

func newSubscriber() *subscriber { return &subscriber{wake: make(chan struct{}, 1)} }

func (sub *subscriber) signal() {
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

// push queues p. It reports false, and marks the connection to be closed
// for being too slow, when the queue would pass maxPendingOutput.
func (sub *subscriber) push(p []byte) bool {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed {
		return true
	}
	if len(sub.buf)+len(p) > maxPendingOutput {
		sub.overflow, sub.closed, sub.buf = true, true, nil
		sub.signal()
		return false
	}
	sub.buf = append(sub.buf, p...)
	sub.signal()
	return true
}

// close ends the queue after what it holds (the program's last output).
func (sub *subscriber) close() {
	sub.mu.Lock()
	sub.closed = true
	sub.mu.Unlock()
	sub.signal()
}

// take returns what is queued and empties the queue.
func (sub *subscriber) take() (data []byte, closed, overflow bool) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	data, sub.buf = sub.buf, nil
	return data, sub.closed, sub.overflow
}

// subscribe takes a snapshot and registers for the output that follows it,
// atomically with the read loop, so no byte is lost or repeated.
func (t *termBlock) subscribe() ([]byte, int, int, *subscriber) {
	sub := newSubscriber()
	t.outMu.Lock()
	defer t.outMu.Unlock()
	snap := t.vt.Snapshot()
	cols, rows := t.vt.Size()
	if t.outDone {
		sub.close()
	} else {
		if t.subs == nil {
			t.subs = map[*subscriber]bool{}
		}
		t.subs[sub] = true
	}
	return snap, cols, rows, sub
}

func (t *termBlock) unsubscribe(sub *subscriber) {
	t.outMu.Lock()
	delete(t.subs, sub)
	t.outMu.Unlock()
	sub.close()
}

// fanout passes output to subscribers. Called with t.outMu held; never
// blocks: a subscriber too far behind is dropped (DATA-TERM-003).
func (t *termBlock) fanout(p []byte) {
	if len(t.subs) == 0 {
		return
	}
	for sub := range t.subs {
		if !sub.push(p) {
			delete(t.subs, sub)
		}
	}
}

// endOutput closes every subscriber after the program's last output, so
// they send EXIT (ATTACH-EXIT-001).
func (t *termBlock) endOutput() {
	t.outMu.Lock()
	defer t.outMu.Unlock()
	t.outDone = true
	for sub := range t.subs {
		sub.close()
	}
	t.subs = nil
}

func (t *termBlock) exitInfo() *ExitInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastExit
}
