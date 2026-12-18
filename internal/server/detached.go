// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Detached blocks (TREE-DETACHED-001, TREE-DETACHED-002): blocks that belong
// to a session but to none of its windows. session.new_block creates them;
// session.move_block places one in a window.

func (s *Server) mNewBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string          `json:"session_id"`
		Flavor    string          `json:"flavor"`
		Label     string          `json:"label"`
		Options   json.RawMessage `json:"options"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Flavor == "" {
		return nil, proto.Errorf("bad_request", "input: validating: flavor is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	var b *Block
	switch req.Flavor {
	case FSFlavor: // FS-BLOCK-001
		f, err := newFSBlock(req.Options)
		if err != nil {
			return nil, creationError(req.Flavor, err)
		}
		label := req.Label
		if label == "" {
			label = "fs"
		}
		// Not saved: a copy does not outlive its server (FS-BLOCK-002).
		b = &Block{ID: proto.NewID("block"), Label: label, Creator: FSCreator, Flavor: req.Flavor, created: time.Now(), ephemeral: true, fs: f}
	case TunnelDial, TunnelListen: // FWD-BLOCK-001
		t, perr := s.newTunnel(req.Flavor, req.Options, sess.ID)
		if perr != nil {
			return nil, perr
		}
		label := req.Label
		if label == "" {
			label = strings.TrimPrefix(req.Flavor, TunnelCreator+".")
		}
		b = &Block{ID: proto.NewID("block"), Label: label, Creator: TunnelCreator, Flavor: req.Flavor, created: time.Now(), tun: t}
		t.start(b)
	case TerminalShellFlavor:
		var opts TerminalOptions
		if len(req.Options) > 0 && string(req.Options) != "null" {
			if err := decode(req.Options, &opts); err != nil {
				return nil, err
			}
		}
		label := req.Label
		if label == "" {
			label = "shell" // TREE-LABEL-001
		}
		b = &Block{ID: proto.NewID("block"), Label: label, Creator: TerminalCreator, Flavor: req.Flavor, created: time.Now(), ephemeral: opts.Ephemeral}
		if err := s.startTerminal(b, sess, opts); err != nil {
			return nil, creationError(req.Flavor, err)
		}
	default:
		return nil, flavorErr(req.Flavor)
	}
	sess.Detached = append(sess.Detached, b)
	s.announceBlocks(sess, c, []*Block{b})
	s.requestSave()
	// No view changes: the reply carries the current revision.
	return o("block_id", b.ID, "revision", sess.Revision), nil
}
