// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The tree's default size limits (TREE-CAP-001..003), the reference's. The
// limits.* settings change them (CFG-SET-004). Variables only so that tests
// can lower them.
var (
	maxSessions = 64 // sessions per server
	maxWindows  = 64 // windows per session
	maxPanes    = 64 // blocks placed in one window
)

// limit returns the limit the configuration last read successfully sets
// with key (limits.sessions, limits.windows or limits.panes), else def.
// The last line setting it wins.
func (s *Server) limit(key string, def int) int {
	n := def
	if good, _, _ := s.configState().snapshot(); good != nil {
		for _, st := range good.Settings {
			if st.Key != key {
				continue
			}
			// rex.set checked it is a whole number (CFG-SET-004).
			switch v := st.Value.(type) {
			case json.Number:
				if i, err := v.Int64(); err == nil {
					n = int(i)
				}
			case float64:
				n = int(v)
			case int:
				n = v
			}
		}
	}
	return n
}

func (s *Server) sessionLimit() int { return s.limit("limits.sessions", maxSessions) }
func (s *Server) windowLimit() int  { return s.limit("limits.windows", maxWindows) }
func (s *Server) paneLimit() int    { return s.limit("limits.panes", maxPanes) }

// errSessionCap is the refusal of a session.create beyond max sessions.
func errSessionCap(max int) *proto.Error {
	return proto.Errorf("conflict", "server already has its maximum of %d sessions; destroy one before creating another", max)
}

// errWindowCap is the refusal of a window beyond maxWindows; what says how
// the window would arrive ("opening another", "moving another in").
func errWindowCap(max int, what string) *proto.Error {
	return proto.Errorf("conflict", "limit reached: the session already has its maximum of %d windows; close one before %s", max, what)
}

// errPaneCap is the refusal of a layout change that would leave window
// windowID with n panes, more than max.
func errPaneCap(windowID string, n, max int) *proto.Error {
	return proto.Errorf("conflict", "limit reached: window %s would have %d panes, more than its maximum of %d; close a pane or use another window", windowID, n, max)
}

// prefixed puts where (such as "initial_windows[3]") before an error's
// message.
func prefixed(where string, e *proto.Error) *proto.Error {
	return &proto.Error{Code: e.Code, Status: e.Status, Message: fmt.Sprintf("%s: %s", where, e.Message)}
}

// count is how many blocks a layout request makes. A missing layout makes
// one.
func (r *layoutReq) count() int {
	switch {
	case r == nil || r.Block != nil || r.Split == nil:
		return 1
	default:
		return r.Split.Before.count() + r.Split.After.count()
	}
}

// The server cap includes detached and still-undoable blocks. A layout
// may release the tree lock to wait for a remote server or a plugin.
// Reserve the entire request before building its first block. The caller
// releases the reservation under the same lock on commit or rollback.
const serverBlockLimit = 1024

func (s *Server) reserveBlocks(n int) *proto.Error {
	if n <= 0 {
		return nil
	}
	used := s.reservedBlocks + len(s.heldBlocks())
	for _, session := range s.sessions {
		used += len(session.allBlocks())
	}
	if n > serverBlockLimit-used {
		return proto.Errorf("conflict", "limit reached: the server can hold at most %d blocks", serverBlockLimit)
	}
	s.reservedBlocks += n
	return nil
}
