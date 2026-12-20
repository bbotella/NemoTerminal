// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/ghostty"
	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ghosttyServer starts an in-process server on a private socket and returns
// globals pointing at it and a control connection to drive it. No REX_* or
// NEMO_* variable leaks in, so the user's own server is never reached; the
// Ghostty side is always a ghostty.Fake, so osascript never runs.
func ghosttyServer(t *testing.T) (*globals, *clientcore.Conn) {
	t.Helper()
	return ghosttyServerWith(t, nil)
}

// ghosttyServerWith is ghosttyServer with a change to the server's config.
func ghosttyServerWith(t *testing.T, mod func(dir string, cfg *server.Config)) (*globals, *clientcore.Conn) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") {
			t.Setenv(k, "")
		}
	}
	dir, err := os.MkdirTemp("/tmp", "ng-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	cfg := server.Config{
		Listen:   filepath.Join(dir, "s.sock"),
		StateDir: filepath.Join(dir, "state"),
		Version:  "test",
	}
	if mod != nil {
		mod(dir, &cfg)
	}
	srv, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("server did not stop")
		}
	})
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	c, err := clientcore.Dial(dctx, srv.Endpoint(), proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	g := &globals{server: srv.Endpoint().String(), timeout: 5 * time.Second, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	return g, c
}

func ghCall(t *testing.T, c *clientcore.Conn, method string, payload, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Call(ctx, method, payload, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

var sleeper = map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": []string{"/bin/sleep", "60"}}}}

// ghSession creates a session with one window of one block.
func ghSession(t *testing.T, c *clientcore.Conn) (sid, bid string) {
	t.Helper()
	var cr struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	ghCall(t, c, "session.create", map[string]any{"label": "g", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &cr)
	if len(cr.InitialWindows) != 1 || len(cr.InitialWindows[0].BlockIDs) != 1 {
		t.Fatalf("session.create = %+v", cr)
	}
	// The test acts on the session itself, so it attaches (TREE-ATTACH-001).
	ghCall(t, c, "session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	return cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
}

// waitCommand waits until the fake has run a command with the prefix.
func waitCommand(t *testing.T, f *ghostty.Fake, prefix string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range f.Commands() {
			if strings.HasPrefix(c, prefix) {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %q command; ran %v", prefix, f.Commands())
}

// covers: GHOSTTY-FOLLOW-001, GHOSTTY-MIRROR-001
func TestGhosttyOnce(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := ghSession(t, c)
	f := &ghostty.Fake{}
	var errb bytes.Buffer
	if err := runGhostty(context.Background(), &errb, g, sid, true, f); err != nil {
		t.Fatalf("runGhostty: %v (%s)", err, errb.String())
	}
	// The session's only window is the active one, so its tab is selected.
	if got, want := strings.Join(f.Commands(), ","), "version,window,select T1"; got != want {
		t.Fatalf("commands = %s, want %s", got, want)
	}
	script := f.Scripts()[1]
	for _, want := range []string{" -S " + g.server + " ", "attach -s " + sid + " -b " + bid} {
		if !strings.Contains(script, want) {
			t.Errorf("surface command lacks %q: %s", want, script)
		}
	}
}

// covers: GHOSTTY-FOLLOW-001, GHOSTTY-MIRROR-002, GHOSTTY-CLOSE-001
func TestGhosttyFollow(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := ghSession(t, c)
	f := &ghostty.Fake{}
	var errb bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runGhostty(context.Background(), &errb, g, sid, false, f) }()
	waitCommand(t, f, "window")

	// A new split on the server becomes a split in Ghostty.
	var ns struct {
		BlockIDs []string `json:"block_ids"`
	}
	ghCall(t, c, "session.new_split", map[string]any{"session_id": sid, "anchor_id": bid,
		"direction": "horizontal", "side": "after", "layout": sleeper}, &ns)
	waitCommand(t, f, "split S1 right")

	// Closing that block needs nothing from Ghostty beyond a listing and
	// focusing the block the session focuses next (GHOSTTY-FOCUS-001).
	n := len(f.Commands())
	ghCall(t, c, "block.close", map[string]any{"session_id": sid, "block_id": ns.BlockIDs[0]}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for len(f.Commands()) == n && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // let the sync finish
	// The bridge lists Ghostty, closes the ended surface (GHOSTTY-CLOSE-003)
	// and may focus the remaining one.
	// The focus of the split step can land late, as that step reads sizes
	// (GHOSTTY-RATIO-001).
	var got []string
	for _, cmd := range f.Commands()[n:] {
		if cmd != "focus S1" {
			got = append(got, cmd)
		}
	}
	if strings.Join(got, ",") != "list,close-ended S2" {
		t.Errorf("after block.close ran %v, want list,close-ended S2 (and maybe focus S1)", f.Commands()[n:])
	}

	// Destroying the session ends the bridge.
	ghCall(t, c, "session.destroy", map[string]any{"session_id": sid}, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runGhostty: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runGhostty did not return after session.destroy")
	}
	if errb.Len() != 0 {
		t.Errorf("stderr = %s", errb.String())
	}
}

// covers: GHOSTTY-FOLLOW-001
func TestGhosttyInterrupt(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, _ := ghSession(t, c)
	f := &ghostty.Fake{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runGhostty(ctx, &bytes.Buffer{}, g, sid, false, f) }()
	waitCommand(t, f, "window")
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runGhostty: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runGhostty did not return after the interrupt")
	}
}

// cutProxy forwards a unix socket to the server's and can cut every
// connection through it, as a lost network would.
type cutProxy struct {
	mu    sync.Mutex
	conns []net.Conn
}

func newCutProxy(t *testing.T, target string) (*cutProxy, string) {
	t.Helper()
	path := filepath.Join(filepath.Dir(target), "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	p := &cutProxy{}
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("unix", target)
			if err != nil {
				in.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, in, out)
			p.mu.Unlock()
			go func() { io.Copy(out, in); out.Close() }()
			go func() { io.Copy(in, out); in.Close() }()
		}
	}()
	t.Cleanup(p.cut)
	return p, path
}

func (p *cutProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

// The bridge survives a dropped connection: it comes back and goes on
// mirroring the session.
//
// covers: GHOSTTY-FOLLOW-002
func TestGhosttyReconnects(t *testing.T) {
	var sock string
	g, c := ghosttyServerWith(t, func(dir string, cfg *server.Config) { sock = cfg.Listen })
	sid, bid := ghSession(t, c)
	p, psock := newCutProxy(t, sock)
	g.server = psock
	f := &ghostty.Fake{}
	var errb syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runGhostty(ctx, &errb, g, sid, false, f) }()
	waitCommand(t, f, "window")

	p.cut()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(errb.String(), "reconnected") {
		if time.Now().After(deadline) {
			t.Fatalf("no reconnect; stderr: %s", errb.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Changes after the drop still reach Ghostty.
	ghCall(t, c, "session.new_split", map[string]any{"session_id": sid, "anchor_id": bid,
		"direction": "horizontal", "side": "after", "layout": sleeper}, nil)
	waitCommand(t, f, "split S1 right")
	select {
	case err := <-done:
		t.Fatalf("the bridge ended: %v", err)
	default:
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
