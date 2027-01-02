// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// maxBootstrapTickets is the most data_tickets entries a session.bootstrap
// request may carry (TREE-BOOT-003).
const maxBootstrapTickets = 8

// mSessionBootstrap is a client's first request: the server's status, the
// session list with event watching as session.attach_all gives it, the
// sessions it attaches to and data tickets for their blocks, in one reply
// (TREE-BOOT-001..004).
func (s *Server) mSessionBootstrap(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		EventScope         string    `json:"event_scope"`
		PreferredSessionID string    `json:"preferred_session_id"`
		AttachSessionIDs   *[]string `json:"attach_session_ids"`
		DataTickets        []struct {
			CreatorName string `json:"creator_name"`
			DataRefID   string `json:"data_ref_id"`
			Subprotocol string `json:"subprotocol"`
		} `json:"data_tickets"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.EventScope != "all" && req.EventScope != "session" {
		return nil, proto.Errorf("bad_request", `session.attach_all request: event_scope must be "all" or "session"`)
	}
	if len(req.DataTickets) > maxBootstrapTickets {
		return nil, proto.Errorf("bad_request", "data_tickets has %d entries, more than the limit of %d", len(req.DataTickets), maxBootstrapTickets)
	}
	status, perr := s.dispatch(c, "server.status", nil)
	if perr != nil {
		return nil, perr
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	c.watch = req.EventScope
	list := []any{}
	for _, sess := range s.sessions {
		list = append(list, o("session_id", sess.ID, "label", sess.Label))
	}

	// The sessions to attach: those listed, in order, skipping unknown IDs
	// and repeats; without a list, the preferred session or else the first.
	var attach []*Session
	if req.AttachSessionIDs != nil {
		seen := map[*Session]bool{}
		for _, id := range *req.AttachSessionIDs {
			if sess, _ := s.session(id); sess != nil && !seen[sess] {
				seen[sess] = true
				attach = append(attach, sess)
			}
		}
	} else if sess, _ := s.session(req.PreferredSessionID); sess != nil {
		attach = []*Session{sess}
	} else if len(s.sessions) > 0 {
		attach = []*Session{s.sessions[0]}
	}

	var attached, tickets []any
	var grants []proto.IssuedTicket
	for _, sess := range attach {
		s.attachLocked(sess, c)
		attached = append(attached, o("session", o("session_id", sess.ID, "label", sess.Label), "view", s.viewJSON(sess, c)))
		for _, w := range sess.Windows {
			for _, b := range w.blocks() {
				if b.term == nil {
					continue
				}
				for _, t := range req.DataTickets {
					if t.CreatorName != b.Creator {
						continue
					}
					tk := s.newTicket(c, sess, b.ID, t.DataRefID, t.Subprotocol)
					ent := o("session_id", sess.ID, "block_id", b.ID, "data_ref_id", t.DataRefID)
					if t.Subprotocol != "" {
						ent = append(ent, o("subprotocol", t.Subprotocol)...)
					}
					if tk.report {
						grants = append(grants, tk.grant(ticketLifetime.Milliseconds()))
					}
					tickets = append(tickets, append(ent, o("ticket", tk.value, "expires_in_ms", ticketLifetime.Milliseconds())...))
				}
			}
		}
	}

	out := o("client_id", c.id, "server_status", status, "attach_all", o("sessions", list))
	if req.AttachSessionIDs != nil {
		out = append(out, o("selected_session", nil)...)
		if len(attached) > 0 {
			out = append(out, o("attached_sessions", attached)...)
		}
	} else if len(attached) > 0 {
		out = append(out, o("selected_session", attached[0])...)
	} else {
		out = append(out, o("selected_session", nil)...)
	}
	if len(tickets) > 0 {
		out = append(out, o("data_tickets", tickets)...)
		if len(grants) > 0 {
			return ticketResponse{out, grants}, nil
		}
	}
	return out, nil
}

// mSessionDetach ends the connection's attachment to a session
// (TREE-BOOT-005). Detaching from a session it is not attached to, or that
// does not exist, does nothing.
func (s *Server) mSessionDetach(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.SessionID == "" {
		return nil, proto.Errorf("bad_request", "session_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, _ := s.session(req.SessionID); sess != nil && sess.clients[c] {
		c.cancelQuestions(sess.ID)
		for _, b := range sess.allBlocks() {
			if b.remote != nil {
				b.remote.dropStreams(c)
			}
			b.term.dropClient(c) // its rex.data.terminal.v1 streams end (DATA-TERM-007)
		}
		delete(sess.clients, c)
		if s.mesh != nil && !s.guestIssuerLocked(c) {
			s.mesh.Detach(c.id)
		}
		s.releaseOwned(sess, c, "disconnect")
		s.freeUndoIn(c, sess) // TREE-UNDO-003
		s.emit(sess, "client_disconnected", o("client_id", c.id, "principal", c.principal))
	}
	return o(), nil
}

// attachLocked attaches c to sess, announcing it the first time
// (TREE-ATTACH-003). Called with s.mu held.
func (s *Server) attachLocked(sess *Session, c *conn) {
	if !sess.clients[c] {
		sess.clients[c] = true
		s.emit(sess, "client_connected", o("client_id", c.id, "principal", c.principal, "connected_at", c.connected.Format("2006-01-02T15:04:05.999999Z07:00")))
	}
}
