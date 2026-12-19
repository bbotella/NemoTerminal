// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The tests import the server, which clientcore itself never does
// (TestArchBoundary checks the package, not its tests).

type testServer struct {
	dir    string
	ep     clientcore.Endpoint
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
}

func startServer(t *testing.T, dir string) *testServer {
	t.Helper()
	srv, err := server.New(server.Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"), Restore: true, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{dir: dir, ep: srv.Endpoint(), cancel: cancel, done: make(chan error, 1)}
	go func() { ts.done <- srv.Serve(ctx) }()
	t.Cleanup(ts.stop)
	return ts
}

func (ts *testServer) stop() {
	ts.once.Do(func() {
		ts.cancel()
		select {
		case <-ts.done:
		case <-time.After(6 * time.Second):
		}
	})
}

func newDir(t *testing.T) string {
	t.Helper()
	// Short, so the socket path fits.
	dir, err := os.MkdirTemp("/tmp", "nf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	return dir
}

func dial(t *testing.T, ep clientcore.Endpoint) *clientcore.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, ep, proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func call(t *testing.T, c *clientcore.Conn, method string, payload, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, method, payload, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

var sleeper = map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": []string{"/bin/sleep", "60"}}}}

func newSession(t *testing.T, c *clientcore.Conn) string {
	t.Helper()
	var out struct {
		SessionID string `json:"session_id"`
	}
	call(t, c, "session.create", map[string]any{"label": "follow", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &out)
	call(t, c, "session.attach", map[string]any{"session_id": out.SessionID}, nil)
	return out.SessionID
}

// waitFor reads updates until ok accepts one.
func waitFor(t *testing.T, f *clientcore.Follower, what string, ok func(clientcore.SessionState) bool) clientcore.SessionState {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case st, open := <-f.Updates():
			if !open {
				st = f.State()
				if ok(st) {
					return st
				}
				t.Fatalf("waiting for %s: the follower ended: %+v", what, st)
			}
			if ok(st) {
				return st
			}
		case <-timeout:
			t.Fatalf("waiting for %s: last state %+v", what, f.State())
		}
	}
}

func follow(t *testing.T, c *clientcore.Conn, sid string) *clientcore.Follower {
	t.Helper()
	f, err := clientcore.Follow(context.Background(), c, sid, clientcore.FollowOptions{Timeout: 5 * time.Second, RetryMin: 20 * time.Millisecond, RetryMax: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// covers: TUI-OPEN-003
func TestFollowerFollows(t *testing.T) {
	ts := startServer(t, newDir(t))
	other := dial(t, ts.ep)
	defer other.Close()
	sid := newSession(t, other)
	f := follow(t, dial(t, ts.ep), sid)

	st := f.State()
	if st.Status != clientcore.Following || st.View == nil || len(st.View.Windows) != 1 || len(st.Blocks) != 1 || st.Epoch != 1 || st.Conn == nil {
		t.Fatalf("first state: %+v", st)
	}
	rev := st.View.Revision

	// Another client opens a window: the follower sees the view and the
	// new block.
	call(t, other, "session.new_window", map[string]any{"session_id": sid, "layout": sleeper}, nil)
	st = waitFor(t, f, "the new window", func(s clientcore.SessionState) bool {
		return s.View != nil && len(s.View.Windows) == 2 && len(s.Blocks) == 2
	})
	if st.View.Revision <= rev {
		t.Errorf("revision %d after %d", st.View.Revision, rev)
	}
}

// covers: TUI-OPEN-003
func TestFollowerReconnects(t *testing.T) {
	ts := startServer(t, newDir(t))
	c := dial(t, ts.ep)
	sid := newSession(t, c)
	f := follow(t, c, sid)
	id := c.Welcome.Client.ID

	// The connection drops: the follower takes the same client back.
	clientcore.DropForTest(c)
	st := waitFor(t, f, "the reconnection", func(s clientcore.SessionState) bool { return s.Epoch == 2 && s.Status == clientcore.Following })
	if !st.Resumed || st.Conn.Welcome.Client.ID != id {
		t.Errorf("reconnected as client %s (resumed %v), want %s taken back", st.Conn.Welcome.Client.ID, st.Resumed, id)
	}
	if st.View == nil || len(st.Blocks) != 1 {
		t.Errorf("state after reconnecting: %+v", st)
	}
	// And it still follows.
	call(t, st.Conn, "session.new_window", map[string]any{"session_id": sid, "layout": sleeper}, nil)
	waitFor(t, f, "the new window", func(s clientcore.SessionState) bool { return s.View != nil && len(s.View.Windows) == 2 })
}

// While the server is away the follower keeps the last state and retries;
// a new server with the same saved state gets it back.
//
// covers: TUI-OPEN-003
func TestFollowerOutlivesServer(t *testing.T) {
	dir := newDir(t)
	ts := startServer(t, dir)
	c := dial(t, ts.ep)
	sid := newSession(t, c)
	f := follow(t, c, sid)
	ts.stop()
	st := waitFor(t, f, "reconnecting", func(s clientcore.SessionState) bool { return s.Status == clientcore.Reconnecting })
	if st.View == nil || st.Err == nil || st.Conn != nil {
		t.Errorf("reconnecting state: %+v", st)
	}
	startServer(t, dir)
	st = waitFor(t, f, "the new server", func(s clientcore.SessionState) bool { return s.Status == clientcore.Following })
	if st.Epoch != 2 || st.View == nil || len(st.View.Windows) != 1 {
		t.Errorf("state with the new server: %+v", st)
	}
}

// covers: TUI-OPEN-003
func TestFollowerEnds(t *testing.T) {
	ts := startServer(t, newDir(t))
	other := dial(t, ts.ep)
	defer other.Close()
	sid := newSession(t, other)
	f := follow(t, dial(t, ts.ep), sid)
	call(t, other, "session.destroy", map[string]any{"session_id": sid}, nil)
	st := waitFor(t, f, "the end", func(s clientcore.SessionState) bool { return s.Status == clientcore.Ended })
	if !errors.Is(st.Err, clientcore.ErrSessionGone) {
		t.Errorf("ended with %v, want ErrSessionGone", st.Err)
	}
	for range f.Updates() {
	}

	// A session that does not exist cannot be followed.
	if _, err := clientcore.Follow(context.Background(), dial(t, ts.ep), sid, clientcore.FollowOptions{}); !errors.Is(err, clientcore.ErrSessionGone) {
		t.Errorf("following a destroyed session: %v", err)
	}

	// Close ends a follower without an error.
	sid = newSession(t, other)
	f = follow(t, dial(t, ts.ep), sid)
	f.Close()
	if st := f.State(); st.Status != clientcore.Ended || st.Err != nil || st.Conn != nil {
		t.Errorf("after Close: %+v", st)
	}
}

// covers: TUI-LAYOUT-005
func TestFollowerSwitches(t *testing.T) {
	ts := startServer(t, newDir(t))
	other := dial(t, ts.ep)
	defer other.Close()
	a, b := newSession(t, other), newSession(t, other)
	call(t, other, "session.new_window", map[string]any{"session_id": b, "layout": sleeper}, nil)
	f := follow(t, dial(t, ts.ep), a)
	if st := f.State(); st.SessionID != a {
		t.Fatalf("following %q, want %q", st.SessionID, a)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.Switch(ctx, b); err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, f, "session b", func(s clientcore.SessionState) bool { return s.SessionID == b })
	if st.View == nil || st.View.SessionID != b || len(st.View.Windows) != 2 || len(st.Blocks) != 2 || st.Epoch != 1 {
		t.Errorf("after the switch: %+v", st)
	}
	// It follows b now, and a's changes no longer reach it.
	call(t, other, "session.new_window", map[string]any{"session_id": b, "layout": sleeper}, nil)
	waitFor(t, f, "b's new window", func(s clientcore.SessionState) bool { return s.View != nil && len(s.View.Windows) == 3 })
	// Destroying a does not end it.
	call(t, other, "session.destroy", map[string]any{"session_id": a}, nil)
	call(t, other, "session.new_window", map[string]any{"session_id": b, "layout": sleeper}, nil)
	waitFor(t, f, "b's next window", func(s clientcore.SessionState) bool { return s.View != nil && len(s.View.Windows) == 4 })
	if st := f.State(); st.Status != clientcore.Following {
		t.Errorf("ended with the session it left: %+v", st)
	}
	// A session that is not there leaves it where it was.
	if err := f.Switch(ctx, "session:01a28000-0000-7000-8000-000000000000"); err == nil {
		t.Error("switched to a session that does not exist")
	}
	if st := f.State(); st.SessionID != b || st.Status != clientcore.Following {
		t.Errorf("after a failed switch: %+v", st)
	}
	f.Close()
	if err := f.Switch(ctx, a); err != clientcore.ErrFollowerClosed {
		t.Errorf("Switch after Close: %v", err)
	}
}
