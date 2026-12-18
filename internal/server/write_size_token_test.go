// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// waitFile waits until path holds want (or, with want "", anything).
func waitFile(t *testing.T, path, want string, d time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		b, err := os.ReadFile(path)
		if err == nil && ((want == "" && len(b) > 0) || string(b) == want) {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q (%v), want %q", path, b, err, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// covers: TERM-WRITE-001
func TestBlockWriteUnchanged(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	out := filepath.Join(shortDir(t), "in")
	// Raw mode: the line discipline passes every byte through as typed.
	cr := c.createSession("write", cmdBlock("/bin/sh", "-c", "stty raw -echo; echo READY; exec cat > "+out))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "READY") {
		if time.Now().After(deadline) {
			t.Fatal("program never got ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	data := "héllo\tworld ✓\r\nline2\x01\x03\x1b[A\x7f end"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := c.CallRaw(ctx, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write", "args": map[string]any{"data": data}})
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`{"bytes_written":%d}`, len(data)); string(bytes.TrimSpace(raw)) != want {
		t.Errorf("write returned %s, want %s", raw, want)
	}
	waitFile(t, out, data, 5*time.Second)
}

// covers: ATTACH-SIZE-001, TERM-RESIZE-005
func TestLatestResizeWins(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("size", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d1, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d1.Close()
	d2, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	size := func() (int, int) {
		var out struct {
			Columns int `json:"columns"`
			Rows    int `json:"rows"`
		}
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &out)
		return out.Columns, out.Rows
	}
	steps := []struct {
		name       string
		resize     func(context.Context, int, int) error
		cols, rows int
	}{
		{"first", d1.Resize, 100, 30},
		{"second", d2.Resize, 90, 20},
		{"first again", d1.Resize, 120, 40},
		{"second smaller", d2.Resize, 40, 10},
	}
	for _, st := range steps {
		if err := st.resize(ctx, st.cols, st.rows); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			cols, rows := size()
			if cols == st.cols && rows == st.rows {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("after RESIZE from the %s connection to %dx%d the block is %dx%d", st.name, st.cols, st.rows, cols, rows)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// Once another client owns the block, a RESIZE from these streams is
	// kept as their client's desired size but not applied (TERM-RESIZE-005).
	o := dial(t, ts)
	o.call("session.attach", map[string]any{"session_id": sid}, nil)
	o.call("session.own_block", map[string]any{"session_id": sid, "block_ids": []string{bid}}, nil)
	if err := d1.Resize(ctx, 70, 15); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Columns int     `json:"columns"`
		Rows    int     `json:"rows"`
		Owner   *string `json:"owner"`
		Desired []struct {
			ClientID string `json:"client_id"`
			Columns  int    `json:"columns"`
			Rows     int    `json:"rows"`
		} `json:"desired"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &out)
		if len(out.Desired) > 0 && out.Desired[0].Columns == 70 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the RESIZE to 70x15 was never recorded: %+v", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if out.Columns != 40 || out.Rows != 10 || out.Owner == nil || *out.Owner == out.Desired[0].ClientID || out.Desired[0].Rows != 15 {
		t.Errorf("after a RESIZE from a client that does not own the block: %+v", out)
	}
}

// syncBuffer is a goroutine-safe log sink.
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

// covers: OSC7577-TOKEN-005
func TestResumeTokenNeverExposed(t *testing.T) {
	const serverToken = "server-env-token-must-not-leak"
	const clientToken = "client-env-token-must-not-leak"
	t.Setenv("OSC7577_TOKEN", serverToken)
	logs := &syncBuffer{}
	ts := startServer(t, func(cfg *Config) {
		cfg.Restore = true
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	c := dial(t, ts)
	work := shortDir(t)
	script := `printf %s "$OSC7577_TOKEN" > tok; env | grep -c '^OSC7577_TOKEN=' > count; echo READY; exec sleep 600`
	cr := c.createSession("tok", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", script},
		"cwd":     work,
		"env":     map[string]string{"OSC7577_TOKEN": clientToken},
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)

	// The pane sees exactly one OSC7577_TOKEN: its own.
	waitFile(t, filepath.Join(work, "count"), "1\n", 5*time.Second)
	token := waitFile(t, filepath.Join(work, "tok"), "", 5*time.Second)
	if token == serverToken || token == clientToken {
		t.Fatalf("pane inherited OSC7577_TOKEN %q instead of getting its own", token)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "READY") {
		if time.Now().After(deadline) {
			t.Fatal("program never got ready")
		}
		time.Sleep(20 * time.Millisecond)
	}

	leaks := func(where, text string) {
		t.Helper()
		if strings.Contains(text, token) {
			t.Errorf("the pane's OSC7577 token appears in %s", where)
		}
	}

	// API: every read method.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blk := map[string]any{"session_id": sid, "block_id": bid}
	calls := []struct {
		method  string
		payload any
	}{
		{"server.status", nil}, {"server.version", nil}, {"server.whoami", nil},
		{"session.list", nil},
		{"session.view", map[string]any{"session_id": sid}},
		{"session.list_clients", map[string]any{"session_id": sid}},
		{"session.list_blocks", map[string]any{"session_id": sid}},
		{"session.describe_block", blk},
		{"target.resolve", map[string]any{"session_id": sid, "block_id": bid}},
	}
	for _, m := range []string{"process", "program_status", "program_resume_records", "size", "format"} {
		calls = append(calls, struct {
			method  string
			payload any
		}{"block.method", map[string]any{"session_id": sid, "block_id": bid, "method": m}})
	}
	for _, cl := range calls {
		raw, err := c.CallRaw(ctx, cl.method, cl.payload)
		if err != nil {
			var pe *proto.Error
			if !errors.As(err, &pe) {
				t.Fatalf("%s: %v", cl.method, err)
			}
			raw, _ = json.Marshal(pe)
		}
		args, _ := json.Marshal(cl.payload)
		leaks("the reply to "+cl.method+" "+string(args), string(raw))
	}

	// The data stream snapshot.
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	f, err := d.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	leaks("the data stream snapshot", string(f.Data))
	d.Close()

	// Stop the server so that it saves its snapshot, then look at every
	// event received, every log line and every persisted file.
	ts.srv.Stop()
	ts.waitDone(t, 10*time.Second)
	for {
		ev, ok := <-c.Events()
		if !ok {
			break
		}
		leaks("an event", string(ev.Payload))
	}
	leaks("the server log", logs.String())
	files := 0
	err = filepath.WalkDir(ts.dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || de.Type()&fs.ModeSocket != 0 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files++
		leaks("persisted file "+p, string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Error("no persisted state was written; the snapshot check proved nothing")
	}
	if ents, err := os.ReadDir(ts.srv.snapDir); err != nil || len(ents) == 0 {
		t.Errorf("no session snapshot in %s (%v); the snapshot check proved nothing", ts.srv.snapDir, err)
	}
}

// covers: TERM-RESIZE-005, ATTACH-SIZE-001
// A data stream that outlives its client's attachment no longer asks for
// sizes: its RESIZE is neither applied nor kept.
func TestResizeAfterDetachIgnored(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("gone", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c.call("session.detach", map[string]any{"session_id": sid}, nil)
	if err := d.Resize(ctx, 70, 15); err != nil {
		t.Skipf("the stream ended with the detach: %v", err)
	}
	time.Sleep(300 * time.Millisecond) // nothing to wait for: the RESIZE must change nothing
	o := dial(t, ts)
	o.call("session.attach", map[string]any{"session_id": sid}, nil)
	var out struct {
		Columns int   `json:"columns"`
		Desired []any `json:"desired"`
	}
	o.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &out)
	if out.Columns == 70 || len(out.Desired) != 0 {
		t.Errorf("a RESIZE after detaching changed the block: %+v", out)
	}
}
