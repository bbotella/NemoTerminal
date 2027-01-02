// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Detached blocks (TREE-DETACHED-001, TREE-DETACHED-002): blocks that belong
// to a session but to none of its windows. session.new_block creates them;
// session.move_block places one in a window.

func (s *Server) mNewBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Host      *string         `json:"host"`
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
	if err := s.reserveBlocks(1); err != nil {
		return nil, err
	}
	defer func() { s.reservedBlocks-- }()
	b, perr := s.newPlacedBlock(c, sess, req.Host, req.Flavor, req.Label, req.Options, true)
	if perr != nil {
		return nil, perr
	}
	sess.Detached = append(sess.Detached, b)
	s.announceBlocks(sess, c, []*Block{b})
	s.requestSave()
	// No view changes: the reply carries the current revision.
	return o("block_id", b.ID, "revision", sess.Revision), nil
}

// ShellOptions is TerminalOptions under the name the reference's decoding
// errors give (TREE-M-LAYOUT-001).
type ShellOptions TerminalOptions

// newBlockOf makes a block of any flavor, for session.new_block (detached)
// or for a layout: the two make the same blocks (TREE-FLAVOR-001). Called
// with s.mu held.
func (s *Server) newBlockOf(c *conn, sess *Session, flavor, label string, raw json.RawMessage, detached bool) (*Block, *proto.Error) {
	given := len(raw) > 0 && string(raw) != "null"
	b := &Block{ID: proto.NewID("block"), Label: label, Flavor: flavor, created: time.Now()}
	switch flavor {
	case MicrophoneFlavor, SpeakerFlavor:
		if given {
			var opts map[string]any
			if json.Unmarshal(raw, &opts) != nil || len(opts) > 0 {
				return nil, proto.Errorf("bad_request", "no options for audio blocks")
			}
		}
		newAudioBlock(b)
	case BrowserFlavor, ViewerFlavor:
		if s.cfg.NoFS {
			return nil, proto.Errorf("refused", "file access is disabled")
		}
		if err := s.filePanel(b, raw); err != nil {
			return nil, creationError(flavor, err)
		}
	case FSFlavor: // FS-BLOCK-001
		if s.cfg.NoFS {
			return nil, proto.Errorf("refused", "file access is disabled")
		}
		f, err := newFSBlock(raw)
		if err != nil {
			return nil, creationError(flavor, err)
		}
		// Not saved: a copy does not outlive its server (FS-BLOCK-002).
		b.Creator, b.fs, b.ephemeral = FSCreator, f, true
	case TunnelDial, TunnelListen: // FWD-BLOCK-001
		t, perr := s.newTunnel(flavor, raw, sess.ID)
		if perr != nil {
			return nil, perr
		}
		b.Creator, b.tun = TunnelCreator, t
		if b.Label == "" {
			b.Label = strings.TrimPrefix(flavor, TunnelCreator+".")
		}
		t.start(b)
		s.newPanel(b, &tunnelPanel{tun: t})
	case OnboardingFlavor: // ONBOARD-BLOCK-001
		ob, err := newOnboarding(raw)
		if err != nil {
			return nil, creationError(flavor, err)
		}
		b.Creator, b.ob = OnboardingCreator, ob
	case TerminalShellFlavor:
		var opts ShellOptions
		if given {
			if err := json.Unmarshal(raw, &opts); err != nil {
				return nil, creationError(flavor, fmt.Errorf("decoding flavor options: %v", err))
			}
		}
		b.Creator = TerminalCreator
		b.ephemeral = detached && opts.Ephemeral // only session.new_block takes it (TREE-DETACHED-003)
		if b.Label == "" {
			b.Label = "shell" // TREE-LABEL-001
		}
		if err := s.startTerminal(b, sess, TerminalOptions(opts)); err != nil {
			return nil, creationError(flavor, err)
		}
	default:
		if ext := s.programIndex().flavors[flavor]; ext != nil {
			if e := s.newExternal(c, sess, b, ext, raw); e != nil {
				return nil, e
			}
			break
		}
		d := s.findType(flavor)
		if d == nil {
			return nil, flavorErr(flavor)
		}
		if err := d.Validate(raw); err != nil {
			return nil, creationError(flavor, err)
		}
		s.newLuaPanel(b, sess.ID, d, raw, nil)
	}
	if b.Label == "" {
		b.Label = strings.TrimPrefix(flavor, b.Creator+".")
	}
	return b, nil
}
