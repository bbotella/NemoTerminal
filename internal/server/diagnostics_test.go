// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"testing"
)

// covers: SRV-DIAG-001
func TestDiagnostics(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.createSession("metrics", cmdBlock("/bin/sleep", "60"))
	c.createSession("metrics2", cmdBlock("/bin/sleep", "60"))
	var d struct {
		PID       int
		Counts    struct{ Sessions, Windows, Blocks, Clients, Attachments int }
		Runtime   struct{ Goroutines int }
		Terminals *struct {
			Live int
			Top  []any
		}
		Sessions   *struct{ Top []any }
		Goroutines *struct{ Top []any }
		Metrics    map[string]any `json:"runtime_metrics"`
	}
	c.call("server.diagnostics", o(), &d)
	if d.PID != os.Getpid() || d.Runtime.Goroutines == 0 || d.Counts.Sessions != 2 || d.Counts.Blocks != 2 || d.Terminals != nil || d.Metrics != nil {
		t.Fatalf("default diagnostics: %+v", d)
	}
	c.call("server.diagnostics", o("include", []string{"terminals", "sessions", "clients", "goroutines", "unknown", "runtime_metrics"}, "top", 1, "collect", true), &d)
	if d.Terminals == nil || d.Terminals.Live != 2 || len(d.Terminals.Top) != 1 || d.Sessions == nil || len(d.Sessions.Top) != 1 || d.Goroutines == nil || len(d.Goroutines.Top) != 1 || len(d.Metrics) == 0 {
		t.Fatal("failed to sample optional sections")
	}
}

// covers: TREE-TOTAL-001, SRV-DIAG-001
func TestServerBlockCapacity(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid := c.createSession("capacity", cmdBlock("/bin/cat")).SessionID
	// Simulate other requests still waiting on remote calls. One slot
	// remains after the local session's initial terminal.
	ts.srv.mu.Lock()
	ts.srv.reservedBlocks = serverBlockLimit - 2
	ts.srv.mu.Unlock()
	defer func() {
		ts.srv.mu.Lock()
		defer ts.srv.mu.Unlock()
		if n := ts.srv.reservedBlocks; n != serverBlockLimit-2 {
			t.Errorf("reservations=%d", n)
		}
		ts.srv.reservedBlocks = 0
	}()
	layout := o("layout", o("block", o("flavor", BrowserFlavor)))
	if e := c.callErr("session.create", o("initial_windows", []any{layout, layout})); e == nil || e.Code != "conflict" {
		t.Fatalf("multi-window request over the limit: %v", e)
	}
	if e := c.callErr("session.new_block", o("session_id", sid, "flavor", "org.example.missing")); e == nil || e.Code != "not_found" {
		t.Fatalf("invalid flavor: %v", e)
	}
	var made struct {
		ID string `json:"block_id"`
	}
	makeBlock := o("session_id", sid, "flavor", BrowserFlavor)
	c.call("session.new_block", makeBlock, &made)
	if e := c.callErr("session.new_block", makeBlock); e == nil || e.Code != "conflict" {
		t.Fatalf("detached over limit: %v", e)
	}
	if e := c.callErr("session.new_window", o("session_id", sid, "layout", cmdBlock("/bin/cat"))); e == nil || e.Code != "conflict" {
		t.Fatalf("new window over limit: %v", e)
	}
	var d struct {
		Counts struct {
			ByCreator map[string]int `json:"blocks_by_creator"`
		}
		Limits   struct{ Blocks int }
		Clients  struct{ Top []struct{ Sessions int } }
		Sessions struct{ Top []struct{ Clients int } }
	}
	c.call("server.diagnostics", o("include", []string{"clients", "sessions"}), &d)
	n := d.Counts.ByCreator
	if d.Limits.Blocks != 1024 || n[TerminalCreator] != 1 || n[FSCreator] != 1 ||
		len(d.Clients.Top) != 1 || d.Clients.Top[0].Sessions != 1 ||
		len(d.Sessions.Top) != 1 || d.Sessions.Top[0].Clients != 1 {
		t.Fatalf("counts: %+v", d)
	}
	c.call("block.close", o("session_id", sid, "block_id", made.ID), nil)
	c.call("session.new_block", makeBlock, nil)
}
