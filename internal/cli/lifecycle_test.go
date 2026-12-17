// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// clearNemoEnv clears every REX_* and NEMO_* variable for the test, so the
// user's own server is never reached.
func clearNemoEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") {
			t.Setenv(k, "")
		}
	}
}

func tmpShort(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// covers: SRV-LISTEN-001
func TestDefaultEndpointLocation(t *testing.T) {
	clearNemoEnv(t)
	home := tmpShort(t)
	t.Setenv("HOME", home)

	rt := filepath.Join(home, "rt")
	t.Setenv("NEMO_RUNTIME_DIR", rt)
	if got, want := defaultEndpoint().Address, filepath.Join(rt, "server.sock"); got != want {
		t.Errorf("with NEMO_RUNTIME_DIR: endpoint %s, want %s", got, want)
	}
	t.Setenv("NEMO_RUNTIME_DIR", "")
	if runtime.GOOS == "darwin" {
		if got, want := defaultEndpoint().Address, filepath.Join(home, "Library", "Application Support", "nemo", "server.sock"); got != want {
			t.Errorf("macOS default endpoint %s, want %s", got, want)
		}
	} else {
		xdg := filepath.Join(home, "xdg")
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		if got, want := defaultEndpoint().Address, filepath.Join(xdg, "nemo", "server.sock"); got != want {
			t.Errorf("with XDG_RUNTIME_DIR: endpoint %s, want %s", got, want)
		}
		t.Setenv("XDG_RUNTIME_DIR", "")
		if got, want := defaultEndpoint().Address, filepath.Join(home, ".local", "state", "nemo", "run", "server.sock"); got != want {
			t.Errorf("fallback endpoint %s, want %s", got, want)
		}
	}
	// Never Rex's directory.
	if a := defaultEndpoint().Address; strings.Contains(strings.ToLower(a), "/rex") {
		t.Errorf("default endpoint %s is in a Rex directory", a)
	}
}

// covers: SRV-LISTEN-001
func TestServerRunListensOnRuntimeDir(t *testing.T) {
	clearNemoEnv(t)
	dir := tmpShort(t)
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	rt := filepath.Join(dir, "rt")
	t.Setenv("NEMO_RUNTIME_DIR", rt)
	want := filepath.Join(rt, "server.sock")
	if got := defaultEndpoint().Address; got != want {
		t.Fatalf("refusing to start: default endpoint %s is not the test's %s", got, want)
	}

	g := &globals{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	root := newRoot(g)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"server", "run", "--restore=false",
		"--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "none.lua"), "--log-level", "error"})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()

	// Without --listen it serves at $NEMO_RUNTIME_DIR/server.sock.
	ep := clientcore.Endpoint{Network: "unix", Address: want}
	var c *clientcore.Conn
	deadline := time.Now().Add(10 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var err error
		c, err = clientcore.Dial(ctx, ep, proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"})
		cancel()
		if err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("server run ended: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no server at %s: %v", want, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer c.Close()
	var st struct {
		Listeners []struct {
			Endpoint string `json:"endpoint"`
		} `json:"listeners"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, "server.status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Listeners) == 0 || st.Listeners[0].Endpoint != ep.String() {
		t.Errorf("listeners = %+v, want %s", st.Listeners, ep)
	}
	_ = c.Call(ctx, "server.stop", nil, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("server run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server run did not return after server.stop")
	}
}

// fakeConn records what one control connection did.
type fakeConn struct {
	hello    proto.Hello
	methods  []string
	payloads []json.RawMessage
	close    websocket.StatusCode
	done     chan struct{}
}

// fakeServer is a minimal control endpoint that records connections.
type fakeServer struct {
	ep    string
	mu    sync.Mutex
	conns []*fakeConn
}

func startFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	path := filepath.Join(tmpShort(t), "f.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeServer{ep: clientcore.Endpoint{Network: "unix", Address: path}.String()}
	mux := http.NewServeMux()
	mux.HandleFunc(proto.ControlPath, func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{proto.Subprotocol}, CompressionMode: websocket.CompressionNoContextTakeover,
		})
		if err != nil {
			return
		}
		fc := &fakeConn{close: -1, done: make(chan struct{})}
		fs.mu.Lock()
		fs.conns = append(fs.conns, fc)
		fs.mu.Unlock()
		defer close(fc.done)
		ctx := r.Context()
		_, data, err := ws.Read(ctx)
		if err != nil {
			fc.close = websocket.CloseStatus(err)
			return
		}
		_ = json.Unmarshal(data, &fc.hello)
		welcome := `{"type":"welcome","protocol":"rex.control.v1","limits":{"max_message_bytes":1048576},` +
			`"client":{"id":"client-fake","reconnect_token":"tok"},"api_revision":31,"api_server_revision":31}`
		_ = ws.Write(ctx, websocket.MessageText, []byte(welcome))
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				fc.close = websocket.CloseStatus(err)
				return
			}
			var m proto.Message
			_ = json.Unmarshal(data, &m)
			fc.methods = append(fc.methods, m.Method)
			fc.payloads = append(fc.payloads, m.Payload)
			payload := json.RawMessage(`{}`)
			if m.Method == "session.list" {
				payload = json.RawMessage(`{"sessions":[]}`)
			}
			b, _ := json.Marshal(proto.Message{Type: "response", ID: m.ID, Seq: proto.Int64(0), Payload: payload})
			_ = ws.Write(ctx, websocket.MessageText, b)
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	return fs
}

// covers: PROTO-LIFE-001
func TestOneConnectionPerCommand(t *testing.T) {
	clearNemoEnv(t)
	t.Setenv("HOME", tmpShort(t))
	fs := startFakeServer(t)
	commands := [][]string{
		{"ls", "--json"},
		{"whoami", "--json"},
		{"server", "status", "--json"},
	}
	for i, args := range commands {
		g := &globals{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
		root := newRoot(g)
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"-S", fs.ep, "--autostart=false", "--timeout", "5s"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v (%s)", args, err, out.String())
		}
		fs.mu.Lock()
		conns := append([]*fakeConn(nil), fs.conns...)
		fs.mu.Unlock()
		if len(conns) != i+1 {
			t.Fatalf("after %d commands the server saw %d connections, want one per command", i+1, len(conns))
		}
		fc := conns[i]
		select {
		case <-fc.done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%v: connection still open after the command returned", args)
		}
		if fc.hello.Type != "hello" || fc.hello.Client.Kind != "cli" || fc.hello.Client.Name != "rex" {
			t.Errorf("%v: first message %+v, want a hello from a cli client named rex", args, fc.hello)
		}
		if len(fc.methods) == 0 {
			t.Errorf("%v: no requests made", args)
		}
		if fc.close != websocket.StatusNormalClosure {
			t.Errorf("%v: connection ended with status %d, want 1000", args, fc.close)
		}
	}
}

// covers: EVT-STREAM-001
func TestEventsStreamsJSONLines(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, _ := ghSession(t, c)
	ep := g.server
	root := newRoot(g)
	out := &lockedBuf{}
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs([]string{"-S", ep, "--autostart=false", "--timeout", "5s", "events", "--json", "-s", sid})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()

	setLabel := func(l string) {
		ghCall(t, c, "session.set_label", map[string]any{"session_id": sid, "label": l}, nil)
	}
	// Changes until the command has attached and writes a line.
	attachWaitFor(t, 10*time.Second, "the first event line", func() bool {
		setLabel("warmup")
		return strings.Contains(out.String(), "\n")
	})
	for _, l := range []string{"one", "two", "three"} {
		setLabel(l)
	}
	ghCall(t, c, "session.destroy", map[string]any{"session_id": sid}, nil)
	attachWaitFor(t, 5*time.Second, "session_destroyed", func() bool { return strings.Contains(out.String(), `"session_destroyed"`) })

	// The command ends when the connection ends.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Call(ctx, "server.stop", nil, nil)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("events did not end when the connection ended")
	}

	var lastRev float64
	sawDestroyed := false
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(line)); err != nil || compact.String() != line {
			t.Fatalf("line is not compact JSON: %q (%v)", line, err)
		}
		var ev struct {
			Type    string `json:"type"`
			Payload struct {
				SessionID string `json:"session_id"`
				Event     *struct {
					Type    string         `json:"type"`
					Payload map[string]any `json:"payload"`
				} `json:"event"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Payload.SessionID != sid {
			t.Errorf("event for session %q, want %s: %s", ev.Payload.SessionID, sid, line)
		}
		switch ev.Type {
		case "session_event":
			if sawDestroyed {
				t.Errorf("session event after session_destroyed: %s", line)
			}
			if ev.Payload.Event == nil {
				t.Errorf("session_event without event: %s", line)
				continue
			}
			if ev.Payload.Event.Type == "session_view_changed" {
				rev, _ := ev.Payload.Event.Payload["revision"].(float64)
				if rev <= lastRev {
					t.Errorf("revision %v after %v: events out of order", rev, lastRev)
				}
				lastRev = rev
			}
		case "session_destroyed":
			sawDestroyed = true
		default:
			t.Errorf("unexpected line %s", line)
		}
	}
	if !sawDestroyed {
		t.Error("no session_destroyed line")
	}
}

// blockedScripter stands in for a Ghostty that cannot be scripted: every
// script waits until it is given up on.
type blockedScripter struct{}

func (blockedScripter) Run(ctx context.Context, _ string) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

// covers: GHOSTTY-PERM-001
func TestGhosttyNotScriptable(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, _ := ghSession(t, c)
	g.timeout = 300 * time.Millisecond
	start := time.Now()
	var errb bytes.Buffer
	err := runGhostty(context.Background(), &errb, g, sid, true, blockedScripter{})
	if err == nil {
		t.Fatal("runGhostty succeeded with a Ghostty that cannot be scripted")
	}
	if d := time.Since(start); d < g.timeout {
		t.Errorf("gave up after %v, before --timeout (%v)", d, g.timeout)
	}
	if !strings.Contains(err.Error(), "System Settings > Privacy & Security > Automation") {
		t.Errorf("error %q does not name System Settings > Privacy & Security > Automation", err)
	}
	// Main maps a plain error to exit status 1.
	var ee *exitError
	if errors.As(err, &ee) && ee.code != exitFailure {
		t.Errorf("exit code %d, want 1", ee.code)
	}
	if errors.As(err, new(*unreachable)) || isUsage(err) {
		t.Errorf("error %v would not exit 1", err)
	}
}
