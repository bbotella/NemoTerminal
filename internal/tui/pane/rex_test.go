// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package pane_test

import (
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/tui/pane"
)

// A pane of a Rex server's block: rex.data.terminal.v1, a native
// snapshot then output and events, typing and sizes through block.method.
// The nemo server serves the same stream for libghostty-vt blocks.
//
// covers: TUI-RENDER-004
func TestPaneRexStream(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", `printf 'before\033]0;rex title\007\r\n'; read x; echo "got $x"; printf '\a'; exit 7`)
	p := openWith(t, c, pane.Options{SessionID: sid, BlockID: bid, Cols: 50, Rows: 10, Protocol: pane.ProtocolRex})
	// What was written before the stream opened comes in the snapshot.
	p.until(t, "the snapshot", func() bool { return strings.Contains(p.screen(), "before") })
	p.until(t, "the title", func() bool { return p.Title() == "rex title" })
	if st, _, _ := p.State(); st != pane.Live {
		t.Fatalf("state %v", st)
	}
	// The block takes the pane's size, through block.method resize.
	var sz struct {
		Columns int `json:"columns"`
		Rows    int `json:"rows"`
	}
	p.until(t, "the size", func() bool {
		call(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &sz)
		return sz.Columns == 50 && sz.Rows == 10
	})
	if err := p.Input([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	p.until(t, "the reply", func() bool { return strings.Contains(p.screen(), "got hi") })
	p.until(t, "the exit", func() bool { st, _, _ := p.State(); return st == pane.Exited })
	if _, code, _ := p.State(); code != 7 {
		t.Errorf("exit code %d", code)
	}
	if !p.saw(pane.Bell) {
		t.Error("no bell")
	}
	if strings.Contains(p.screen(), "rex1") {
		t.Errorf("an event reached the screen:\n%s", p.screen())
	}
}

// A pane with no place on screen follows the block's size from the
// stream's resize events.
//
// covers: TUI-RENDER-004
func TestPaneRexStreamFollowsSize(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", "echo up; exec cat")
	p := openWith(t, c, pane.Options{SessionID: sid, BlockID: bid, Unsized: true, Protocol: pane.ProtocolRex})
	p.until(t, "the snapshot", func() bool { return strings.Contains(p.screen(), "up") })
	call(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize",
		"args": map[string]any{"columns": 33, "rows": 7}}, nil)
	p.until(t, "the new size", func() bool { cols, rows := p.Size(); return cols == 33 && rows == 7 })
}
