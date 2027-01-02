// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/mesh"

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
	bigBatch         = 4 << 10 // a batch this large holds the next back for outputInterval
	smallBurst       = 16      // small batches sent at once within one outputInterval
)

// pacer decides when a data connection's next batch of output may go
// (DATA-TERM-003). After a large batch the next waits outputInterval, so
// heavy output goes in few large batches. Small ones, such as the echo of a
// key, go at once, until an interval has seen smallBurst of them or
// bigBatch bytes in all; then the rest of that interval is waited out.
type pacer struct {
	hold        time.Time // no batch before this
	windowStart time.Time
	small       int // small batches sent since windowStart
	bytes       int // and their bytes
}

func (p *pacer) wait() time.Duration {
	if d := time.Until(p.hold); d > 0 {
		return d
	}
	return 0
}

// sent records a batch of n bytes.
func (p *pacer) sent(n int) {
	now := time.Now()
	if n >= bigBatch {
		p.hold, p.windowStart, p.small = now.Add(outputInterval), now, 0
		return
	}
	if now.Sub(p.windowStart) >= outputInterval {
		p.windowStart, p.small, p.bytes = now, 0, 0
	}
	p.small++
	p.bytes += n
	if p.small >= smallBurst || p.bytes >= bigBatch {
		p.hold = p.windowStart.Add(outputInterval)
	}
}

var reDataName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ticket is a one-time data connection grant (DATA-TICKET-001/002).
type ticket struct {
	guest       *mesh.Guest
	value       string
	nonce       uint64
	report      bool
	remote      *remoteTransfer
	direct      *guestRoute
	uid         int
	sessionID   string
	blockID     string
	dataRef     string
	subprotocol string
	expires     time.Time
	client      *conn   // the control connection that asked for it
	xfer        *fsXfer // a transfer of an fs block (fs.go)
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
	if absentSession(req.SessionID) == "" {
		s.mu.Lock()
		_, perr := s.session("")
		s.mu.Unlock()
		return nil, perr // TREE-ID-002: no session_id names the zero session
	}
	if req.DataRefID == "" {
		return nil, proto.Errorf("bad_request", "invalid data reference: reference is empty") // TREE-M-REQUIRED-001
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
	if req.BlockID == "" {
		return nil, proto.Errorf("not_found", "block not found: block:00000000-0000-0000-0000-000000000000")
	}
	b, _ := findAnyBlock(sess, req.BlockID)
	if x := s.items[req.DataRefID]; x != nil && b != nil && x.uid == c.principal.UID && x.sid == sess.ID && x.bid == b.ID && time.Now().Before(x.until) {
		delete(s.items, req.DataRefID)
		if x.remote != nil && b.remote != nil {
			if route := b.remote.guestFor(c); route != nil {
				return b.remote.directTicket(c, sess, b, route, req.DataRefID, proto.DataBytes, x.remote), nil
			}
		}
		tk := s.newTicket(c, sess, b.ID, req.DataRefID, proto.DataBytes)
		if x.remote != nil {
			tk.remote = x.remote
		} else {
			tk.xfer = &fsXfer{item: x}
		}
		return tk.response(nil), nil
	}
	if b != nil && b.audio != nil {
		if c != b.owner {
			return nil, proto.Errorf("refused", "only the audio block owner can stream")
		}
		if req.DataRefID != proto.DataRefAudio || req.Subprotocol != "" && req.Subprotocol != b.audio.protocol() {
			return nil, proto.Errorf("bad_request", "expected audio stream")
		}
		return s.newTicket(c, sess, b.ID, req.DataRefID, req.Subprotocol).response(nil), nil
	}
	if b != nil && b.remote != nil {
		if req.DataRefID != proto.DataRefTerminal && b.owner != c {
			return nil, proto.Errorf("refused", "own the remote block to open data streams")
		}
		if route := b.remote.guestFor(c); route != nil {
			return b.remote.directTicket(c, sess, b, route, req.DataRefID, req.Subprotocol, nil), nil
		}
		// A terminal relay must preserve the far stream's in-band
		// nonce, which isn't known until the data connection opens.
		tk := s.newTicket(c, sess, b.ID, req.DataRefID, req.Subprotocol)
		tk.report = false
		return tk.response(nil), nil
	}
	if b != nil && b.tun != nil {
		// What the ref and the caller may do is judged when the stream
		// opens (FWD-DATA-001).
		return s.newTicket(c, sess, req.BlockID, req.DataRefID, req.Subprotocol).response(nil), nil
	}
	if b != nil && (b.ob != nil || b.term != nil && !b.hasTerminalUI()) {
		return nil, proto.Errorf("not_found", "block data provider not found: %s", req.BlockID) // ONBOARD-BLOCK-002
	}
	if b == nil || b.term == nil {
		return nil, proto.Errorf("not_found", "block %s not found in session %s", req.BlockID, sess.ID)
	}
	// The reference's format is checked once the block is known.
	if !reDataName.MatchString(req.DataRefID) {
		return nil, proto.Errorf("bad_request", "invalid data_ref_id %q", req.DataRefID)
	}
	return s.newTicket(c, sess, req.BlockID, req.DataRefID, req.Subprotocol).response(nil), nil
}

// stillAttached reports whether the client that asked for tk is still
// attached to the ticket's session. A client that leaves after this check
// closes the stream itself (dropClientStreams, session.detach).
func (s *Server) stillAttached(tk *ticket) bool {
	if tk.client == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, _ := s.session(tk.sessionID)
	return s.conns[tk.client] && sess != nil && sess.clients[tk.client]
}

func (s *Server) pruneTickets(now time.Time) {
	if s.tickets == nil {
		s.tickets = map[string]*ticket{}
	}
	for k, t := range s.tickets {
		if now.After(t.expires) {
			delete(s.tickets, k)
		}
	}
}

// newTicket grants c one data connection to a block of sess and returns
// the ticket (DATA-TICKET-001/002). Called with s.mu held.
func (s *Server) newTicket(c *conn, sess *Session, blockID, dataRef, subprotocol string) *ticket {
	raw := make([]byte, proto.TicketBytes)
	_, _ = rand.Read(raw)
	now := time.Now()
	s.pruneTickets(now)
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	tk := &ticket{
		value: base64.RawURLEncoding.EncodeToString(raw), nonce: binary.LittleEndian.Uint64(nonce[:]) | 1, report: c.revision > 31,
		uid: c.principal.UID, sessionID: sess.ID, blockID: blockID,
		dataRef: dataRef, subprotocol: subprotocol, expires: now.Add(ticketLifetime),
		client: c,
	}
	s.tickets[string(raw)] = tk
	return tk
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
		Subprotocols:       []string{proto.DataTerminalNemo, proto.DataTerminalRex, proto.DataBytes, proto.MicrophonePCM, proto.SpeakerPCM},
		InsecureSkipVerify: true, // accessGate checks mesh origins before the upgrade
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
	allowed := tk != nil && time.Now().Before(tk.expires) && principal.UID == tk.uid
	if tk != nil {
		if sess, perr := s.session(tk.sessionID); perr == nil {
			b, _ = findAnyBlock(sess, tk.blockID)
			if peer, ok := nc.(*mesh.Connection); ok && principal.Kind == "guest" {
				allowed = b != nil && tk.guest != nil && tk.client != nil && tk.guest.Issuer == tk.client.id && time.Now().Before(tk.expires) && sess.clients[tk.client] && s.guestIssuerLocked(tk.client) && s.guestPolicy() == nil && peer.BindGuest(tk.guest)
			}
		}
	}
	s.mu.Unlock()
	sp := ws.Subprotocol()
	if !allowed {
		reject(proto.RejectTicket, websocket.StatusPolicyViolation)
		return
	}
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)
	switch {
	case b != nil && b.audio != nil:
		s.serveAudio(ctx, ws, b, tk, sp)
		return
	case b != nil && b.remote != nil:
		if sp == "" || tk.subprotocol != "" && sp != tk.subprotocol {
			reject(proto.RejectSubprotocol, websocket.StatusPolicyViolation)
			return
		}
		b.remote.serve(ctx, ws, tk, sp)
		return
	case tk.xfer != nil:
		if sp != proto.DataBytes {
			reject(proto.RejectSubprotocol, websocket.StatusPolicyViolation)
			return
		}
		if b == nil || b.fs == nil && tk.xfer.item == nil {
			ws.Close(websocket.StatusPolicyViolation, "no such data source")
			return
		}
		s.serveBytes(ctx, ws, tk)
		return
	case b != nil && b.tun != nil && (b.term == nil || tk.dataRef != proto.DataRefTerminal):
		if tk.writeAccept(ctx, ws) {
			s.serveTunnel(ctx, ws, b.tun, tk, sp)
		}
		return
	case tk.subprotocol != "" && tk.subprotocol != sp,
		sp != proto.DataTerminalNemo && sp != proto.DataTerminalRex,
		// rex.data.terminal.v1 needs the native snapshot, which only the
		// libghostty-vt engine writes (DATA-TERM-001, DEV-005).
		sp == proto.DataTerminalRex && b != nil && b.term != nil && !b.term.nativeSnapshots():
		reject(proto.RejectSubprotocol, websocket.StatusPolicyViolation)
		return
	}
	if b == nil || !b.hasTerminalUI() || tk.dataRef != proto.DataRefTerminal {
		ws.Close(websocket.StatusPolicyViolation, "no such data source")
		return
	}
	if b.term.ui != nil {
		b.term.ui.start()
	}
	acc := tk.accept()
	var (
		snap []byte
		sub  *subscriber
	)
	if sp == proto.DataTerminalRex {
		// Registered before ACCEPT, so that a second connection of the
		// same client is refused (DATA-HS-003).
		var err error
		snap, sub, err = b.term.subscribeRex(tk.client, acc.Nonce)
		switch {
		case errors.Is(err, errStreamBusy):
			reject(proto.RejectBusy, websocket.StatusPolicyViolation)
			return
		case errors.Is(err, errBlockEnded):
			// The block closed after the ticket was looked up.
			if ws.Write(ctx, websocket.MessageBinary, acc.Marshal()) == nil {
				ws.Close(closeBlockClosed, reasonBlockClosed)
			}
			ws.CloseNow()
			return
		case err != nil:
			// No snapshot, for example inside a sequence longer than the
			// engine keeps: accepted, then closed (DATA-TERM-007).
			if ws.Write(ctx, websocket.MessageBinary, acc.Marshal()) == nil {
				ws.Close(websocket.StatusInternalError, reasonFailed)
			}
			ws.CloseNow()
			return
		}
	}
	if sub != nil && !s.stillAttached(tk) {
		// The ticket's client left the session before the subscriber was
		// registered, so leaving did not close it (DATA-TERM-007).
		b.term.unsubscribe(sub)
		if ws.Write(ctx, websocket.MessageBinary, acc.Marshal()) == nil {
			ws.Close(websocket.StatusGoingAway, reasonCanceled)
		}
		ws.CloseNow()
		return
	}
	if err := ws.Write(ctx, websocket.MessageBinary, acc.Marshal()); err != nil {
		if sub != nil {
			b.term.unsubscribe(sub)
		}
		ws.CloseNow()
		return
	}
	if sub != nil {
		s.serveRexTerminal(ctx, ws, b.term, snap, sub)
		return
	}
	s.serveTerminalData(ctx, ws, b, tk.client)
}

// serveTerminalData runs nemo.data.terminal.v1 (DATA-TERM-002/003).
func (s *Server) serveTerminalData(ctx context.Context, ws *websocket.Conn, blk *Block, client *conn) {
	t := blk.term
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
				// The ticket's client asks for the size (ATTACH-SIZE-001).
				if c, r, _, err := proto.ParseSize(b); err == nil {
					s.requestSize(client, blk, desiredSize{cols: c, rows: r})
				}
			}
		}
	}()
	if err := ws.Write(ctx, websocket.MessageBinary, proto.SizeFrame(proto.FrameSnapshot, cols, rows, snap)); err != nil {
		ws.CloseNow()
		return
	}
	var pace pacer
	for {
		// Each batch holds everything queued since the last one, in frames
		// of at most maxOutputFrame bytes; the pacer spaces large batches
		// (DATA-TERM-003).
		if wait := pace.wait(); wait > 0 {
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
			pace.sent(len(data))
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

	// A rex.data.terminal.v1 connection (data_rex.go) queues segments, so
	// that each in-band event goes out as a message of its own, and ends
	// with a close code of its own.
	rex          bool
	client       *conn
	nonce        uint64
	segs         []segment
	queued       int      // bytes in segs
	waiting      [][]byte // events waiting for the stream to leave a sequence
	waitingSince time.Time
	closeCode    websocket.StatusCode
	closeReason  string
}

// segment is output bytes, or one in-band event.
type segment struct {
	data  []byte
	event bool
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
	if sub.rex {
		if sub.queued+len(p) > maxPendingOutput {
			// The client starts again from a snapshot (DATA-TERM-003).
			sub.closeLocked(websocket.StatusTryAgainLater, reasonReconnect)
			return false
		}
		if n := len(sub.segs); n > 0 && !sub.segs[n-1].event {
			sub.segs[n-1].data = append(sub.segs[n-1].data, p...)
		} else {
			sub.segs = append(sub.segs, segment{data: append([]byte(nil), p...)})
		}
		sub.queued += len(p)
		sub.signal()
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

// pushEvent queues an in-band event of rex.data.terminal.v1.
func (sub *subscriber) pushEvent(ev []byte) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed {
		return
	}
	sub.segs = append(sub.segs, segment{data: ev, event: true})
	sub.queued += len(ev)
	sub.signal()
}

// closeWith ends a rex.data.terminal.v1 connection with code and reason,
// dropping what it has not sent.
func (sub *subscriber) closeWith(code websocket.StatusCode, reason string) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	sub.closeLocked(code, reason)
}

// closeAfter ends a rex.data.terminal.v1 connection with code and reason
// once what it has queued is sent: the program's last output and its
// child_exited come before a block's close. Events still waiting for the
// output to leave a sequence are dropped; the output never will.
func (sub *subscriber) closeAfter(code websocket.StatusCode, reason string) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed {
		return
	}
	sub.closed, sub.closeCode, sub.closeReason = true, code, reason
	sub.waiting = nil
	sub.signal()
}

func (sub *subscriber) closeLocked(code websocket.StatusCode, reason string) {
	if sub.closed {
		return
	}
	sub.closed, sub.closeCode, sub.closeReason = true, code, reason
	sub.segs, sub.queued, sub.waiting = nil, 0, nil
	sub.signal()
}

// takeSegs returns what a rex.data.terminal.v1 connection has queued, and
// its close code once it is to be closed.
func (sub *subscriber) takeSegs() ([]segment, websocket.StatusCode, string) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	segs := sub.segs
	sub.segs, sub.queued = nil, 0
	if sub.closed {
		code := sub.closeCode
		if code == 0 {
			code = websocket.StatusGoingAway
		}
		return segs, code, sub.closeReason
	}
	return segs, 0, ""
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
// blocks: a subscriber too far behind is dropped (DATA-TERM-003). For
// engines that serve rex.data.terminal.v1 it also follows where the stream
// is between sequences, and hands waiting in-band events over at the first
// such point (DATA-TERM-005).
func (t *termBlock) fanout(p []byte) {
	if t.nativeSnapshots() {
		if t.eventsWaiting {
			if k := t.esc.GroundAfter(p); k > 0 {
				t.fanoutBytes(p[:k])
				t.esc.Feed(p[:k])
				t.flushEventsLocked()
				p = p[k:]
			}
		}
		t.esc.Feed(p)
	}
	t.fanoutBytes(p)
}

func (t *termBlock) fanoutBytes(p []byte) {
	if len(t.subs) == 0 || len(p) == 0 {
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
	// rex.data.terminal.v1 connections stay open after the program's end
	// (DATA-TERM-006); nemo.data.terminal.v1 ones end with EXIT.
	for sub := range t.subs {
		if !sub.rex {
			sub.close()
			delete(t.subs, sub)
		}
	}
	t.rexExitLocked()
}

func (t *termBlock) exitInfo() *ExitInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastExit
}
