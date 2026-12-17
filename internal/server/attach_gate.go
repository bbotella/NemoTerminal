// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// attachRequired are the methods that act on, or read, one session named by
// session_id: a connection must be attached to that session to call them
// (TREE-ATTACH-001). Methods nemo does not implement yet are listed too, so
// that a caller learns it must attach before it learns they are missing.
var attachRequired = map[string]bool{
	"session.view":                  true,
	"session.list_clients":          true,
	"session.list_blocks":           true,
	"session.describe_block":        true,
	"session.help":                  true,
	"session.new_window":            true,
	"session.new_split":             true,
	"session.new_block":             true,
	"session.new_layer":             true,
	"session.focus_window":          true,
	"session.focus_block":           true,
	"session.focus_direction":       true,
	"session.focus_next_pane":       true,
	"session.focus_previous_pane":   true,
	"session.focus_next_window":     true,
	"session.focus_previous_window": true,
	"session.zoom_block":            true,
	"session.set_label":             true,
	"session.set_window_label":      true,
	"session.set_block_label":       true,
	"session.set_layer_state":       true,
	"session.close_window":          true,
	"session.close_layer":           true,
	"session.raise_layer":           true,
	"session.lower_layer":           true,
	"session.resize_layer":          true,
	"session.float_block":           true,
	"session.detach_block":          true,
	"session.own_block":             true,
	"session.disown_block":          true,
	"session.move_block":            true,
	"session.swap_blocks":           true,
	"session.resize_pane":           true,
	"session.move_window":           true,
	"session.transfer_window":       true,
	"session.move":                  true,
	"session.destroy":               true,
	"block.close":                   true,
	"block.method":                  true,
	"block.event":                   true,
	"data.connect":                  true,
	"client.key":                    true,
	"focus_history.reverse":         true,
}

// checkAttached refuses a request whose session_id names a session the
// connection is not attached to (TREE-ATTACH-001). It runs before the method
// reads the rest of its payload (TREE-ATTACH-002): a payload whose
// session_id cannot be read, or that names no session, is left to the
// method, and a session that does not exist is session_not_found. A request
// without a connection is not checked.
func (s *Server) checkAttached(c *conn, payload json.RawMessage) *proto.Error {
	if c == nil || len(payload) == 0 {
		return nil
	}
	var req struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(payload, &req) != nil || req.SessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return perr
	}
	return attachedErr(c, sess)
}

// attachedErr is the conflict a connection gets for a session it is not
// attached to, or nil. A connection that called session.attach_all counts
// as attached to every session, those created later included, until it
// closes (TREE-ATTACH-003). Called with s.mu held.
func attachedErr(c *conn, sess *Session) *proto.Error {
	if c == nil || sess.clients[c] || c.watch != "" {
		return nil
	}
	return proto.Errorf("conflict", "stream is not attached to session %s", sess.ID)
}
