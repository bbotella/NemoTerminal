// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// maxQueuedBytes bounds the outbound queue; a client that falls this far behind is
// disconnected instead of growing server memory without limit.
const maxQueuedBytes = 64 << 20

// conn is one control connection (a client).
type conn struct {
	srv       *Server
	ws        *websocket.Conn
	id        string // client ID
	principal Principal
	info      proto.ClientInfo
	connected time.Time
	watch     string    // session.attach_all scope: "", "session" or "all" (under srv.mu)
	scripts   bool      // it installed client scripts (under srv.mu)
	lostAt    time.Time // when its connection dropped without closing; zero while connected (under srv.mu)

	// mu guards the outbound queue and seq. It is a leaf lock: it may be
	// taken while Server.mu is held, never the other way round.
	mu          sync.Mutex
	cond        *sync.Cond
	queuedBytes int // bytes not yet written, including writeLoop's batch
	pending     int // messages not yet written, including writeLoop's batch
	queue       [][]byte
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
	c := &conn{srv: s, ws: ws, id: proto.NewID("client"), principal: principal, connected: time.Now()}
	c.cond = sync.NewCond(&c.mu)
	c.serve(r.Context())
}

func (c *conn) serve(ctx context.Context) {
	// Handshake (PROTO-HELLO-001/002).
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, data, err := c.ws.Read(hctx)
	cancel()
	if err != nil {
		c.ws.CloseNow()
		return
	}
	var hello proto.Hello
	if json.Unmarshal(data, &hello) != nil || hello.Type != "hello" {
		c.ws.Close(websocket.StatusPolicyViolation, "expected hello")
		return
	}
	c.info = repairHelloInfo(hello.Client) // SRV-CLIENT-003
	// The connection uses the lower of the two revisions; 0 is accepted
	// and left out of the welcome (PROTO-HELLO-003, observed).
	rev := min(max(hello.APIRevision, 0), proto.APIRevision)
	welcome, _ := json.Marshal(proto.Welcome{
		Type: "welcome", Protocol: proto.Subprotocol,
		Limits:            proto.Limits{MaxMessageBytes: proto.MaxMessageBytes},
		Client:            proto.WelcomeClient{ID: c.id, ReconnectToken: proto.NewToken()},
		APIRevision:       rev,
		APIServerRevision: proto.APIRevision,
	})
	if err := c.ws.Write(ctx, websocket.MessageText, welcome); err != nil {
		c.ws.CloseNow()
		return
	}

	c.srv.mu.Lock()
	if c.srv.stopping {
		c.srv.mu.Unlock()
		c.ws.Close(websocket.StatusGoingAway, "server stopping")
		return
	}
	c.srv.conns[c] = true
	c.srv.announceClient(c, true)
	c.srv.mu.Unlock()

	writerDone := make(chan struct{})
	go c.writeLoop(writerDone)
	dropped := c.readLoop(ctx)

	if dropped && c.srv.loseClient(c) {
		// The client stays listed as lost for a while (SRV-CLIENT-004).
		c.mu.Lock()
		c.closed = true
		c.cond.Broadcast()
		c.mu.Unlock()
		<-writerDone
		c.ws.CloseNow()
		return
	}
	c.srv.detach(c)
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	<-writerDone
	c.ws.Close(websocket.StatusNormalClosure, "")
	c.srv.maybeExitEmpty()
}

// readLoop handles requests one at a time, in order (SRV-DISPATCH-002). It
// reports whether the connection dropped without the peer closing it: no
// close frame came, and the server did not close it either.
func (c *conn) readLoop(ctx context.Context) (dropped bool) {
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != -1 || ctx.Err() != nil {
				return false
			}
			c.mu.Lock()
			byServer := c.closed
			c.mu.Unlock()
			return !byServer
		}
		if typ != websocket.MessageText {
			c.ws.Close(websocket.StatusUnsupportedData, "binary messages are not used") // PROTO-WS-004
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
		payload, perr := c.srv.dispatch(c, m.Method, m.Payload)
		resp := proto.Message{Type: "response", ID: m.ID, Seq: proto.Int64(watermark)}
		if perr != nil {
			resp.Error = perr
		} else {
			b, err := json.Marshal(payload)
			if err != nil {
				resp.Error = proto.Errorf("internal", "encoding response: %v", err)
			} else {
				resp.Payload = b
			}
		}
		b, _ := json.Marshal(resp)
		if len(b) > proto.MaxMessageBytes {
			// A reply that does not fit in a message fails instead
			// (TERM-FORMAT-002, observed).
			resp.Payload, resp.Error = nil, proto.Errorf("too_large", "control response exceeds %d bytes", proto.MaxMessageBytes)
			b, _ = json.Marshal(resp)
		}
		c.enqueue(b)
	}
}

func (c *conn) writeLoop(done chan struct{}) {
	defer close(done)
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && !c.closed {
			c.cond.Wait()
		}
		if len(c.queue) == 0 && c.closed {
			c.mu.Unlock()
			return
		}
		batch := c.queue
		c.queue = nil
		c.mu.Unlock()
		for _, b := range batch {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := c.ws.Write(ctx, websocket.MessageText, b)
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

func (c *conn) closeNow() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.ws.CloseNow()
}
