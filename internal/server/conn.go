// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// maxQueuedBytes bounds the outbound queue; a client that falls this far behind is
// disconnected instead of growing server memory without limit.
const maxQueuedBytes = 64 << 20

// conn is one client. Its identity (ID, principal, attachments, blocks)
// outlives its control connection: a client whose connection drops is kept
// as lost for a while (SRV-CLIENT-004), and a later connection that shows
// its reconnect token takes it back with a new transport (SRV-CLIENT-005).
type conn struct {
	revision  int // negotiated at hello, replaced under srv.mu on takeover
	srv       *Server
	id        string // client ID
	principal Principal
	info      proto.ClientInfo // under srv.mu once registered
	connected time.Time
	watch     string // session.attach_all scope: "", "session" or "all" (under srv.mu)
	scripts   bool   // it installed client scripts (under srv.mu)
	// declared is the action list of the client's last client.keymap that
	// sent one, nil when none did, and declaredArgs each action's argument
	// schema (CFG-PERFORM-001). performQ holds the client.perform calls
	// for it, the one it was asked first (under srv.mu).
	blockKeys    *ownerKeys // guarded by s.mu
	declared     []nlua.KeymapAction
	declaredArgs map[string]any
	performQ     []*performCall
	prompts      map[string]*clientQuestion
	callSeq      int       // the last call ID given to this client: each client counts its own
	lostAt       time.Time // when its connection dropped without closing; zero while connected (under srv.mu)
	lostGen      int       // counts losses, so that a stale expiry timer does nothing (under srv.mu)
	token        string    // the reconnect token of the last welcome; "" once used (under srv.mu)
	// handoff is set by a connection taking this client over while its
	// current transport still runs; that transport's serve closes it once
	// it no longer touches the transport (under srv.mu).
	handoff chan struct{}
	// ending is set while serve winds a transport down (loss or close), so
	// a connection taking the client over waits for the outcome (under srv.mu).
	ending chan struct{}

	// mu guards the transport: ws, the outbound queue and seq. It is a leaf
	// lock: it may be taken while Server.mu is held, never the other way
	// round.
	mu          sync.Mutex
	cond        *sync.Cond
	ws          *websocket.Conn
	queuedBytes int // bytes not yet written, including writeLoop's batch
	pending     int // messages not yet written, including writeLoop's batch
	queue       [][]byte
	writing     bool // a write is under way, by writeLoop or the request loop
	seq         int64
	closed      bool
}

func (s *Server) handleControl(w http.ResponseWriter, r *http.Request) {
	nc, _ := r.Context().Value(peerKey{}).(net.Conn)
	principal, err := peerPrincipal(nc)
	if err != nil {
		http.Error(w, "unidentified peer", http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{proto.Subprotocol},
		CompressionMode:    websocket.CompressionNoContextTakeover,
		InsecureSkipVerify: true, // local socket: no browser origin to check (PROTO-WS-002)
	})
	if err != nil {
		return
	}
	if ws.Subprotocol() != proto.Subprotocol {
		ws.Close(websocket.StatusPolicyViolation, "unsupported subprotocol")
		return
	}
	ws.SetReadLimit(proto.MaxMessageBytes)
	s.handshake(r.Context(), ws, principal)
}

// handshake reads the hello, answers it and serves the connection
// (PROTO-HELLO-001/002). A hello with the reconnect token of a client the
// server still holds takes that client over (SRV-CLIENT-005).
func (s *Server) handshake(ctx context.Context, ws *websocket.Conn, principal Principal) {
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, data, err := ws.Read(hctx)
	cancel()
	if err != nil {
		ws.CloseNow()
		return
	}
	var hello proto.Hello
	if json.Unmarshal(data, &hello) != nil || hello.Type != "hello" {
		ws.Close(websocket.StatusPolicyViolation, "expected hello")
		return
	}
	info := repairHelloInfo(hello.Client) // SRV-CLIENT-003
	// The connection uses the lower of the two revisions; 0 is accepted
	// and left out of the welcome (PROTO-HELLO-003, observed).
	rev := min(max(hello.APIRevision, 0), proto.APIRevision)
	token := proto.NewToken()
	welcome := func(id string, resumed bool) []byte {
		b, _ := json.Marshal(proto.Welcome{
			Type: "welcome", Protocol: proto.Subprotocol,
			Limits:            proto.Limits{MaxMessageBytes: proto.MaxMessageBytes},
			Client:            proto.WelcomeClient{ID: id, ReconnectToken: token, Resumed: resumed},
			Features:          []string{"device_policy"},
			APIRevision:       rev,
			APIServerRevision: proto.APIRevision,
		})
		return b
	}

	if c, handled := s.takeOver(hello.Token(), principal, ws, info, token, rev); handled {
		if c == nil {
			ws.Close(websocket.StatusGoingAway, "server stopping")
			return
		}
		// The welcome goes out before anything the new transport queued.
		// A transport that fails here is a drop like any other: serve
		// finds it broken and the client is lost again.
		_ = ws.Write(ctx, websocket.MessageText, welcome(c.id, true))
		c.serve(ctx, ws)
		return
	}

	c := &conn{revision: rev, srv: s, id: proto.NewID("client"), principal: principal, connected: time.Now(), info: info, token: token, ws: ws}
	c.cond = sync.NewCond(&c.mu)
	// The client joins before its welcome goes out, so an event sent once
	// it holds the welcome reaches it: events queue until serve runs.
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		ws.Close(websocket.StatusGoingAway, "server stopping")
		return
	}
	s.conns[c] = true
	s.mu.Unlock()
	if err := ws.Write(ctx, websocket.MessageText, welcome(c.id, false)); err != nil {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		ws.CloseNow()
		return
	}
	s.mu.Lock()
	s.announceClient(c, true)
	s.mu.Unlock()
	c.serve(ctx, ws)
}

// takeOver gives the client holding token to a new connection with ws,
// whose hello said info, and issues it newToken (SRV-CLIENT-005). It
// reports false, changing nothing, when no client holds token, and a nil
// client when the server stopped meanwhile. A connected
// client's old transport is cut first, without a close frame; a lost one
// comes back, telling its sessions and getting back the blocks it lost.
func (s *Server) takeOver(token string, principal Principal, ws *websocket.Conn, info proto.ClientInfo, newToken string, rev int) (*conn, bool) {
	if token == "" {
		return nil, false
	}
	for {
		s.mu.Lock()
		var c *conn
		for cl := range s.conns {
			// Only the same user may take a client back (SRV-CLIENT-005),
			// as data.connect tickets require.
			if cl.token != "" && cl.principal.UID == principal.UID && subtle.ConstantTimeCompare([]byte(cl.token), []byte(token)) == 1 {
				c = cl
				break
			}
		}
		if s.stopping || c == nil {
			s.mu.Unlock()
			return nil, false
		}
		if ch := c.ending; ch != nil {
			// Its transport is winding down: see whether it ends lost
			// or gone, then look again.
			s.mu.Unlock()
			<-ch
			continue
		}
		c.token = newToken // the old token is spent
		if c.lostAt.IsZero() && c.handoff == nil {
			ch := make(chan struct{})
			c.handoff = ch
			s.mu.Unlock()
			c.closeNow()
			<-ch
			s.mu.Lock()
			if s.stopping {
				s.mu.Unlock()
				return nil, true
			}
		}
		// What the takeover announces is not sent on the new transport:
		// it is installed afterwards.
		if !c.lostAt.IsZero() {
			s.restoreClient(c)
		}
		if c.info != info {
			c.info = info
			s.watchers(o("type", "client_changed", "payload", o("client", s.clientObj(c))), true, map[*conn]bool{c: true})
		}
		c.revision = rev
		c.install(ws)
		s.mu.Unlock()
		return c, true
	}
}

// install gives c a fresh transport. Called with srv.mu held, when no
// other transport of c runs.
func (c *conn) install(ws *websocket.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cond == nil {
		c.cond = sync.NewCond(&c.mu)
	}
	c.ws, c.queue, c.queuedBytes, c.pending, c.seq, c.closed, c.writing = ws, nil, 0, 0, 0, false, false
}

// serve runs the transport ws of c until it ends, then settles what the
// end means for the client: lost, gone, or handed over to a newer
// connection.
func (c *conn) serve(ctx context.Context, ws *websocket.Conn) {
	writerDone := make(chan struct{})
	go c.writeLoop(ws, writerDone)
	dropped := c.readLoop(ctx, ws)
	stopWriter := func() {
		c.mu.Lock()
		c.closed = true
		c.cond.Broadcast()
		c.mu.Unlock()
		<-writerDone
	}

	s := c.srv
	s.mu.Lock()
	if ch := c.handoff; ch != nil {
		// A newer connection took the client over (SRV-CLIENT-005).
		c.handoff = nil
		s.mu.Unlock()
		stopWriter()
		ws.CloseNow()
		close(ch)
		return
	}
	ending := make(chan struct{})
	c.ending = ending
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		c.ending = nil
		s.mu.Unlock()
		close(ending)
	}()

	if dropped && s.loseClient(c) {
		// The client stays listed as lost for a while (SRV-CLIENT-004).
		stopWriter()
		ws.CloseNow()
		return
	}
	s.detach(c)
	stopWriter()
	ws.Close(websocket.StatusNormalClosure, "")
	s.maybeExitEmpty()
}

// readLoop handles requests one at a time, in order (SRV-DISPATCH-002). It
// reports whether the connection dropped without the peer closing it: no
// close frame came, and the server did not close it either.
func (c *conn) readLoop(ctx context.Context, ws *websocket.Conn) (dropped bool) {
	var luaLine chan func() // client.key and client.action, in order
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			c.srv.log.Debug("control connection ended", "client_id", c.id, "err", err)
			if websocket.CloseStatus(err) != -1 || ctx.Err() != nil {
				return false
			}
			c.mu.Lock()
			byServer := c.closed
			c.mu.Unlock()
			return !byServer
		}
		if typ != websocket.MessageText {
			ws.Close(websocket.StatusUnsupportedData, "binary messages are not used") // PROTO-WS-004
			return false
		}
		var m proto.Message
		if err := json.Unmarshal(data, &m); err != nil || m.Type != "request" {
			continue
		}
		// SRV-HS-002: the watermark is the last event sent before the request.
		c.mu.Lock()
		watermark := c.seq
		c.mu.Unlock()
		if m.Method == "client.key" || m.Method == "client.action" {
			// Lua may run for these, and a client.perform it makes waits
			// for an answer that can come from this very connection: they
			// run in order on a line of their own, and the next requests
			// go on meanwhile (CFG-PERFORM-002).
			// The line belongs to this transport: a client that resumes
			// gets a new one with its new read loop (SRV-CLIENT-005). A
			// client with more than its buffer of these in flight waits
			// here, like any client that sends faster than it is served.
			if luaLine == nil {
				luaLine = make(chan func(), 64)
				go func(line chan func()) {
					for job := range line {
						job()
					}
				}(luaLine)
				defer close(luaLine)
			}
			m := m
			luaLine <- func() {
				payload, perr := c.srv.dispatch(c, m.Method, m.Payload)
				c.mu.Lock()
				watermark := c.seq
				c.mu.Unlock()
				c.respond(m.ID, watermark, payload, perr, m.ForwardedFor != "")
			}
			continue
		}
		payload, perr := c.srv.dispatch(c, m.Method, m.Payload)
		if f, ok := payload.(deferred); ok && perr == nil {
			// The request answers later, without holding up the next
			// ones (CFG-PERFORM-002).
			go func(id string, forwarded bool) {
				out, perr := f()
				c.mu.Lock()
				watermark := c.seq
				c.mu.Unlock()
				c.respond(id, watermark, out, perr, forwarded)
			}(m.ID, m.ForwardedFor != "")
			continue
		}
		c.respondNow(ws, m.ID, watermark, payload, perr, m.ForwardedFor != "")
	}
}

// respondNow sends a response from the request loop. When nothing waits
// to go out on ws it writes the response itself, sparing writeLoop a
// wakeup per request; otherwise the response joins the queue behind what
// is there, keeping the order (SRV-DISPATCH-002). A direct write is not
// counted against the queue limits: a client that sends requests and never
// reads blocks this loop until the write times out and the connection is
// cut, instead of being dropped as too slow (SRV-DISPATCH-003). Either way
// it is disconnected, and its requests stop being served meanwhile.
func (c *conn) respondNow(ws *websocket.Conn, id string, watermark int64, payload any, perr *proto.Error, forwarded bool) {
	b := encodeResponse(id, watermark, payload, perr, forwarded)
	c.mu.Lock()
	if c.closed || c.writing || len(c.queue) > 0 || c.ws != ws {
		c.enqueueLocked(b)
		c.mu.Unlock()
		return
	}
	c.writing = true
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := ws.Write(ctx, websocket.MessageText, b)
	cancel()
	c.mu.Lock()
	c.writing = false
	if len(c.queue) > 0 {
		c.cond.Broadcast() // writeLoop waited for this write
	}
	c.mu.Unlock()
	if err != nil {
		c.closeNow()
	}
}

// deferred is a handler result whose answer is not ready yet: the request
// loop answers with what the function returns, once it returns, and goes on
// with the next request meanwhile.
type deferred func() (any, *proto.Error)

// respond queues a request's response.
func (c *conn) respond(id string, watermark int64, payload any, perr *proto.Error, forwarded bool) {
	c.enqueue(encodeResponse(id, watermark, payload, perr, forwarded))
}

// encodeResponse makes a response message.
func encodeResponse(id string, watermark int64, payload any, perr *proto.Error, forwarded bool) []byte {
	resp := proto.Message{Type: "response", ID: id, Seq: proto.Int64(watermark)}
	if perr != nil {
		resp.Error = perr
	} else {
		b, err := json.Marshal(payload)
		if err != nil {
			resp.Error = proto.Errorf("internal", "encoding response: %v", err)
		} else {
			resp.Payload = b
			// forwarded_for only requests metadata for grants from our own
			// handlers. Never use its value to identify or authorize the caller.
			if out, ok := payload.(ticketResponse); ok && forwarded {
				resp.IssuedTickets = out.grants
			}
		}
	}
	b, _ := json.Marshal(resp)
	if len(b) > proto.MaxMessageBytes {
		// A reply that does not fit in a message fails instead
		// (TERM-FORMAT-002, observed).
		resp.IssuedTickets = nil
		resp.Payload, resp.Error = nil, proto.Errorf("too_large", "control response exceeds %d bytes", proto.MaxMessageBytes)
		b, _ = json.Marshal(resp)
	}
	return b
}

func (c *conn) writeLoop(ws *websocket.Conn, done chan struct{}) {
	defer close(done)
	for {
		c.mu.Lock()
		for (len(c.queue) == 0 || c.writing) && !c.closed {
			c.cond.Wait()
		}
		if len(c.queue) == 0 && c.closed {
			c.mu.Unlock()
			return
		}
		batch := c.queue
		c.queue = nil
		c.writing = true
		c.mu.Unlock()
		for _, b := range batch {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := ws.Write(ctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.closeNow()
				return
			}
			c.mu.Lock()
			c.queuedBytes -= len(b)
			c.pending--
			c.mu.Unlock()
		}
		c.mu.Lock()
		c.writing = false
		c.mu.Unlock()
	}
}

func (c *conn) enqueue(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enqueueLocked(b)
}

// enqueueLocked queues one message. Called with c.mu held.
func (c *conn) enqueueLocked(b []byte) {
	if c.closed {
		return
	}
	if c.queuedBytes+len(b) > maxQueuedBytes || c.pending >= maxQueuedMessages {
		// Too far behind: drop the client rather than grow without bound
		// (SRV-DISPATCH-003). Close is safe alongside writeLoop's writes.
		c.closed = true
		c.cond.Broadcast()
		go c.ws.Close(websocket.StatusPolicyViolation, "client too slow")
		return
	}
	c.queuedBytes += len(b)
	c.pending++
	c.queue = append(c.queue, b)
	c.cond.Signal()
}

// maxQueuedMessages bounds the queue by count as well (EVT-STREAM-002).
const maxQueuedMessages = 100_000

// sendEvent assigns the next seq and queues an event (PROTO-EVT-001/002).
func (c *conn) sendEvent(payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	// seq and queue position are assigned together, so events go out in seq
	// order whoever calls (SRV-DISPATCH-002).
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.seq++
	msg, _ := json.Marshal(proto.Message{Type: "event", Seq: proto.Int64(c.seq), Payload: b})
	c.enqueueLocked(msg)
}

// closeNow cuts the current transport without a close frame.
func (c *conn) closeNow() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	ws := c.ws
	c.mu.Unlock()
	if ws != nil {
		ws.CloseNow()
	}
}
