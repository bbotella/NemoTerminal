// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Server-wide event watching (EVT-ALL-001). A connection that calls
// session.attach_all receives session_created and session_destroyed, and
// the events of every session as if attached to each. Scope "all" adds
// block events and client_joined / client_left; scope "session" leaves
// those out, as observed.

func init() {
	methods["session.attach_all"] = (*Server).mAttachAll
}

func (s *Server) mAttachAll(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Scope string `json:"event_scope"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Scope != "all" && req.Scope != "session" {
		return nil, proto.Errorf("bad_request", `session.attach_all request: event_scope must be "all" or "session"`)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.watch = req.Scope
	list := []any{}
	for _, sess := range s.sessions {
		list = append(list, o("session_id", sess.ID, "label", sess.Label))
	}
	return o("sessions", list), nil
}

// watchers sends ev to the connections watching the whole server with at
// least the given scope, except those in skip. Called with s.mu held.
func (s *Server) watchers(ev obj, needAll bool, skip map[*conn]bool) {
	for c := range s.conns {
		if c.watch == "" || (needAll && c.watch != "all") || skip[c] {
			continue
		}
		c.sendEvent(ev)
	}
}

// clientJSON is a client as client.list reports it. Called with s.mu held.
func clientJSON(c *conn) obj {
	return append(o("client_id", c.id, "info", c.info, "principal", c.principal,
		"connected_at", c.connected.Format(clientTime)), c.connectionState()...)
}

// clientTime is how client times are written: RFC 3339 with the local
// offset and microseconds.
const clientTime = "2006-01-02T15:04:05.999999Z07:00"

// connectionState is "connection_state" and, for a lost client,
// "connection_lost_at" (SRV-CLIENT-004). Called with s.mu held.
func (c *conn) connectionState() obj {
	if c.lostAt.IsZero() {
		return o("connection_state", "connected")
	}
	return o("connection_state", "lost", "connection_lost_at", c.lostAt.Format(clientTime))
}

// announceClient tells "all" watchers that a client joined or left.
func (s *Server) announceClient(c *conn, joined bool) {
	skip := map[*conn]bool{c: true}
	if joined {
		s.watchers(o("type", "client_joined", "payload", o("client", clientJSON(c))), true, skip)
	} else {
		s.watchers(o("type", "client_left", "payload", o("client_id", c.id)), true, skip)
	}
}
