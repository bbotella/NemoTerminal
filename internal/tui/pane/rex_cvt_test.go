// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !ghostty

package pane_test

import (
	"errors"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/tui/pane"
	"github.com/bbotella/NemoTerminal/internal/vt"
)

// Without libghostty-vt a Rex server's pane cannot be read: the pane is
// lost, and says why.
//
// covers: TUI-RENDER-004
func TestPaneRexStreamNeedsGhostty(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", "exec cat")
	p := openWith(t, c, pane.Options{SessionID: sid, BlockID: bid, Cols: 40, Rows: 8, Protocol: pane.ProtocolRex})
	p.until(t, "the pane lost", func() bool { st, _, _ := p.State(); return st == pane.Lost })
	_, _, err := p.State()
	// A cvt block refuses the stream (DEV-005), so the error is the
	// handshake's here; the snapshot error is the one a Rex server gives.
	if err == nil {
		t.Fatal("no error")
	}
	if _, rerr := vt.RestoreNativeSnapshotWith(nil, vt.Options{}); !errors.Is(rerr, vt.ErrNoNativeSnapshots) {
		t.Errorf("%v", rerr)
	}
}
