// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// Tunnel blocks forward connections between the server's machine and a
// client (spec/features/020-files, FWD-*).
const (
	TunnelCreator = "com.superlogical.tunnel"
	TunnelDial    = "com.superlogical.tunnel.dial"
	TunnelListen  = "com.superlogical.tunnel.listen"

	maxShownAddress = 255
	tunnelDialWait  = 10 * time.Second
	relayChunk      = 32 << 10

	reasonProviderGone     = "data provider unavailable"
	reasonProviderCanceled = "data provider canceled"
)

// DialOptions and ListenOptions are the flavors' options. Their Go names
// show in decoding errors, as they do in the reference's (FWD-BLOCK-002).
type DialOptions struct {
	Host          string `json:"host,omitempty"`
	Port          uint16 `json:"port,omitempty"`
	Path          string `json:"path,omitempty"`
	ClientAddress string `json:"client_address,omitempty"`
}

type ListenOptions struct {
	Address      string `json:"address,omitempty"`
	Port         uint16 `json:"port,omitempty"`
	Path         string `json:"path,omitempty"`
	SSHAgent     bool   `json:"ssh_agent,omitempty"`
	ClientTarget string `json:"client_target,omitempty"`
}

// tunnelBlock is the state of a dial or listen block.
type tunnelBlock struct {
	s       *Server
	blk     *Block
	options json.RawMessage // as given, for the snapshot
	dial    *DialOptions
	listen  *ListenOptions
	target  string // dial: host:port, or the socket's absolute path
	address string // listen: where it listens
	ln      net.Listener

	mu      sync.Mutex
	closed  bool
	relays  map[*relay]bool
	pending map[string]*pendingConn // listen: accepted, waiting for the owner
}

type pendingConn struct {
	nc    net.Conn
	timer *time.Timer
}

type relay struct {
	ws     *websocket.Conn
	nc     net.Conn
	cancel context.CancelFunc
}

// tunnelErr is a creation error of flavor f.
func tunnelErr(f, code, format string, a ...any) *proto.Error {
	return proto.Errorf(code, "creating %q: %s", f, fmt.Sprintf(format, a...))
}

// decodeTunnelOptions decodes strictly: an unknown field is the reference's
// internal error, a field of the wrong type a bad request (FWD-BLOCK-002).
func decodeTunnelOptions(flavor string, raw json.RawMessage, v any) *proto.Error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		code := "bad_request"
		if strings.HasPrefix(err.Error(), "json: unknown field") {
			code = "internal"
		}
		return tunnelErr(flavor, code, "decoding flavor options: %v", err)
	}
	return nil
}

// socketPath checks a tunnel's path option and resolves it: an absolute
// path, or ~ or ~/... for the server's home directory.
func socketPath(flavor, p string) (string, *proto.Error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), p[1:]), nil
	}
	if !filepath.IsAbs(p) {
		return "", tunnelErr(flavor, "bad_request", "path: %q is not an absolute path and does not start with ~/", p)
	}
	return filepath.Clean(p), nil
}

// newTunnel makes the state of a tunnel block and, for a listen tunnel,
// starts listening (FWD-BLOCK-001..003). sessionID names the session of an
// ssh_agent tunnel.
func (s *Server) newTunnel(flavor string, raw json.RawMessage, sessionID string) (*tunnelBlock, *proto.Error) {
	t := &tunnelBlock{s: s, options: append(json.RawMessage(nil), raw...), relays: map[*relay]bool{}, pending: map[string]*pendingConn{}}
	switch flavor {
	case TunnelDial:
		var o DialOptions
		if perr := decodeTunnelOptions(flavor, raw, &o); perr != nil {
			return nil, perr
		}
		if len(o.ClientAddress) > maxShownAddress {
			return nil, tunnelErr(flavor, "bad_request", "client_address is %d bytes, longer than %d", len(o.ClientAddress), maxShownAddress)
		}
		switch {
		case o.Path != "" && (o.Host != "" || o.Port != 0):
			return nil, tunnelErr(flavor, "bad_request", "give either path or host and port, not both")
		case o.Path != "":
			p, perr := socketPath(flavor, o.Path)
			if perr != nil {
				return nil, perr
			}
			t.target = p
		case o.Host == "":
			return nil, tunnelErr(flavor, "bad_request", "streamrelay: dialer needs a host or a path")
		case o.Port == 0:
			return nil, tunnelErr(flavor, "bad_request", "streamrelay: dialer needs a port")
		default:
			t.target = net.JoinHostPort(o.Host, strconv.Itoa(int(o.Port)))
		}
		t.dial = &o
	case TunnelListen:
		var o ListenOptions
		if perr := decodeTunnelOptions(flavor, raw, &o); perr != nil {
			return nil, perr
		}
		if len(o.ClientTarget) > maxShownAddress {
			return nil, tunnelErr(flavor, "bad_request", "client_target is %d bytes, longer than %d", len(o.ClientTarget), maxShownAddress)
		}
		switch {
		case o.SSHAgent && (o.Path != "" || o.Address != "" || o.Port != 0):
			return nil, tunnelErr(flavor, "bad_request", "ssh_agent chooses where the tunnel listens, so give no path, address or port")
		case o.SSHAgent:
			p, err := s.agentTunnelPath(sessionID)
			if err != nil {
				return nil, tunnelErr(flavor, "internal", "streamrelay: %v", err)
			}
			ln, perr := listenSocket(flavor, p)
			if perr != nil {
				return nil, perr
			}
			t.ln, t.address = ln, p
		case o.Path != "" && (o.Address != "" || o.Port != 0):
			return nil, tunnelErr(flavor, "bad_request", "give either path or address and port, not both")
		case o.Path != "":
			p, perr := socketPath(flavor, o.Path)
			if perr != nil {
				return nil, perr
			}
			ln, perr := listenSocket(flavor, p)
			if perr != nil {
				return nil, perr
			}
			t.ln, t.address = ln, p
		default:
			addr := o.Address
			if addr == "" {
				addr = "127.0.0.1"
			}
			ip, err := netip.ParseAddr(addr)
			if err != nil {
				return nil, tunnelErr(flavor, "bad_request", "listen address: %v", err)
			}
			ln, err := net.Listen("tcp", netip.AddrPortFrom(ip, o.Port).String())
			if err != nil {
				return nil, tunnelErr(flavor, "bad_request", "streamrelay: %v", err)
			}
			t.ln, t.address = ln, ln.Addr().String()
		}
		t.listen = &o
	}
	return t, nil
}

// listenSocket listens on a Unix socket only its owner can use, making
// missing directories, and replacing a socket nothing listens on
// (FWD-BLOCK-003).
func listenSocket(flavor, p string) (net.Listener, *proto.Error) {
	if fi, err := os.Lstat(p); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, tunnelErr(flavor, "bad_request", "streamrelay: the path exists and is not a socket: %s", p)
		}
		if c, err := net.DialTimeout("unix", p, time.Second); err == nil {
			c.Close()
			return nil, tunnelErr(flavor, "conflict", "conflict: streamrelay: listen unix %s: bind: address already in use", p)
		}
		_ = os.Remove(p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, tunnelErr(flavor, "bad_request", "streamrelay: %v", err)
	}
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, tunnelErr(flavor, "bad_request", "streamrelay: %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		ln.Close()
		return nil, tunnelErr(flavor, "bad_request", "streamrelay: %v", err)
	}
	return ln, nil
}

// start runs a listen tunnel's accept loop once its block exists.
func (t *tunnelBlock) start(b *Block) {
	t.blk = b
	if t.ln != nil {
		go t.acceptLoop(t.ln)
	}
}

func (t *tunnelBlock) acceptLoop(ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		t.s.tunnelAccepted(t, nc)
	}
}

// newConnRef is the ref of one connection: conn: and 16 random bytes.
func newConnRef() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return "conn:" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
}

// tunnelAccepted asks the owner of a listen tunnel to take a connection;
// without an owner the connection ends at once (FWD-LISTEN-001).
func (s *Server) tunnelAccepted(t *tunnelBlock, nc net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := t.blk
	var sess *Session
	for _, x := range s.sessions {
		if blk, _ := findAnyBlock(x, b.ID); blk == b {
			sess = x
			break
		}
	}
	if sess == nil || b.owner == nil {
		nc.Close()
		return
	}
	ref := newConnRef()
	pc := &pendingConn{nc: nc}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		nc.Close()
		return
	}
	pc.timer = time.AfterFunc(ticketLifetime, func() {
		t.mu.Lock()
		if t.pending[ref] == pc {
			delete(t.pending, ref)
			nc.Close()
		}
		t.mu.Unlock()
	})
	t.pending[ref] = pc
	t.mu.Unlock()
	peer := ""
	if _, ok := nc.(*net.TCPConn); ok {
		peer = nc.RemoteAddr().String()
	}
	s.emitBlock(sess, b, "connection_requested", o("ref", ref, "peer", peer, "client", b.owner.id))
}

// info is the info method (FWD-INFO-001).
func (t *tunnelBlock) info() any {
	t.mu.Lock()
	n := len(t.relays)
	t.mu.Unlock()
	t.s.mu.Lock()
	last := t.blk.lastOwner
	t.s.mu.Unlock()
	var out obj
	if t.dial != nil {
		out = o("flavor", "dial", "target", t.target)
		if t.dial.Path != "" {
			out = append(out, kv{"requested_path", t.dial.Path})
		}
		if t.dial.ClientAddress != "" {
			out = append(out, kv{"client_address", t.dial.ClientAddress})
		}
	} else {
		out = o("flavor", "listen", "address", t.address)
		if t.listen.Path != "" {
			out = append(out, kv{"requested_path", t.listen.Path})
		}
		if t.listen.SSHAgent {
			out = append(out, kv{"ssh_agent", true})
		}
		if t.listen.ClientTarget != "" {
			out = append(out, kv{"client_target", t.listen.ClientTarget})
		}
	}
	if last != "" {
		out = append(out, kv{"last_owner", last})
	}
	return append(out, kv{"connections", n})
}

func (t *tunnelBlock) method(name string) (any, *proto.Error) {
	if name != "info" {
		return nil, proto.Errorf("method_not_found", "method not found: %q", name)
	}
	return t.info(), nil
}

// close stops listening, removes the socket and ends every connection.
func (t *tunnelBlock) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	relays := t.relays
	t.relays = map[*relay]bool{}
	pending := t.pending
	t.pending = map[string]*pendingConn{}
	t.mu.Unlock()
	if t.ln != nil {
		t.ln.Close() // a Unix listener removes its socket
	}
	for _, pc := range pending {
		pc.timer.Stop()
		pc.nc.Close()
	}
	for r := range relays {
		r.cancel()
		r.nc.Close()
		r.ws.Close(closeBlockClosed, reasonBlockClosed)
	}
	if t.listen != nil && t.listen.SSHAgent {
		t.s.agentTunnelClosed(t)
	}
}

// serveTunnel serves an accepted data connection to a tunnel block
// (FWD-DATA-001).
func (s *Server) serveTunnel(ctx context.Context, ws *websocket.Conn, t *tunnelBlock, tk *ticket, sp string) {
	if sp != proto.DataBytes || !strings.HasPrefix(tk.dataRef, "conn:") || len(tk.dataRef) == len("conn:") {
		ws.Close(websocket.StatusPolicyViolation, reasonProviderGone)
		return
	}
	caller := ""
	if tk.client != nil {
		caller = tk.client.id
	}
	// Only the owner opens streams (FWD-DATA-001).
	s.mu.Lock()
	owner := t.blk.owner
	s.mu.Unlock()
	if owner == nil || owner.id != caller {
		ws.Close(closeBrokeRule, reasonBrokeRule)
		return
	}
	var nc net.Conn
	if t.dial != nil {
		network := "tcp"
		if strings.HasPrefix(t.target, "/") {
			network = "unix"
		}
		c, err := net.DialTimeout(network, t.target, tunnelDialWait)
		if err != nil {
			s.log.Info("tunnel: connecting", "block", t.blk.ID, "target", t.target, "err", err)
			ws.Close(websocket.StatusGoingAway, reasonProviderCanceled)
			return
		}
		nc = c
	} else {
		t.mu.Lock()
		pc := t.pending[tk.dataRef]
		if pc != nil {
			delete(t.pending, tk.dataRef)
			pc.timer.Stop()
		}
		t.mu.Unlock()
		if pc == nil {
			ws.Close(websocket.StatusPolicyViolation, reasonProviderGone)
			return
		}
		nc = pc.nc
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := &relay{ws: ws, nc: nc, cancel: cancel}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		nc.Close()
		ws.Close(closeBlockClosed, reasonBlockClosed)
		return
	}
	t.relays[r] = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.relays, r)
		t.mu.Unlock()
	}()
	code, reason := runRelay(ctx, ws, nc)
	if code >= 0 {
		ws.Close(code, reason)
	}
}

type closeWriter interface{ CloseWrite() error }

// runRelay copies between a data connection and a socket. An empty
// message, or the socket's end of file, ends one direction; once both
// have ended the stream closes with 1000. It returns the close code to
// send, or -1 when the connection is already gone.
func runRelay(ctx context.Context, ws *websocket.Conn, nc net.Conn) (websocket.StatusCode, string) {
	defer nc.Close()
	type end struct {
		inbound bool
		err     error
	}
	ends := make(chan end, 2)
	go func() { // client -> socket
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				ends <- end{true, err}
				return
			}
			if typ != websocket.MessageBinary {
				continue
			}
			if len(b) == 0 {
				if cw, ok := nc.(closeWriter); ok {
					_ = cw.CloseWrite()
				}
				ends <- end{true, nil}
				// Keep reading, for the close handshake.
				for {
					if _, _, err := ws.Read(ctx); err != nil {
						return
					}
				}
			}
			if _, err := nc.Write(b); err != nil {
				ends <- end{true, err}
				return
			}
		}
	}()
	go func() { // socket -> client
		buf := make([]byte, relayChunk)
		for {
			n, err := nc.Read(buf)
			if n > 0 {
				if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					ends <- end{false, werr}
					return
				}
			}
			if err == io.EOF {
				ends <- end{false, ws.Write(ctx, websocket.MessageBinary, nil)}
				return
			}
			if err != nil {
				ends <- end{false, err}
				return
			}
		}
	}()
	for done := 0; done < 2; done++ {
		select {
		case e := <-ends:
			if e.err == nil {
				continue
			}
			if e.inbound {
				// The client went away: the socket is reset rather
				// than ended.
				if tc, ok := nc.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				return -1, ""
			}
			if ctx.Err() != nil {
				return -1, ""
			}
			return websocket.StatusGoingAway, reasonProviderCanceled
		case <-ctx.Done():
			return -1, ""
		}
	}
	return websocket.StatusNormalClosure, ""
}
