// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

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
