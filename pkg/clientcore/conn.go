// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package clientcore is the client side of the control protocol: connecting,
// calling methods and receiving events. It is shared by the CLI, attach, the
// Ghostty bridge and (later) the native apps, so it must not import server
// packages (ARCH-BOUNDARY-001).
package clientcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/internal/sockbuf"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// Endpoint is a parsed server address.
type Endpoint struct {
	Network       string // "unix", "npipe", "ssh" or "plugin"
	NetworkSocket string // local server socket for a custom network
	Address       string // socket path; for ssh, ssh://[USER@]HOST[:PORT]
	Socket        string // ssh: the far server's socket, when the address names one

	// For ssh: where local forward sockets go (default: a per-user
	// directory under the system's temporary one), and the file that
	// remembers far sockets (none by default).
	SSHDir, SSHCache string
	stdio            *stdioRoute // private to one authenticated SSH control connection
}

func (e Endpoint) String() string {
	if e.Network == "npipe" {
		return localipc.Scheme + strings.TrimPrefix(e.Address, localipc.PipePrefix)
	}
	if e.Network == "web" || e.Network == "plugin" {
		return e.Address
	}
	if e.Network == "ssh" {
		return e.Address + e.Socket
	}
	return "unix://" + (&url.URL{Path: e.Address}).EscapedPath()
}

// ParseEndpoint accepts "unix://PATH" (percent-encoded), a bare path, or
// "ssh://[USER@]HOST[:PORT][/SOCKET]" (SSH-ADDR-001).
func ParseEndpoint(s string) (Endpoint, error) {
	if strings.HasPrefix(s, localipc.Scheme) || strings.HasPrefix(s, localipc.PipePrefix) {
		path := s
		if name, ok := strings.CutPrefix(s, localipc.Scheme); ok {
			path = localipc.PipePrefix + name
		}
		if !localipc.ValidPipe(path) {
			return Endpoint{}, fmt.Errorf("invalid local pipe endpoint %q", s)
		}
		return Endpoint{Network: "npipe", Address: path}, nil
	}
	if strings.HasPrefix(s, "ssh://") {
		return parseSSH(s)
	}
	if strings.HasPrefix(s, "unix:/") && !strings.HasPrefix(s, "unix://") {
		s = "unix://" + strings.TrimPrefix(s, "unix:")
	}
	if strings.HasPrefix(s, "unix://") {
		u, err := url.Parse(s)
		if err != nil {
			return Endpoint{}, fmt.Errorf("bad endpoint %q: %w", s, err)
		}
		if u.Host+u.Path == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.IndexByte(u.Path, 0) >= 0 {
			return Endpoint{}, fmt.Errorf("invalid unix endpoint %q", s)
		}
		return Endpoint{Network: "unix", Address: u.Host + u.Path}, nil
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") {
		return Endpoint{Network: "unix", Address: s}, nil
	}
	if _, ok := WebEndpoint(s); ok {
		return Endpoint{Network: "web", Address: s}, nil
	}
	if BrokerName(s) != "" {
		return Endpoint{Network: "plugin", Address: s}, nil
	}
	return Endpoint{}, fmt.Errorf("unsupported endpoint %q (unix sockets and ssh:// are supported)", s)
}

// Event is one event delivered on the connection.
type Event struct {
	Seq     int64
	Payload json.RawMessage // {"type":...,"payload":...}
}

// Conn is one control connection.
type Conn struct {
	ws       *websocket.Conn
	endpoint Endpoint
	origin   Endpoint // the endpoint dialled, before any SSH forward
	info     proto.ClientInfo
	Welcome  proto.Welcome

	mu      sync.Mutex
	nextID  int
	pending map[string]chan proto.Message
	closed  error

	events chan Event
	done   chan struct{}
	tunnel *tunnel // the ssh forward this connection goes through, if any
}

// DefaultClientInfo is how the nemo CLI identifies itself. Kind and name match
// the reference CLI so that server-side behaviour is the same
// (PROTO-LIFE-001); the version says which program it really is.
func DefaultClientInfo(version string) proto.ClientInfo {
	return proto.ClientInfo{Kind: "cli", Platform: platform(), Name: "rex", Version: version}
}

// Dial connects to a server and completes the hello/welcome handshake.
func Dial(ctx context.Context, ep Endpoint, info proto.ClientInfo) (*Conn, error) {
	return dial(ctx, ep, info, "")
}

// DialResume connects as Dial does, offering token to take back the
// client that an earlier connection was; the server gives a new client
// when it no longer knows the token (Welcome says which it gave).
func DialResume(ctx context.Context, ep Endpoint, info proto.ClientInfo, token string) (*Conn, error) {
	return dial(ctx, ep, info, token)
}

// Origin is the endpoint the connection was dialled at: for ssh://, the
// remote endpoint rather than the local forward.
func (c *Conn) Origin() Endpoint { return c.origin }

// drop ends the transport without a closing handshake, as a lost network
// does: the server holds the client a while for a reconnect token
// (SRV-CLIENT-004).
func (c *Conn) drop() { c.ws.CloseNow() }

// Info is how the connection identified its client.
func (c *Conn) Info() proto.ClientInfo { return c.info }

func dial(ctx context.Context, ep Endpoint, info proto.ClientInfo, token string) (*Conn, error) {
	origin := ep
	var t *tunnel
	fail := func(ws interface{ CloseNow() error }, err error) (*Conn, error) {
		if ws != nil {
			ws.CloseNow()
		}
		if t != nil {
			t.stop()
		}
		return nil, err
	}
	var ws *websocket.Conn
	var err error
	if ep.Network == "ssh" {
		// Data connections go through the same forward (SSH-FWD-001).
		far := ep
		for refind := false; ; refind = true {
			var cached bool
			if t, ep, cached, err = openSSH(ctx, far, refind); err != nil {
				return nil, err
			}
			if ws, err = dialSSHControl(ctx, ep, cached); err == nil {
				break
			}
			t.stop()
			remote := t.remote
			t = nil
			if !cached {
				return nil, &SSHError{Msg: fmt.Sprintf("no server answered at %s on %s", remote, far.sshName())}
			}
			// Forget it before looking again, so that a failed look does not
			// leave it to be tried next time (SSH-FIND-003).
			cachePut(far.SSHCache, far.Address, "")
		}
	} else if ws, err = dialWS(ctx, ep, proto.ControlPath, proto.Subprotocol); err != nil {
		return nil, err
	}
	ws.SetReadLimit(proto.MaxMessageBytes + 1024)
	c := &Conn{ws: ws, endpoint: ep, origin: origin, info: info, tunnel: t, pending: map[string]chan proto.Message{}, events: make(chan Event, 1024), done: make(chan struct{})}
	hello := proto.Hello{Type: "hello", Client: info, APIRevision: proto.APIRevision}
	if token != "" {
		hello.ReconnectToken, _ = json.Marshal(token)
	}
	if err := c.write(ctx, hello); err != nil {
		return fail(ws, err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		return fail(ws, fmt.Errorf("handshake: %w", err))
	}
	if err := json.Unmarshal(data, &c.Welcome); err != nil || c.Welcome.Type != "welcome" {
		return fail(ws, fmt.Errorf("handshake: unexpected reply %q", truncate(data)))
	}
	go c.readLoop()
	return c, nil
}

// Only the probe of a cached socket is speculative. A retired
// listener may accept the connection and then never answer. Reserve
// time within the same request for rediscovery (SSH-FIND-003).
func dialSSHControl(ctx context.Context, ep Endpoint, cached bool) (*websocket.Conn, error) {
	if deadline, ok := ctx.Deadline(); cached && ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
		defer cancel()
	}
	return dialWS(ctx, ep, proto.ControlPath, proto.Subprotocol)
}

// dialWS opens a WebSocket on path over the endpoint's socket.
func dialWS(ctx context.Context, ep Endpoint, path, subprotocol string) (*websocket.Conn, error) {
	if ep.Network == "unix" {
		if err := CheckSocketPath(ep.Address); err != nil {
			return nil, err
		}
	}
	target := "ws://rex" + path
	var web *url.URL
	embedded := false
	if ep.Network == "web" {
		var ok bool
		web, ok = WebEndpoint(ep.Address)
		if !ok {
			return nil, fmt.Errorf("invalid web endpoint")
		}
		embedded = web.Scheme == "tailscale"
		if web.Scheme == "http" {
			web.Scheme = "ws"
		} else {
			web.Scheme = "wss"
		}
		web.Path = strings.TrimRight(web.Path, "/") + path
		target = web.String()
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, destination string) (net.Conn, error) {
			if web != nil {
				if embedded || strings.HasSuffix(strings.ToLower(web.Hostname()), ".ts.net") && ep.NetworkSocket != "" {
					broker := ep
					broker.Address = "tailscale://" + destination
					c, err := dialNetwork(ctx, broker)
					// Fall through to the system daemon for ordinary URLs when the
					// embedded node is absent. Never retry a failed node dial in clear.
					if embedded || err == nil || !errors.As(err, new(disabledNode)) && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
						return c, err
					}
				}
				return (&net.Dialer{}).DialContext(ctx, network, destination)
			}
			if ep.stdio != nil {
				return ep.stdio.dial(ctx, ep.Address)
			}
			if ep.Network == "plugin" {
				return dialNetwork(ctx, ep)
			}
			if ep.Network == "npipe" {
				if localipc.Network != "npipe" {
					return nil, fmt.Errorf("named pipes require Windows")
				}
				return localipc.Dial(ctx, ep.Address)
			}
			var d net.Dialer
			c, err := d.DialContext(ctx, ep.Network, ep.Address)
			if err == nil {
				sockbuf.Grow(c)
			}
			return c, err
		},
	}}
	opts := &websocket.DialOptions{HTTPClient: hc, Subprotocols: []string{subprotocol}}
	if path == proto.ControlPath {
		opts.CompressionMode = websocket.CompressionNoContextTakeover
	}
	ws, _, err := websocket.Dial(ctx, target, opts)
	if err != nil {
		return nil, &UnreachableError{Endpoint: ep, Err: err}
	}
	return ws, nil
}

// UnreachableError means no server answered at the endpoint.
type UnreachableError struct {
	Endpoint Endpoint
	Err      error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("cannot reach server at %s: %v", e.Endpoint, e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

func (c *Conn) write(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.ws.Write(ctx, websocket.MessageText, b)
}

func (c *Conn) readLoop() {
	defer close(c.done)
	if c.tunnel != nil {
		defer c.tunnel.stop()
	}
	defer close(c.events)
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.fail(err)
			return
		}
		var m proto.Message
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		switch m.Type {
		case "response":
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case "event":
			var seq int64
			if m.Seq != nil {
				seq = *m.Seq
			}
			select {
			case c.events <- Event{Seq: seq, Payload: m.Payload}:
			default: // a client that does not read events must not stall calls
			}
		}
	}
}

func (c *Conn) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed == nil {
		c.closed = err
	}
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

// Call sends a request and decodes the response payload into out (if non-nil).
// A failed response is returned as *proto.Error.
func (c *Conn) Call(ctx context.Context, method string, payload, out any) error {
	raw, err := c.CallRaw(ctx, method, payload)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// CallRaw is Call without decoding.
func (c *Conn) CallRaw(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	m, err := c.callFrame(ctx, method, payload, "")
	return m.Payload, err
}

// CallForClient sends a control request on behalf of an attached client.
// The caller supplies its locally assigned ID, never a user-provided one.
// Stream issuers may include the corresponding one-use grants in the reply.
func (c *Conn) CallForClient(ctx context.Context, id, method string, payload any) (json.RawMessage, []proto.IssuedTicket, error) {
	if id == "" {
		return nil, nil, errors.New("missing client ID")
	}
	r, err := c.callFrame(ctx, method, payload, id)
	return r.Payload, r.IssuedTickets, err
}

func (c *Conn) callFrame(ctx context.Context, method string, payload any, forClient string) (proto.Message, error) {
	m := proto.Message{Type: "request", Method: method, ForwardedFor: forClient}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return proto.Message{}, err
		}
		if string(b) != "null" {
			m.Payload = b
		}
	}
	c.mu.Lock()
	if c.closed != nil {
		err := c.closed
		c.mu.Unlock()
		return proto.Message{}, err
	}
	c.nextID++
	m.ID = fmt.Sprintf("control-%d", c.nextID)
	ch := make(chan proto.Message, 1)
	c.pending[m.ID] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, m.ID)
		c.mu.Unlock()
	}
	if err := c.write(ctx, m); err != nil {
		forget()
		return proto.Message{}, err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return proto.Message{}, errors.New("connection closed")
		}
		if r.Error != nil {
			return proto.Message{}, r.Error
		}
		return r, nil
	case <-ctx.Done():
		forget()
		return proto.Message{}, ctx.Err()
	}
}

// Events returns the connection's event stream. It is closed when the
// connection ends.
func (c *Conn) Events() <-chan Event { return c.events }

// Requests returns how many requests the connection has sent; the last one
// had the ID control-N.
func (c *Conn) Requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextID
}

// Done is closed when the connection has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close ends the connection with a normal closure (PROTO-LIFE-001).
func (c *Conn) Close() error {
	err := c.ws.Close(websocket.StatusNormalClosure, "")
	if c.tunnel != nil {
		c.tunnel.stop()
	}
	return err
}

func truncate(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "…"
	}
	return string(b)
}
