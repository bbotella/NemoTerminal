// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/internal/mesh"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A route remembers only the live transport. The host authenticates the
// device and enforces expiry. An address or a device key never enters
// session state. A nil peer denotes an outstanding admission request.
// All route membership and fields are guarded by Server.mu.
type guestRoute struct {
	peer    *clientcore.Conn // immutable once set, also used by outstanding grants
	pending bool
}

func (c *conn) controlRequest(m proto.Message) (any, *proto.Error) {
	s := c.srv
	if m.ForwardedFor == "" {
		return s.dispatch(c, m.Method, m.Payload)
	}
	if localMethods[m.Method] {
		return nil, proto.Errorf("refused", "local methods cannot be forwarded")
	}
	binding := mesh.Guest{Issuer: c.id, Client: m.ForwardedFor}
	switch m.Method {
	case "server.pairing.admit":
		x, e := readGuest(m.Payload, true)
		if e != nil {
			return nil, e
		}
		s.mu.Lock()
		e = s.guestPolicy()
		live := s.guestIssuerLocked(c)
		s.mu.Unlock()
		if e != nil {
			return nil, e
		}
		if !live || s.mesh == nil || len(binding.Client) > 256 {
			return nil, proto.Errorf("not_supported", "no active pairing relay on this host")
		}
		return deferred(func() (any, *proto.Error) {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			address, e := s.mesh.AdmitGuest(ctx, x.DeviceID, binding)
			if e != nil {
				return nil, e
			}
			s.mu.Lock()
			live := s.guestIssuerLocked(c) && s.guestPolicy() == nil
			s.mu.Unlock()
			if !live {
				s.mesh.Detach(c.id)
				return nil, guestGone()
			}
			return o("address", address), nil
		}), nil
	case "data.connect":
		if s.mesh != nil {
			if grant := s.mesh.GuestReference(binding); grant != nil {
				return s.forwardGuestTicket(c, m, grant)
			}
		}
	}
	return s.dispatch(c, m.Method, m.Payload)
}

func (s *Server) guestIssuerLocked(c *conn) bool {
	if !s.conns[c] || !c.lostAt.IsZero() || s.stopping || c.revision <= 31 {
		return false
	}
	for _, session := range s.sessions {
		if session.clients[c] {
			return true
		}
	}
	return false
}

// Only the issuer of a fresh local ticket can authorize a guest to use
// it. A remote host's tickets are never rebound by an intermediate hop.
func (s *Server) forwardGuestTicket(c *conn, m proto.Message, guest *mesh.Guest) (any, *proto.Error) {
	out, e := s.dispatch(c, m.Method, m.Payload)
	if e != nil {
		return nil, e
	}
	bind := func(v any, err *proto.Error) (any, *proto.Error) {
		res, ok := v.(ticketResponse)
		if !ok || err != nil {
			return v, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.guestIssuerLocked(c) || s.mesh.GuestReference(*guest) != guest {
			return nil, guestGone()
		}
		for _, grant := range res.grants {
			raw, err := base64.RawURLEncoding.DecodeString(grant.Ticket)
			if err != nil {
				continue
			}
			t := s.tickets[string(raw)]
			if t != nil && t.client == c && t.direct == nil && t.remote == nil {
				t.guest = guest
			}
		}
		return v, nil
	}
	if f, ok := out.(deferred); ok {
		return deferred(func() (any, *proto.Error) { return bind(f()) }), nil
	}
	return bind(out, nil)
}

type guestRequestArgs struct {
	blockReq
	DeviceID string `json:"device_id"`
}

func readGuest(payload json.RawMessage, forwarded bool) (guestRequestArgs, *proto.Error) {
	var x guestRequestArgs
	if json.Unmarshal(payload, &x) != nil {
		return x, proto.Errorf("bad_request", "invalid pairing request")
	}
	k, ok := strings.CutPrefix(x.DeviceID, "nodekey:")
	if !ok || len(k) != 64 {
		return x, proto.Errorf("bad_request", "invalid device_id")
	}
	if _, err := hex.DecodeString(k); err != nil {
		return x, proto.Errorf("bad_request", "invalid device_id")
	}
	hasSession, hasBlock := absentSession(x.SessionID) != "", x.BlockID != ""
	if (forwarded && (hasSession || hasBlock)) || (!forwarded && (!hasSession || !hasBlock)) {
		return x, proto.Errorf("bad_request", "specify session_id and block_id together for a remote block")
	}
	return x, nil
}

func (s *Server) guestPolicy() *proto.Error {
	if !s.devicePolicy.Remote.Allowed || !s.devicePolicy.Pairing.Allowed {
		return proto.Errorf("blocked_by_device_policy", "device pairing is disabled by policy")
	}
	return nil
}

// mGuest forwards an explicit admission to the host of the named block.
// The client must still be attached when the host returns (DATA-GUEST-001).
func (s *Server) mGuest(c *conn, payload json.RawMessage) (any, *proto.Error) {
	x, e := readGuest(payload, false)
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, b, _, e := s.lookupBlock(x.blockReq)
	if e != nil {
		return nil, e
	}
	if c == nil || !s.conns[c] || !sess.clients[c] || !c.lostAt.IsZero() {
		return nil, proto.Errorf("conflict", "attach to the session before requesting direct access")
	}
	if e := s.guestPolicy(); e != nil {
		return nil, e
	}
	r := b.remote
	if r == nil {
		return nil, proto.Errorf("not_supported", "use the existing connection for a local block")
	}
	g := r.group
	if g.guests == nil {
		g.guests = make(map[*conn]*guestRoute)
	}
	route := g.guests[c]
	if route != nil && route.pending {
		return nil, proto.Errorf("conflict", "admission already pending")
	}
	// Repeating an admission on the same connection must not retire
	// unspent tickets. The host decides whether to renew a device.
	if route == nil || route.peer != g.client || disconnected(route.peer) {
		route = new(guestRoute)
		g.guests[c] = route
	}
	route.pending = true
	return deferred(func() (any, *proto.Error) {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		defer func() {
			s.mu.Lock()
			route.pending = false
			if route.peer == nil && g.guests[c] == route {
				delete(g.guests, c)
			}
			s.mu.Unlock()
		}()
		peer, e := r.peer(ctx)
		if e != nil {
			return nil, e
		}
		s.mu.Lock()
		current := g.guests[c] == route && g.client == peer && (route.peer == nil || route.peer == peer) && r.guestActive(sess, c, b)
		s.mu.Unlock()
		if !current {
			return nil, guestGone()
		}
		raw, _, err := peer.CallForClient(ctx, c.id, "server.pairing.admit", o("device_id", x.DeviceID))
		if err != nil {
			return nil, guestFailure(err)
		}
		var result struct {
			Address string `json:"address"`
		}
		if json.Unmarshal(raw, &result) != nil || strings.TrimSpace(result.Address) == "" {
			return nil, proto.Errorf("block_unavailable", "missing guest address")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if e := s.guestPolicy(); e != nil {
			return nil, e
		}
		if g.guests[c] != route || g.client != peer || !r.guestActive(sess, c, b) {
			return nil, guestGone()
		}
		if route.peer == nil {
			route.peer = peer
		}
		return o("address", result.Address), nil
	}), nil
}

// Errors from a provider may contain private connection material.
func guestFailure(err error) *proto.Error {
	if errors.Is(err, context.DeadlineExceeded) {
		return proto.Errorf("timeout", "direct data request timed out")
	}
	var e *proto.Error
	if errors.As(err, &e) {
		switch e.Code {
		case "method_not_found", "not_supported":
			return proto.Errorf("not_supported", "host does not support direct access")
		case "bad_request", "blocked_by_device_policy", "conflict", "refused", "timeout", "not_found", "block_unavailable":
			return proto.Errorf(e.Code, "host declined the direct data request")
		}
	}
	return proto.Errorf("block_unavailable", "direct data request failed")
}

func guestGone() *proto.Error {
	return proto.Errorf("block_unavailable", "direct data connection no longer available")
}

// Called under Server.mu, both before and after the network round trip.
func (r *remoteBlock) guestActive(sess *Session, c *conn, b *Block) bool {
	g := r.group
	s := g.s
	if s.stopping || !s.conns[c] || !c.lostAt.IsZero() || !sess.clients[c] || s.guestPolicy() != nil || g.blocks[r.id] != b || r.gone || r.closing.Load() || disconnected(g.client) {
		return false
	}
	if now, _ := s.session(sess.ID); now != sess {
		return false
	}
	live, _ := findAnyBlock(sess, b.ID)
	return live == b
}

// guestFor is scoped to the current session on a single live transport.
// Keep using the normal relay until the first admission has succeeded.
func (r *remoteBlock) guestFor(c *conn) *guestRoute {
	g := r.group
	route := g.guests[c]
	if route == nil || route.peer != g.client || disconnected(g.client) || g.s.guestPolicy() != nil {
		return nil
	}
	return route
}

// directTicket asks the issuer for one grant, usable either at that
// issuer or through the existing relay. Never mint a second ticket if
// one route has consumed the grant (DATA-GUEST-002). Called under Server.mu.
func (r *remoteBlock) directTicket(c *conn, sess *Session, b *Block, route *guestRoute, ref, sub string, item *remoteTransfer) deferred {
	g := r.group
	s := g.s
	peer := route.peer
	remoteRef := ref
	if item != nil {
		remoteRef = item.ref
	}
	valid := func() bool {
		if g.guests[c] != route || peer != g.client || !r.guestActive(sess, c, b) {
			return false
		}
		if item != nil {
			return !s.cfg.NoFS && item.peer == peer && remoteRef != ""
		}
		return ref == proto.DataRefTerminal || b.owner == c
	}
	return func() (any, *proto.Error) {
		s.mu.Lock()
		ok := valid()
		s.mu.Unlock()
		if !ok {
			return nil, guestGone()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req := o("session_id", g.id, "block_id", r.id, "data_ref_id", remoteRef)
		if sub != "" {
			req = append(req, kv{"subprotocol", sub})
		}
		raw, grants, err := peer.CallForClient(ctx, c.id, "data.connect", req)
		if err != nil {
			return nil, guestFailure(err)
		}
		t, key, e := checkGuestGrant(raw, grants, remoteRef, sub)
		if e != nil {
			return nil, e
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !valid() {
			return nil, guestGone()
		}
		now := time.Now()
		s.pruneTickets(now)
		if s.tickets[key] != nil {
			return nil, guestGone()
		}
		t.client, t.uid, t.sessionID, t.blockID = c, c.principal.UID, sess.ID, b.ID
		t.dataRef, t.direct, t.remote = ref, route, item
		t.report = c.revision > 31
		ttl := min(grants[0].ExpiresInMS, ticketLifetime.Milliseconds())
		t.expires = now.Add(time.Duration(ttl) * time.Millisecond)
		s.tickets[key] = t
		return t.withGrant(o("ticket", t.value, "expires_in_ms", ttl), ttl), nil
	}
}

func checkGuestGrant(raw json.RawMessage, grants []proto.IssuedTicket, ref, sub string) (*ticket, string, *proto.Error) {
	var body struct {
		Ticket string `json:"ticket"`
		Exp    int64  `json:"expires_in_ms"`
	}
	if len(grants) != 1 || json.Unmarshal(raw, &body) != nil {
		return nil, "", guestGone()
	}
	grant := grants[0]
	if grant.Ticket != body.Ticket || grant.ExpiresInMS != body.Exp || body.Exp <= 0 || grant.DataRefID != ref || grant.Subprotocol != sub {
		return nil, "", guestGone()
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(grant.Ticket)
	if err != nil || len(key) != proto.TicketBytes || base64.RawURLEncoding.EncodeToString(key) != grant.Ticket {
		return nil, "", guestGone()
	}
	n, err := strconv.ParseUint(grant.ChannelNonce, 10, 64)
	if err != nil || n == 0 {
		return nil, "", guestGone()
	}
	return &ticket{value: grant.Ticket, nonce: n, subprotocol: sub}, string(key), nil
}
