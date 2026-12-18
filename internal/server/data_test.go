// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func readUntil(t *testing.T, d *clientcore.DataConn, want string) (snapshot []byte, output []byte, exit *int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		f, err := d.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v (snapshot %q, output %q)", err, snapshot, output)
		}
		switch f.Kind {
		case proto.FrameSnapshot:
			snapshot = f.Data
		case proto.FrameOutput:
			output = append(output, f.Data...)
		case proto.FrameExit:
			code := f.ExitCode
			return snapshot, output, &code
		}
		if want != "" && bytes.Contains(output, []byte(want)) {
			return snapshot, output, nil
		}
	}
}

// covers: DATA-TICKET-001, DATA-HS-001, DATA-HS-002, DATA-TERM-002, ATTACH-RELAY-001
func TestDataStreamSnapshotInputOutput(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createDetached("data", cmdBlock("/bin/sh", "-c", "echo before; exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.OpenTerminal(ctx, sid, bid); err == nil {
		t.Fatal("data.connect without attach succeeded, want conflict")
	}
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "before") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Accept.Lifetime != 60000 || d.Accept.Nonce == 0 {
		t.Errorf("accept = %+v", d.Accept)
	}
	if err := d.Input(ctx, []byte("typed-text\n")); err != nil {
		t.Fatal(err)
	}
	snap, out, _ := readUntil(t, d, "typed-text")
	if !bytes.Contains(snap, []byte("before")) {
		t.Errorf("snapshot %q lacks earlier output", snap)
	}
	if bytes.Contains(out, []byte("before")) {
		t.Errorf("output %q repeats bytes already in the snapshot", out)
	}
}

// cvtEngine configures the cvt engine, which every build has and which
// cannot serve rex.data.terminal.v1 (DEV-005).
func cvtEngine(t *testing.T) func(*Config) {
	path := filepath.Join(shortDir(t), "init.lua")
	if err := os.WriteFile(path, []byte(`rex.set("terminal.engine", "cvt")`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(c *Config) { c.ConfigPath = path }
}

// covers: DATA-TICKET-002, DATA-HS-003, DATA-TERM-001
func TestDataStreamRejects(t *testing.T) {
	ts := startServer(t, cvtEngine(t))
	c := dial(t, ts)
	cr := c.createSession("data", cmdBlock("/bin/sh", "-c", "exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticket := func(sub string) string {
		var tk struct {
			Ticket string `json:"ticket"`
		}
		args := map[string]any{"session_id": sid, "block_id": bid, "data_ref_id": "terminal"}
		if sub != "" {
			args["subprotocol"] = sub
		}
		c.call("data.connect", args, &tk)
		return tk.Ticket
	}
	reason := func(err error) byte {
		var re *proto.RejectError
		if !errors.As(err, &re) {
			t.Fatalf("err = %v, want a REJECT", err)
		}
		return re.Reason
	}
	// A ticket works once.
	tk := ticket(proto.DataTerminalNemo)
	d, err := clientcore.DialData(ctx, ts.ep, tk, proto.DataTerminalNemo)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := clientcore.DialData(ctx, ts.ep, tk, proto.DataTerminalNemo); reason(err) != proto.RejectTicket {
		t.Error("reused ticket was not rejected with 0x01")
	}
	// A ticket bound to one subprotocol fails on another.
	if _, err := clientcore.DialData(ctx, ts.ep, ticket(proto.DataTerminalNemo), proto.DataTerminalRex); reason(err) != proto.RejectSubprotocol {
		t.Error("subprotocol mismatch was not rejected with 0x07")
	}
	// rex.data.terminal.v1 is refused by a block of the cvt engine
	// (DATA-TERM-001, DEV-005), with or without the ghostty build tag.
	if _, err := clientcore.DialData(ctx, ts.ep, ticket(""), proto.DataTerminalRex); reason(err) != proto.RejectSubprotocol {
		t.Error("rex.data.terminal.v1 was not refused with 0x07")
	}
	// Malformed data_ref_id.
	if pe := c.callErr("data.connect", map[string]any{"session_id": sid, "block_id": bid, "data_ref_id": "Bad Name"}); pe == nil || pe.Code != "bad_request" {
		t.Errorf("malformed data_ref_id = %+v", pe)
	}
}

// covers: ATTACH-EXIT-001, DATA-TERM-002
func TestDataStreamExit(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("data", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", "read x; echo got-$x; exit 5"},
		"exit":    map[string]any{"on_completion": false},
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_ = d.Input(ctx, []byte("ok\n"))
	_, out, exit := readUntil(t, d, "")
	if exit == nil || *exit != 5 {
		t.Fatalf("exit = %v, want 5", exit)
	}
	if !bytes.Contains(out, []byte("got-ok")) {
		t.Errorf("output before EXIT = %q", out)
	}
	// A later attach to the finished block gets the snapshot and EXIT at once.
	d2, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	snap, _, exit := readUntil(t, d2, "")
	if exit == nil || *exit != 5 || !bytes.Contains(snap, []byte("got-ok")) {
		t.Fatalf("late attach: exit %v, snapshot %q", exit, snap)
	}
}

// covers: TERM-RESIZE-001
func TestDataStreamResizeReachesProgram(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("winch", cmdBlock("/bin/sh", "-c", "while read x; do stty size; done"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Resize(ctx, 77, 33); err != nil {
		t.Fatal(err)
	}
	// The program sees the new size once the frame is handled; ask until it does.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "33 77") {
		if time.Now().After(deadline) {
			t.Fatalf("stty never reported 33 77; screen:\n%s", c.capture(sid, bid))
		}
		if err := d.Input(ctx, []byte("\n")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
