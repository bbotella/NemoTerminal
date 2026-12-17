// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The tree's size limits (TREE-CAP-001..003), the reference's. Variables
// only so that tests can lower them.
var (
	maxSessions = 64 // sessions per server
	maxWindows  = 64 // windows per session
	maxPanes    = 64 // blocks placed in one window
)

// errSessionCap is the refusal of a session.create beyond maxSessions.
func errSessionCap() *proto.Error {
	return proto.Errorf("conflict", "server already has its maximum of %d sessions; destroy one before creating another", maxSessions)
}

// errWindowCap is the refusal of a window beyond maxWindows; what says how
// the window would arrive ("opening another", "moving another in").
func errWindowCap(what string) *proto.Error {
	return proto.Errorf("conflict", "limit reached: the session already has its maximum of %d windows; close one before %s", maxWindows, what)
}

// errPaneCap is the refusal of a layout change that would leave window
// windowID with n panes, more than maxPanes.
func errPaneCap(windowID string, n int) *proto.Error {
	return proto.Errorf("conflict", "limit reached: window %s would have %d panes, more than its maximum of %d; close a pane or use another window", windowID, n, maxPanes)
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
