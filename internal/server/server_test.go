// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// covers: PROTO-PREVIEW-001, PROTO-HELLO-001, PROTO-HELLO-002, PROTO-HELLO-003, SRV-HS-001, TREE-ID-001
func TestHelloWelcomeAndRevision(t *testing.T) {
	ts := startServer(t, nil)
	cases := []struct {
		name    string
		hello   string
		wantRev int // 0: api_revision must be absent
	}{
		{"rev31", `{"type":"hello","client":{"kind":"cli","platform":"macos","name":"nemo","version":"1"},"api_revision":31}`, 31},
		{"rev5", `{"type":"hello","client":{"kind":"cli","platform":"macos","name":"nemo","version":"1"},"api_revision":5}`, 5},
		{"rev77", `{"type":"hello","client":{"kind":"cli"},"api_revision":77}`, 77},
		{"rev99", `{"type":"hello","client":{"kind":"cli","platform":"macos","name":"nemo","version":"1"},"api_revision":99}`, 77},
		{"rev0", `{"type":"hello","client":{"kind":"cli","platform":"macos","name":"nemo","version":"1"},"api_revision":0}`, 0},
		{"none", `{"type":"hello","client":{"kind":"cli","platform":"x","name":"anything","version":"?"}}`, 0},
	}
	ids := map[string]bool{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, data := dialRaw(t, ts.ep, tc.hello)
			var w map[string]json.RawMessage
			if err := json.Unmarshal(data, &w); err != nil {
				t.Fatalf("welcome %q: %v", data, err)
			}
			var wel proto.Welcome
			if err := json.Unmarshal(data, &wel); err != nil {
				t.Fatal(err)
			}
			if wel.Type != "welcome" || wel.Protocol != proto.Subprotocol {
				t.Errorf("welcome type/protocol = %q/%q", wel.Type, wel.Protocol)
			}
			if wel.Limits.MaxMessageBytes != 1048576 {
				t.Errorf("max_message_bytes = %d", wel.Limits.MaxMessageBytes)
			}
			if wel.APIServerRevision != 77 {
				t.Errorf("api_server_revision = %d, want 77", wel.APIServerRevision)
			}
			raw, present := w["api_revision"]
			switch {
			case tc.wantRev == 0 && present:
				t.Errorf("api_revision present (%s), want omitted", raw)
			case tc.wantRev != 0 && wel.APIRevision != tc.wantRev:
				t.Errorf("api_revision = %d, want %d", wel.APIRevision, tc.wantRev)
			}
			if !proto.IsID(wel.Client.ID, "client") {
				t.Errorf("client.id %q is not a client ID", wel.Client.ID)
			}
			if ids[wel.Client.ID] {
				t.Errorf("client.id %q reused", wel.Client.ID)
			}
			ids[wel.Client.ID] = true
			if !tokenRE.MatchString(wel.Client.ReconnectToken) {
				t.Errorf("reconnect_token %q is not 22 base64url chars", wel.Client.ReconnectToken)
			}
		})
	}
}

// covers: SRV-DISPATCH-001, PROTO-REQ-003, PROTO-REQ-002, SRV-HS-002
func TestUnknownMethod(t *testing.T) {
	ts := startServer(t, nil)
	r, _ := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli"},"api_revision":31}`)
	id := r.send("x", nil)
	evs, resp := r.readUntilResponse(id, 5*time.Second)
	if len(evs) != 0 {
		t.Errorf("unexpected events: %v", evs)
	}
	if resp.ID != id || resp.Seq == nil || *resp.Seq != 0 {
		t.Errorf("response id/seq = %q/%v, want %q/0", resp.ID, resp.Seq, id)
	}
	if resp.Payload != nil {
		t.Errorf("error response has a payload: %s", resp.Payload)
	}
	want := proto.Error{Code: "method_not_found", Status: 404, Message: `netapi: no handler for method "x"`}
	if resp.Error == nil || *resp.Error != want {
		t.Errorf("error = %+v, want %+v", resp.Error, want)
	}
	// The connection keeps working.
	id = r.send("session.list", nil)
	if _, resp := r.readUntilResponse(id, 5*time.Second); resp.Error != nil {
		t.Errorf("session.list after unknown method: %v", resp.Error)
	}
}

// covers: SRV-DISPATCH-002, SRV-HS-002, PROTO-EVT-001, PROTO-EVT-002, PROTO-EVT-003, PROTO-REQ-002, TREE-M-NEWWIN-001, TREE-OWNER-001
func TestEventOrderingAndWatermark(t *testing.T) {
	ts := startServer(t, nil)
	r, welcome := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli"},"api_revision":31}`)
	var wel proto.Welcome
	_ = json.Unmarshal(welcome, &wel)

	// A session without windows, so that no block emits events before the
	// requests below.
	id := r.send("session.create", map[string]any{"label": "order"})
	evs, resp := r.readUntilResponse(id, 5*time.Second)
	if resp.Error != nil || len(evs) != 0 || *resp.Seq != 0 {
		t.Fatalf("create: err=%v events=%v seq=%d", resp.Error, evs, *resp.Seq)
	}
	var cr createResp
	_ = json.Unmarshal(resp.Payload, &cr)

	// attach: client_connected (seq 1) precedes the response, whose
	// watermark is the seq at receipt (0).
	id = r.send("session.attach", map[string]any{"session_id": cr.SessionID})
	evs, resp = r.readUntilResponse(id, 5*time.Second)
	if resp.Error != nil {
		t.Fatal(resp.Error)
	}
	if len(evs) != 1 || evs[0].Type != "client_connected" || evs[0].Seq != 1 || evs[0].SessionID != cr.SessionID {
		t.Fatalf("attach events = %v", evs)
	}
	if evs[0].field("client_id") != wel.Client.ID {
		t.Errorf("client_connected client_id = %q, want %q", evs[0].field("client_id"), wel.Client.ID)
	}
	if *resp.Seq != 0 {
		t.Errorf("attach response seq = %d, want 0", *resp.Seq)
	}

	// new_window: every event it emits comes before its response, in the
	// spec's order, numbered without gaps.
	id = r.send("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": cmdBlock("/bin/sh", "-c", "sleep 30")})
	evs, resp = r.readUntilResponse(id, 5*time.Second)
	if resp.Error != nil {
		t.Fatal(resp.Error)
	}
	if *resp.Seq != 1 {
		t.Errorf("new_window response seq = %d, want 1 (last event before the request)", *resp.Seq)
	}
	for i, e := range evs {
		if e.Seq != int64(2+i) {
			t.Fatalf("event seqs not contiguous from 2: %v", evs)
		}
	}
	want := []string{"block_created", "block_owner_changed", "block_event:process_changed", "window_created", "active_window_changed", "session_view_changed"}
	if !subsequence(types(evs), want) {
		t.Errorf("new_window events = %v, want in order %v", types(evs), want)
	}
	for _, e := range evs {
		if e.Type == "block_owner_changed" && (e.field("reason") != "create" || e.field("owner") != wel.Client.ID) {
			t.Errorf("block_owner_changed = %s", e.Raw)
		}
		if e.Type == "block_event" && e.Name == "process_changed" && e.Seq < evs[len(evs)-1].Seq {
			var p struct {
				Generation int             `json:"generation"`
				Foreground json.RawMessage `json:"foreground"`
			}
			var be struct {
				CreatorName string          `json:"creator_name"`
				Payload     json.RawMessage `json:"payload"`
			}
			_ = json.Unmarshal(e.Payload, &be)
			_ = json.Unmarshal(be.Payload, &p)
			if be.CreatorName != TerminalCreator {
				t.Errorf("block_event creator_name = %q", be.CreatorName)
			}
			if p.Generation == 1 && string(p.Foreground) != "null" {
				t.Errorf("first process_changed foreground = %s, want null", p.Foreground)
			}
		}
	}
	last := evs[len(evs)-1].Seq

	// The foreground poller announces generation 2 shortly; once it has
	// arrived nothing else is pending, so the next watermark is exact.
	deadline := time.Now().Add(3 * time.Second)
	for {
		m := r.read(time.Until(deadline))
		if m.Type != "event" {
			t.Fatalf("unexpected %s", m.Type)
		}
		e := decodeEvent(*m.Seq, m.Payload)
		if e.Seq != last+1 {
			t.Fatalf("event seq %d after %d", e.Seq, last)
		}
		last = e.Seq
		if e.Name == "process_changed" {
			break
		}
	}
	id = r.send("session.list", nil)
	evs, resp = r.readUntilResponse(id, 5*time.Second)
	if len(evs) != 0 || *resp.Seq != last {
		t.Errorf("session.list: events=%v seq=%d, want none and %d", evs, *resp.Seq, last)
	}
	// Error responses carry the watermark too.
	id = r.send("session.view", map[string]any{"session_id": "session:01900000-0000-7000-8000-00000000abcd"})
	_, resp = r.readUntilResponse(id, 5*time.Second)
	if resp.Error == nil || resp.Error.Code != "session_not_found" || resp.Error.Status != 404 || *resp.Seq != last {
		t.Errorf("session.view error = %+v seq=%d", resp.Error, *resp.Seq)
	}
}

// covers: SRV-LISTEN-002
func TestListenSocketHandling(t *testing.T) {
	t.Run("mode0600", func(t *testing.T) {
		ts := startServer(t, nil)
		fi, err := os.Stat(ts.ep.Address)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Type() != os.ModeSocket || fi.Mode().Perm() != 0o600 {
			t.Errorf("socket mode = %v, want socket 0600", fi.Mode())
		}
	})
	t.Run("customMode", func(t *testing.T) {
		ts := startServer(t, func(c *Config) { c.SocketMode = 0o660 })
		fi, err := os.Stat(ts.ep.Address)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o660 {
			t.Errorf("socket mode = %v, want 0660", fi.Mode().Perm())
		}
	})
	t.Run("live", func(t *testing.T) {
		ts := startServer(t, nil)
		s2, err := New(Config{Listen: "unix://" + ts.ep.Address})
		if err != nil {
			t.Fatal(err)
		}
		err = s2.Listen()
		if !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("second Listen = %v, want ErrAlreadyRunning", err)
		}
		if want := "server already running at " + ts.ep.String(); err.Error() != want {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
		// The first server still answers.
		c := dial(t, ts)
		c.call("session.list", nil, nil)
	})
	t.Run("stale", func(t *testing.T) {
		dir := shortDir(t)
		path := filepath.Join(dir, "s.sock")
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		ln.(*net.UnixListener).SetUnlinkOnClose(false)
		ln.Close()
		if fi, err := os.Lstat(path); err != nil || fi.Mode().Type() != os.ModeSocket {
			t.Fatalf("stale socket not left behind: %v", err)
		}
		s, err := New(Config{Listen: path})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Listen(); err != nil {
			t.Fatalf("Listen over a stale socket: %v", err)
		}
		defer s.ln.Close()
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("replaced socket: %v %v", fi, err)
		}
	})
	t.Run("regularFile", func(t *testing.T) {
		dir := shortDir(t)
		path := filepath.Join(dir, "s.sock")
		if err := os.WriteFile(path, []byte("keep me"), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := New(Config{Listen: path})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Listen(); err == nil {
			s.ln.Close()
			t.Fatal("Listen over a regular file succeeded")
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != "keep me" {
			t.Errorf("regular file changed or removed: %q %v", b, err)
		}
	})
	t.Run("directory", func(t *testing.T) {
		dir := shortDir(t)
		path := filepath.Join(dir, "s.sock")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		s, err := New(Config{Listen: path})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Listen(); err == nil {
			s.ln.Close()
			t.Fatal("Listen over a directory succeeded")
		}
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			t.Errorf("directory removed: %v", err)
		}
	})
}

// covers: SRV-LIFE-001, TERM-CLOSE-001
func TestServerStopMethod(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("stopme", cmdBlock("/bin/sh", "-c", "sleep 30"))
	pid := c.childPID(cr.SessionID, cr.InitialWindows[0].BlockIDs[0], "")
	var out map[string]any
	c.call("server.stop", nil, &out)
	if len(out) != 0 {
		t.Errorf("server.stop reply = %v, want {}", out)
	}
	if err := ts.waitDone(t, 5*time.Second); err != nil {
		t.Errorf("Serve returned %v", err)
	}
	if _, err := os.Lstat(ts.ep.Address); !os.IsNotExist(err) {
		t.Errorf("socket still present after stop: %v", err)
	}
	waitGone(t, pid, 2*time.Second)
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Error("client connection not closed by stop")
	}
}

// covers: SRV-LIFE-001
func TestServeContextCancelStops(t *testing.T) {
	dir := shortDir(t)
	s, err := New(Config{Listen: filepath.Join(dir, "s.sock")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }() // Serve listens itself
	deadline := time.Now().Add(3 * time.Second)
	for {
		if c, err := net.Dial("unix", s.Endpoint().Address); err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server never listened")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	if _, err := os.Lstat(s.Endpoint().Address); !os.IsNotExist(err) {
		t.Errorf("socket still present: %v", err)
	}
}

// covers: SRV-LIFE-001
func TestStopBeforeServe(t *testing.T) {
	dir := shortDir(t)
	s, err := New(Config{Listen: filepath.Join(dir, "s.sock")})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background()) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after an earlier Stop")
	}
}

// covers: SRV-LIFE-002
func TestExitEmpty(t *testing.T) {
	ts := startServer(t, func(c *Config) { c.ExitEmpty = true })
	c := dial(t, ts)
	cr := c.createSession("empty", cmdBlock("/bin/sh", "-c", "sleep 30"))
	c.call("session.destroy", map[string]any{"session_id": cr.SessionID}, nil)
	// No sessions, but a connection is open: still running.
	var st struct {
		ExitEmpty    bool `json:"exit_empty"`
		SessionCount int  `json:"session_count"`
	}
	c.call("server.status", nil, &st)
	if !st.ExitEmpty || st.SessionCount != 0 {
		t.Errorf("status = %+v", st)
	}
	c.Close()
	if err := ts.waitDone(t, 5*time.Second); err != nil {
		t.Errorf("Serve = %v", err)
	}
	if _, err := os.Lstat(ts.ep.Address); !os.IsNotExist(err) {
		t.Errorf("socket still present: %v", err)
	}
}

// covers: SRV-LIFE-002
func TestNoExitEmptyKeepsRunning(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("x", cmdBlock("/bin/sh", "-c", "sleep 30"))
	c.call("session.destroy", map[string]any{"session_id": cr.SessionID}, nil)
	c.Close()
	<-c.Done()
	// Without ExitEmpty the server must still answer a new client.
	c2 := dial(t, ts)
	c2.call("session.list", nil, nil)
	select {
	case err := <-ts.done:
		ts.done <- err
		t.Fatal("server stopped without ExitEmpty")
	default:
	}
}

// covers: SRV-STATUS-001, SRV-VERSION-001, SRV-WHOAMI-001
func TestStatusVersionWhoami(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	var st struct {
		PID         int    `json:"pid"`
		InstanceID  string `json:"instance_id"`
		HostID      string `json:"host_id"`
		StartedAt   string `json:"started_at"`
		APIRevision int    `json:"api_revision"`
		Listeners   []struct {
			Endpoint string `json:"endpoint"`
			Primary  bool   `json:"primary"`
		} `json:"listeners"`
	}
	c.call("server.status", nil, &st)
	if st.PID != os.Getpid() || st.APIRevision != 77 || st.InstanceID == "" || st.HostID == "" {
		t.Errorf("status = %+v", st)
	}
	if _, err := time.Parse(time.RFC3339Nano, st.StartedAt); err != nil {
		t.Errorf("started_at %q: %v", st.StartedAt, err)
	}
	if len(st.Listeners) != 1 || st.Listeners[0].Endpoint != ts.ep.String() || !st.Listeners[0].Primary {
		t.Errorf("listeners = %+v", st.Listeners)
	}
	// host_id is stored in the state directory and stays the same.
	b, err := os.ReadFile(filepath.Join(ts.dir, "state", "host_id"))
	if err != nil || string(b) != st.HostID+"\n" {
		t.Errorf("host_id file = %q %v, want %q", b, err, st.HostID)
	}
	var v struct {
		RexVersion  string `json:"rex_version"`
		NemoVersion string `json:"nemo_version"`
		APIRevision int    `json:"api_revision"`
	}
	c.call("server.version", nil, &v)
	if v.RexVersion != "test" || v.NemoVersion != "test" || v.APIRevision != 77 {
		t.Errorf("version = %+v", v)
	}
	var w struct {
		Principal Principal `json:"principal"`
	}
	c.call("server.whoami", nil, &w)
	if w.Principal.Kind != "peer" || w.Principal.UID != os.Getuid() || w.Principal.PID != os.Getpid() {
		t.Errorf("whoami principal = %+v", w.Principal)
	}
}
