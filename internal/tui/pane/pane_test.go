// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package pane_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/internal/tui/pane"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The tests run an in-process server; the pane package itself never
// imports it (ARCH-BOUNDARY-002 checks the package, not its tests).

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") || k == "OSC7577_TOKEN" {
			os.Unsetenv(k)
		}
	}
	os.Exit(m.Run())
}

func startServer(t *testing.T) clientcore.Endpoint {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "np-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	srv, err := server.New(server.Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"), Version: "test"})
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
	return srv.Endpoint()
}

func dial(t *testing.T, ep clientcore.Endpoint) *clientcore.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, ep, proto.ClientInfo{Kind: "cli", Platform: "test", Name: "nemo-test", Version: "0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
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

// block makes a session whose one block runs argv, attaches c to it and
// returns the session and block IDs.
func block(t *testing.T, c *clientcore.Conn, argv ...string) (sid, bid string) {
	t.Helper()
	layout := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": argv}}}
	var out struct {
		SessionID string `json:"session_id"`
	}
	call(t, c, "session.create", map[string]any{"label": "pane", "initial_windows": []any{map[string]any{"layout": layout}}}, &out)
	call(t, c, "session.attach", map[string]any{"session_id": out.SessionID}, nil)
	var bl struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	call(t, c, "session.list_blocks", map[string]any{"session_id": out.SessionID}, &bl)
	return out.SessionID, bl.Blocks[0].BlockID
}

// watched is a pane with a record of what it told the loop.
type watched struct {
	*pane.Pane
	mu      sync.Mutex
	changes []pane.Change
	poke    chan struct{}
}

func open(t *testing.T, c *clientcore.Conn, sid, bid string, cols, rows int) *watched {
	t.Helper()
	return openWith(t, c, pane.Options{SessionID: sid, BlockID: bid, Cols: cols, Rows: rows})
}

func openWith(t *testing.T, c *clientcore.Conn, o pane.Options) *watched {
	t.Helper()
	w := &watched{poke: make(chan struct{}, 1)}
	o.Notify = func(ch pane.Change) {
		w.mu.Lock()
		w.changes = append(w.changes, ch)
		w.mu.Unlock()
		select {
		case w.poke <- struct{}{}:
		default:
		}
	}
	w.Pane = pane.New(c, o)
	t.Cleanup(w.Close)
	return w
}

// screen is the pane's whole screen as text, one line per row.
func (w *watched) screen() string {
	var lines []string
	w.View(true, func(y int, row []vt.Cell) {
		var b strings.Builder
		for _, c := range row {
			if c.Width > 0 {
				b.WriteString(c.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	})
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// until waits for ok, checking each time the pane says something changed.
func (w *watched) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !ok() {
		select {
		case <-w.poke:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			st, code, err := w.State()
			t.Fatalf("waiting for %s: state %v (exit %d, err %v), screen:\n%s", what, st, code, err, w.screen())
		}
	}
}

func (w *watched) saw(ch pane.Change) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.changes {
		if c == ch {
			return true
		}
	}
	return false
}

// covers: TUI-RENDER-001
func TestPaneShowsAndTypes(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", `printf 'hello\033]0;the title\007\r\n'; exec cat`)
	p := open(t, c, sid, bid, 40, 8)
	p.until(t, "the program's output", func() bool { return strings.Contains(p.screen(), "hello") })
	if st, _, _ := p.State(); st != pane.Live {
		t.Errorf("state %v, want live", st)
	}
	p.until(t, "the title", func() bool { return p.Title() == "the title" })
	// The state is set before the loop is told, so the notifications are
	// waited for rather than checked at once.
	p.until(t, "the notifications", func() bool {
		return p.saw(pane.Title) && p.saw(pane.Screen) && p.saw(pane.StateChanged)
	})

	// Typing reaches the program, whose terminal echoes it.
	if err := p.Input([]byte("typed\r")); err != nil {
		t.Fatal(err)
	}
	p.until(t, "the echo", func() bool { return strings.Count(p.screen(), "typed") >= 2 })

	// Only rows that changed come again.
	p.View(true, func(int, []vt.Cell) {})
	n := 0
	p.View(false, func(int, []vt.Cell) { n++ })
	if n != 0 {
		t.Errorf("%d rows given again with nothing changed", n)
	}
}

// covers: TUI-RENDER-001
func TestPaneResize(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/cat")
	p := open(t, c, sid, bid, 40, 8)
	size := func() (int, int) {
		var sz struct {
			Columns int `json:"columns"`
			Rows    int `json:"rows"`
		}
		call(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &sz)
		return sz.Columns, sz.Rows
	}
	p.until(t, "the block to take the pane's size", func() bool { c, r := size(); return c == 40 && r == 8 })
	p.Resize(52, 11)
	if cols, rows := p.Size(); cols != 52 || rows != 11 {
		t.Errorf("Size = %dx%d", cols, rows)
	}
	rows := 0
	p.View(true, func(y int, row []vt.Cell) {
		rows++
		if len(row) != 52 {
			t.Errorf("row %d has %d cells after the resize", y, len(row))
		}
	})
	if rows != 11 {
		t.Errorf("%d rows after the resize", rows)
	}
	p.until(t, "the block to follow", func() bool { c, r := size(); return c == 52 && r == 11 })
}

// A pane with no place on screen leaves the block's size alone until it
// gets one.
//
// covers: TUI-RENDER-003
func TestPaneUnsized(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/cat")
	size := func() (int, int) {
		var sz struct {
			Columns int `json:"columns"`
			Rows    int `json:"rows"`
		}
		call(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &sz)
		return sz.Columns, sz.Rows
	}
	first := open(t, c, sid, bid, 40, 8)
	first.until(t, "the block to take 40x8", func() bool { c, r := size(); return c == 40 && r == 8 })
	first.Close()
	p := openWith(t, c, pane.Options{SessionID: sid, BlockID: bid, Cols: 80, Rows: 24, Unsized: true})
	p.until(t, "the stream", func() bool { st, _, _ := p.State(); return st == pane.Live })
	p.until(t, "the pane to take the block's size", func() bool { c, r := p.Size(); return c == 40 && r == 8 })
	if c, r := size(); c != 40 || r != 8 {
		t.Errorf("an unsized pane resized the block to %dx%d", c, r)
	}
	// Placed at the size it already has, it still asks the block for it.
	p.Resize(40, 8)
	p.Resize(30, 6)
	p.until(t, "the block to follow", func() bool { c, r := size(); return c == 30 && r == 6 })
}

// A stream that cannot be opened leaves the pane Lost, with the reason.
//
// covers: TUI-RENDER-001
func TestPaneLost(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, _ := block(t, c, "/bin/cat")
	p := open(t, c, sid, "block:00000000-0000-0000-0000-000000000001", 40, 8)
	p.until(t, "the failure", func() bool { st, _, _ := p.State(); return st == pane.Lost })
	if _, _, err := p.State(); err == nil {
		t.Error("lost without a reason")
	}
}

// covers: TUI-RENDER-001
func TestPaneExit(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", `printf bye; sleep 0.3; exit 3`)
	p := open(t, c, sid, bid, 40, 8)
	p.until(t, "the exit", func() bool { st, _, _ := p.State(); return st == pane.Exited })
	if _, code, _ := p.State(); code != 3 {
		t.Errorf("exit code %d, want 3", code)
	}
	if !strings.Contains(p.screen(), "bye") {
		t.Errorf("the last screen is gone: %q", p.screen())
	}
	if err := p.Input([]byte("x")); err != nil {
		t.Errorf("input after the exit: %v", err)
	}
}

// When the control connection comes back as a new one, Reopen opens the
// stream on it, keeping the screen until the snapshot replaces it. (A data
// stream outlives the control connection that opened it, so nothing here
// waits for it to drop.)
//
// covers: TUI-OPEN-003 TUI-RENDER-001
func TestPaneReopen(t *testing.T) {
	ep := startServer(t)
	c := dial(t, ep)
	sid, bid := block(t, c, "/bin/sh", "-c", `printf first; exec cat`)
	p := open(t, c, sid, bid, 40, 8)
	p.until(t, "the output", func() bool { return strings.Contains(p.screen(), "first") })
	c.Close()
	c2 := dial(t, ep)
	call(t, c2, "session.attach", map[string]any{"session_id": sid}, nil)
	p.Reopen(c2)
	if st, _, _ := p.State(); st != pane.Opening {
		t.Errorf("state %v after Reopen, want opening", st)
	}
	if !strings.Contains(p.screen(), "first") {
		t.Errorf("the screen went before the new snapshot: %q", p.screen())
	}
	p.until(t, "the new stream", func() bool { st, _, _ := p.State(); return st == pane.Live })
	p.Input([]byte("again\r"))
	p.until(t, "the echo on the new stream", func() bool { return strings.Contains(p.screen(), "again") })
	if !strings.Contains(p.screen(), "first") {
		t.Errorf("the snapshot lost the earlier output: %q", p.screen())
	}
}
