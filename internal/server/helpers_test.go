// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

func testTempRoot() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp"
}

// TestMain isolates the tests from any real server: REX_* and NEMO_* are
// cleared (children inherit the test's environment), HOME is a throwaway
// directory and SHELL is /bin/sh.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" {
			os.Unsetenv(k)
		}
	}
	home, err := os.MkdirTemp(testTempRoot(), "ns-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		os.Setenv("USERPROFILE", home)
		os.Setenv("LOCALAPPDATA", home)
		os.Setenv("APPDATA", home)
		os.Setenv("NEMO_RUNTIME_DIR", filepath.Join(home, "run"))
	}
	os.Setenv("SHELL", "/bin/sh")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// testServer is a server running in-process on a private socket.
type testServer struct {
	srv  *Server
	dir  string
	ep   clientcore.Endpoint
	done chan error
}

// shortDir returns a fresh directory short enough for a socket path
// (104-byte limit on macOS).
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(testTempRoot(), "ns-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startServer(t *testing.T, mod func(*Config)) *testServer {
	t.Helper()
	dir := shortDir(t)
	cfg := Config{
		Listen:   filepath.Join(dir, "s.sock"),
		StateDir: filepath.Join(dir, "state"),
		Version:  "test",
	}
	if mod != nil {
		mod(&cfg)
	}
	if runtime.GOOS == "windows" {
		cfg.Listen = localipc.Address(dir)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{srv: srv, dir: dir, ep: srv.Endpoint(), done: make(chan error, 1)}
	go func() { ts.done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		// Stop through the context so that Stop runs after Serve set up
		// its HTTP server.
		cancel()
		select {
		case <-ts.done:
		case <-time.After(6 * time.Second):
			t.Error("Serve did not return after the context was cancelled")
		}
	})
	return ts
}

// waitDone waits for Serve to return.
func (ts *testServer) waitDone(t *testing.T, d time.Duration) error {
	t.Helper()
	select {
	case err := <-ts.done:
		ts.done <- err // keep it for the cleanup
		return err
	case <-time.After(d):
		t.Fatalf("server did not stop within %v", d)
		return nil
	}
}

func testInfo() proto.ClientInfo {
	return proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"}
}

// evConn is a clientcore connection that keeps the events it has read.
type evConn struct {
	*clientcore.Conn
	t *testing.T
}

func dial(t *testing.T, ts *testServer) *evConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, ts.ep, testInfo())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &evConn{Conn: c, t: t}
}

// call makes a request that must succeed and decodes its payload.
func (c *evConn) call(method string, payload any, out any) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Call(ctx, method, payload, out); err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
}

// callErr makes a request that must fail with a protocol error.
func (c *evConn) callErr(method string, payload any) *proto.Error {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.Call(ctx, method, payload, nil)
	pe, ok := err.(*proto.Error)
	if !ok {
		c.t.Fatalf("%s: want a protocol error, got %v", method, err)
	}
	return pe
}

// event is a decoded event.
type event struct {
	Seq       int64
	Outer     string // payload.type: session_event, session_destroyed, …
	SessionID string
	Type      string // inner event type for session_event, else Outer
	Name      string // block_event name
	BlockID   string // block_event block_id
	Payload   json.RawMessage
	Raw       json.RawMessage
}

func decodeEvent(seq int64, raw json.RawMessage) event {
	var outer struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	_ = json.Unmarshal(raw, &outer)
	ev := event{Seq: seq, Outer: outer.Type, Type: outer.Type, Payload: outer.Payload, Raw: raw}
	var sp struct {
		SessionID string `json:"session_id"`
		Event     *struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	_ = json.Unmarshal(outer.Payload, &sp)
	ev.SessionID = sp.SessionID
	if outer.Type == "session_event" && sp.Event != nil {
		ev.Type, ev.Payload = sp.Event.Type, sp.Event.Payload
		if ev.Type == "block_event" {
			var be struct {
				BlockID string          `json:"block_id"`
				Name    string          `json:"name"`
				Payload json.RawMessage `json:"payload"`
			}
			_ = json.Unmarshal(ev.Payload, &be)
			ev.Name, ev.BlockID = be.Name, be.BlockID
		}
	}
	return ev
}

func (e event) String() string { return fmt.Sprintf("#%d %s", e.Seq, e.Raw) }

// field returns a top-level field of the (inner) event payload as a string.
func (e event) field(k string) string {
	var m map[string]any
	_ = json.Unmarshal(e.Payload, &m)
	switch v := m[k].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// until reads events until match returns true, and returns every event read,
// the matching one last. It fails the test after timeout.
func (c *evConn) until(timeout time.Duration, match func(event) bool) []event {
	c.t.Helper()
	var got []event
	deadline := time.After(timeout)
	for {
		select {
		case e, ok := <-c.Events():
			if !ok {
				c.t.Fatalf("connection closed while waiting; events so far: %v", got)
			}
			ev := decodeEvent(e.Seq, e.Payload)
			got = append(got, ev)
			if match(ev) {
				return got
			}
		case <-deadline:
			c.t.Fatalf("event not seen within %v; events so far: %v", timeout, got)
			return nil
		}
	}
}

// isType matches an event by (inner) type.
func isType(typ string) func(event) bool {
	return func(e event) bool { return e.Type == typ }
}

// types lists the types of events, with block_event names inlined.
func types(evs []event) []string {
	var out []string
	for _, e := range evs {
		if e.Type == "block_event" {
			out = append(out, "block_event:"+e.Name)
		} else {
			out = append(out, e.Type)
		}
	}
	return out
}

// subsequence reports whether want appears in order (not necessarily
// adjacent) in got.
func subsequence(got, want []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

// rawConn is a WebSocket connection without clientcore, to check the wire.
type rawConn struct {
	t  *testing.T
	ws *websocket.Conn
	n  int
}

func dialWS(t *testing.T, ep clientcore.Endpoint) *websocket.Conn {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", ep.Address)
		},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://rex"+proto.ControlPath, &websocket.DialOptions{
		HTTPClient:   hc,
		Subprotocols: []string{proto.Subprotocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(4 << 20)
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

// dialRaw connects and sends hello (verbatim), returning the welcome as
// received.
func dialRaw(t *testing.T, ep clientcore.Endpoint, hello string) (*rawConn, []byte) {
	t.Helper()
	ws := dialWS(t, ep)
	r := &rawConn{t: t, ws: ws}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("reading welcome: %v", err)
	}
	return r, data
}

func (r *rawConn) send(method string, payload any) string {
	r.t.Helper()
	r.n++
	id := fmt.Sprintf("raw-%d", r.n)
	m := proto.Message{Type: "request", ID: id, Method: method}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			r.t.Fatal(err)
		}
		m.Payload = b
	}
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.ws.Write(ctx, websocket.MessageText, b); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rawConn) read(timeout time.Duration) proto.Message {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, data, err := r.ws.Read(ctx)
	if err != nil {
		r.t.Fatalf("read: %v", err)
	}
	var m proto.Message
	if err := json.Unmarshal(data, &m); err != nil {
		r.t.Fatalf("bad message %q: %v", data, err)
	}
	return m
}

// readUntilResponse reads messages until the response to id, returning the
// events seen before it and the response.
func (r *rawConn) readUntilResponse(id string, timeout time.Duration) ([]event, proto.Message) {
	r.t.Helper()
	var evs []event
	deadline := time.Now().Add(timeout)
	for {
		m := r.read(time.Until(deadline))
		switch m.Type {
		case "event":
			if m.Seq == nil {
				r.t.Fatalf("event without seq: %+v", m)
			}
			evs = append(evs, decodeEvent(*m.Seq, m.Payload))
		case "response":
			if m.ID != id {
				r.t.Fatalf("response to %q while waiting for %q", m.ID, id)
			}
			return evs, m
		}
	}
}

// Wire shapes of the methods used by the tests.

type layout struct {
	Block *blockSpec `json:"block,omitempty"`
	Split *splitSpec `json:"split,omitempty"`
}

// blockSpec is a layout block; its flavor is the shell's, which every
// layout block must name (TREE-M-LAYOUT-001).
type blockSpec struct {
	Flavor  string         `json:"flavor"`
	Label   string         `json:"label,omitempty"`
	Options map[string]any `json:"options,omitempty"`
}

func (b blockSpec) MarshalJSON() ([]byte, error) {
	type plain blockSpec
	if b.Flavor == "" {
		b.Flavor = TerminalShellFlavor
	}
	return json.Marshal(plain(b))
}

type splitSpec struct {
	Direction string   `json:"direction"`
	Ratio     *float64 `json:"ratio,omitempty"`
	Before    *layout  `json:"before"`
	After     *layout  `json:"after"`
}

func cmdBlock(argv ...string) *layout {
	return &layout{Block: &blockSpec{Options: map[string]any{"command": argv}}}
}

type createResp struct {
	SessionID      string `json:"session_id"`
	InitialWindows []struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
		Revision int64    `json:"revision"`
	} `json:"initial_windows"`
}

// createSession creates a session with one window holding l (or no window
// when l is nil), and attaches to it.
func (c *evConn) createSession(label string, l *layout) createResp {
	c.t.Helper()
	out := c.createDetached(label, l)
	// The creator is not attached, and a session's methods need an attached
	// caller (TREE-ATTACH-001), so attach as the CLI does.
	c.attach(out.SessionID)
	return out
}

// attach attaches c to a session (TREE-ATTACH-001); attaching again is
// harmless.
func (c *evConn) attach(sessionID string) {
	c.t.Helper()
	c.call("session.attach", map[string]any{"session_id": sessionID}, nil)
}

// createDetached is createSession without the attach.
func (c *evConn) createDetached(label string, l *layout) createResp {
	c.t.Helper()
	req := map[string]any{"label": label}
	if l != nil {
		req["initial_windows"] = []any{map[string]any{"layout": l}}
	}
	var out createResp
	c.call("session.create", req, &out)
	return out
}

type procResp struct {
	LastExit *struct {
		ExitCode int `json:"exit_code"`
	} `json:"last_exit"`
	Child *ProcInfo `json:"child"`
}

func (c *evConn) process(sessionID, blockID string) procResp {
	c.t.Helper()
	var out procResp
	c.call("block.method", map[string]any{"session_id": sessionID, "block_id": blockID, "method": "process"}, &out)
	return out
}

// childPID waits until the block's child runs a program named name and
// returns its pid.
func (c *evConn) childPID(sessionID, blockID, name string) int {
	c.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p := c.process(sessionID, blockID)
		if p.Child != nil && p.Child.PID > 0 && (name == "" || p.Child.Name == name) {
			return p.Child.PID
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("block %s child never became %q: %+v", blockID, name, p.Child)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (c *evConn) capture(sessionID, blockID string) string {
	c.t.Helper()
	var out struct {
		Content string `json:"content"`
	}
	c.call("block.method", map[string]any{"session_id": sessionID, "block_id": blockID, "method": "format",
		"args": map[string]any{"format": "text", "trim": true, "unwrap": true}}, &out)
	return out.Content
}

// waitGone waits until pid no longer exists.
func waitGone(t *testing.T, pid int, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for processExists(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still exists %v later", pid, d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
