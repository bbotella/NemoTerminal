// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// rexStream is a rex.data.terminal.v1 client, as the reference's apps use:
// it restores the snapshot and writes what follows into the same terminal.
type rexStream struct {
	t      *testing.T
	d      *clientcore.DataConn
	term   vt.Terminal
	events []map[string]any
	msgs   [][]byte // messages after the snapshot
	err    error    // how the connection ended
}

var reRexEvent = regexp.MustCompile(`^\x1b_rex1;(\d+);(.*)\x1b\\$`)

func openRex(t *testing.T, c *evConn, ep clientcore.Endpoint, sid, bid string) (*rexStream, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var tk struct {
		Ticket string `json:"ticket"`
	}
	c.call("data.connect", map[string]any{"session_id": sid, "block_id": bid, "data_ref_id": "terminal",
		"subprotocol": proto.DataTerminalRex}, &tk)
	d, err := clientcore.DialData(ctx, ep, tk.Ticket, proto.DataTerminalRex)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { d.Close() })
	snap, err := d.ReadRaw(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if !bytes.HasPrefix(snap, []byte("GHOSTSNP")) {
		t.Fatalf("first message %q is not a native snapshot", snap[:min(len(snap), 16)])
	}
	term, err := vt.RestoreNativeSnapshot(snap)
	if err != nil {
		t.Fatalf("restoring the snapshot: %v", err)
	}
	t.Cleanup(func() { term.Close() })
	return &rexStream{t: t, d: d, term: term}, nil
}

// read handles messages until done says so, or the connection ends.
func (r *rexStream) read(timeout time.Duration, done func() bool) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for !done() {
		b, err := r.d.ReadRaw(ctx)
		if err != nil {
			r.err = err
			return
		}
		r.msgs = append(r.msgs, b)
		if m := reRexEvent.FindSubmatch(b); m != nil {
			if want := fmt.Sprint(r.d.Accept.Nonce); string(m[1]) != want {
				r.t.Errorf("event nonce %s, want the ACCEPT nonce %s", m[1], want)
			}
			var ev map[string]any
			if err := json.Unmarshal(m[2], &ev); err != nil {
				r.t.Errorf("event %q: %v", m[2], err)
			}
			r.events = append(r.events, ev)
			continue
		}
		_, _ = r.term.Write(b)
	}
}

func (r *rexStream) screenHas(s string) func() bool {
	return func() bool { return strings.Contains(r.term.Text(vt.TextOptions{Trim: true, Unwrap: true}), s) }
}

func (r *rexStream) eventCount(n int) func() bool { return func() bool { return len(r.events) >= n } }

func closeStatus(err error) (websocket.StatusCode, string) {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return ce.Code, ce.Reason
	}
	return -1, ""
}

// covers: DATA-TERM-001, DATA-TERM-004
func TestRexStreamSnapshotOutputAndInput(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", `printf '\033]0;the-title\007'; for i in $(seq 1 60); do echo line$i; done; exec cat`))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "line60") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	if r.d.Accept.Lifetime != 60000 || r.d.Accept.Nonce == 0 {
		t.Errorf("accept = %+v", r.d.Accept)
	}
	// The snapshot holds the scrollback, not only the screen, and the title.
	text := r.term.Text(vt.TextOptions{Trim: true, Unwrap: true})
	for _, want := range []string{"line1\n", "line60"} {
		if !strings.Contains(text, want) {
			t.Errorf("restored snapshot lacks %q:\n%s", want, text)
		}
	}
	if got := r.term.Title(); got != "the-title" {
		t.Errorf("restored title %q", got)
	}
	// Bytes sent on the data connection are ignored; input goes through
	// block.method write, and its echo comes back as raw output.
	if err := r.d.Input(context.Background(), []byte("ignored\n")); err != nil {
		t.Fatal(err)
	}
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write",
		"args": map[string]any{"data": "typed-text\n"}}, nil)
	r.read(5*time.Second, r.screenHas("typed-text\ntyped-text"))
	if r.err != nil {
		t.Fatalf("stream ended: %v", r.err)
	}
	for _, m := range r.msgs {
		if len(m) > 0 && (m[0] == proto.FrameOutput || m[0] == proto.FrameSnapshot) {
			t.Errorf("message %q has a nemo frame type byte", m)
		}
	}
	if got := r.term.Text(vt.TextOptions{Trim: true, Unwrap: true}); strings.Contains(got, "ignored") {
		t.Errorf("bytes sent on the data connection reached the program:\n%s", got)
	}
	// The client's terminal is the server's.
	if got, want := r.term.Text(vt.TextOptions{Trim: true, Unwrap: true}), c.capture(sid, bid); strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
		t.Errorf("client screen differs from the server's:\nclient %q\nserver %q", got, want)
	}
}

// covers: DATA-TERM-004, TERM-RESIZE-001
func TestRexStreamResize(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", "exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	resize := func(args map[string]any) {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize", "args": args}, nil)
	}
	resize(map[string]any{"columns": 100, "rows": 30})
	resize(map[string]any{"columns": 100, "rows": 30, "cell_width_px": 9, "cell_height_px": 18})
	resize(map[string]any{"columns": 90, "rows": 25})
	r.read(5*time.Second, r.eventCount(3))
	want := []string{
		`{"cell_height_px":16,"cell_width_px":8,"cols":100,"owner":null,"rows":30,"type":"resize"}`,
		`{"cell_height_px":18,"cell_width_px":9,"cols":100,"owner":null,"rows":30,"type":"resize"}`,
		`{"cell_height_px":18,"cell_width_px":9,"cols":90,"owner":null,"rows":25,"type":"resize"}`,
	}
	for i, w := range want {
		if i >= len(r.events) {
			t.Fatalf("got %d events, want %d", len(r.events), len(want))
		}
		if got, _ := json.Marshal(r.events[i]); string(got) != w {
			t.Errorf("event %d = %s, want %s", i, got, w)
		}
	}
	if pe := c.callErr("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize",
		"args": map[string]any{"columns": 80, "rows": 24, "cell_width_px": 9}}); pe == nil || pe.Code != "bad_request" {
		t.Errorf("half a cell size = %+v, want bad_request", pe)
	}
	var size map[string]any
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &size)
	if size["cell_width_px"] != 9.0 || size["cell_height_px"] != 18.0 {
		t.Errorf("size = %v", size)
	}
	// A block a client creates while attached is that client's: the
	// event names it.
	var nw struct {
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{"session_id": sid, "layout": cmdBlock("/bin/sh", "-c", "exec cat")}, &nw)
	r2, err := openRex(t, c, ts.ep, sid, nw.BlockIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	c.call("block.method", map[string]any{"session_id": sid, "block_id": nw.BlockIDs[0], "method": "resize",
		"args": map[string]any{"columns": 70, "rows": 20}}, nil)
	r2.read(5*time.Second, r2.eventCount(1))
	if len(r2.events) == 0 || r2.events[0]["owner"] == nil {
		t.Errorf("owned block's resize event = %v, want an owner", r2.events)
	}
}

// covers: DATA-TERM-005
func TestRexStreamEventWaitsForSequenceEnd(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	gate := shortDir(t) + "/go"
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c",
		`printf 'A\033]0;ab'; while [ ! -e `+gate+` ]; do sleep 0.01; done; printf 'cd\007B\n'; sleep 0.3; printf '\033]0;x'; exec cat`))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "A") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	// The snapshot carries the open OSC: the client finishes it.
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize",
		"args": map[string]any{"columns": 70, "rows": 20}}, nil)
	writeFile(t, gate)
	r.read(5*time.Second, r.eventCount(1))
	var sawEnd bool
	for _, m := range r.msgs {
		if bytes.Contains(m, []byte("cd\a")) {
			sawEnd = true
		}
		if reRexEvent.Match(m) {
			break
		}
	}
	if !sawEnd {
		t.Errorf("the event came before the end of the OSC: %q", r.msgs)
	}
	if got := r.term.Title(); got != "abcd" {
		t.Errorf("title %q, want abcd: the OSC was cut", got)
	}
	// Now an OSC stays open: the event cannot be placed, and the client is
	// told to reconnect.
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize",
		"args": map[string]any{"columns": 71, "rows": 20}}, nil)
	r.read(5*time.Second, func() bool { return false })
	if code, reason := closeStatus(r.err); code != websocket.StatusTryAgainLater || reason != "data reconnect required" {
		t.Errorf("close = %d %q (%v)", code, reason, r.err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 2*time.Second {
		t.Errorf("closed after %v, want about %v", d, eventDeadline)
	}
}

// covers: DATA-TERM-006
func TestRexStreamExit(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	gate := shortDir(t) + "/go"
	cr := c.createSession("rex", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", `while [ ! -e ` + gate + ` ]; do sleep 0.01; done; printf 'bye\033]0;open'; exit 4`},
		"exit":    map[string]any{"on_completion": false},
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, gate)
	r.read(5*time.Second, r.eventCount(1))
	if len(r.events) != 1 || r.events[0]["type"] != "child_exited" || r.events[0]["exit_code"] != 4.0 {
		t.Fatalf("events %v", r.events)
	}
	// The output stopped inside an OSC: a CAN ends it first.
	if n := len(r.msgs); n < 2 || string(r.msgs[n-2]) != "\x18" {
		t.Errorf("messages %q, want a CAN before child_exited", r.msgs)
	}
	// The connection stays open after the exit, and resizes still arrive.
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "resize",
		"args": map[string]any{"columns": 70, "rows": 20}}, nil)
	r.read(5*time.Second, r.eventCount(2))
	if r.err != nil || len(r.events) != 2 || r.events[1]["type"] != "resize" {
		t.Errorf("after the exit: events %v, err %v", r.events, r.err)
	}
	// Another client connecting now gets the snapshot, then child_exited.
	c2 := dial(t, ts)
	c2.attach(sid)
	r2, err := openRex(t, c2, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	r2.read(5*time.Second, r2.eventCount(1))
	if len(r2.msgs) != 1 || r2.events[0]["type"] != "child_exited" {
		t.Errorf("late connection got %q", r2.msgs)
	}
	if !strings.Contains(r2.term.Text(vt.TextOptions{Trim: true}), "bye") {
		t.Errorf("late snapshot lacks the last output")
	}
}

// covers: DATA-HS-003, DATA-TERM-007
func TestRexStreamOnePerClientAndClosing(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", "exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	// A second connection of the same client is refused.
	_, err = openRex(t, c, ts.ep, sid, bid)
	var re *proto.RejectError
	if !errors.As(err, &re) || re.Reason != proto.RejectBusy {
		t.Errorf("second connection: %v, want REJECT 0x02", err)
	}
	// Another client may have its own.
	c2 := dial(t, ts)
	c2.attach(sid)
	r2, err := openRex(t, c2, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	// Once the first is closed, its client may connect again.
	r.d.Close()
	time.Sleep(100 * time.Millisecond)
	r3, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatalf("reconnecting after a close: %v", err)
	}
	// A client that goes away takes its connections with it.
	c2.Close()
	r2.read(5*time.Second, func() bool { return false })
	if code, reason := closeStatus(r2.err); code != websocket.StatusGoingAway || reason != "data provider canceled" {
		t.Errorf("after the client left: %d %q (%v)", code, reason, r2.err)
	}
	// Closing the block ends the others.
	c.call("block.close", map[string]any{"session_id": sid, "block_id": bid}, nil)
	r3.read(5*time.Second, func() bool { return false })
	if code, reason := closeStatus(r3.err); code != 4000 || reason != "block closed" {
		t.Errorf("after block.close: %d %q (%v)", code, reason, r3.err)
	}
}

// The cvt engine refuses rex.data.terminal.v1 in tagged builds too.
//
// covers: DATA-TERM-001
func TestRexStreamRefusedByCVT(t *testing.T) {
	ts := startServer(t, cvtEngine(t))
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", "exec cat"))
	_, err := openRex(t, c, ts.ep, cr.SessionID, cr.InitialWindows[0].BlockIDs[0])
	var re *proto.RejectError
	if !errors.As(err, &re) || re.Reason != proto.RejectSubprotocol {
		t.Errorf("err = %v, want REJECT 0x07", err)
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An unfinished sequence longer than the engine keeps leaves no snapshot:
// the connection is accepted, then closed.
//
// covers: DATA-TERM-007
func TestRexStreamSnapshotFails(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", `printf 'A\033]0;'; head -c 70000 /dev/zero | tr '\0' a; exec cat`))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	time.Sleep(500 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var tk struct {
		Ticket string `json:"ticket"`
	}
	c.call("data.connect", map[string]any{"session_id": sid, "block_id": bid, "data_ref_id": "terminal",
		"subprotocol": proto.DataTerminalRex}, &tk)
	d, err := clientcore.DialData(ctx, ts.ep, tk.Ticket, proto.DataTerminalRex)
	if err != nil {
		t.Fatalf("no ACCEPT: %v", err)
	}
	defer d.Close()
	_, err = d.ReadRaw(ctx)
	if code, reason := closeStatus(err); code != websocket.StatusInternalError || reason != "data provider failed" {
		t.Errorf("close = %d %q (%v)", code, reason, err)
	}
}

// Detaching ends the client's streams in that session, and a ticket used
// after its client detached is accepted, then closed.
//
// covers: DATA-TERM-007, TREE-BOOT-005
func TestRexStreamEndsOnDetach(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("rex", cmdBlock("/bin/sh", "-c", "exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.attach(sid)
	r, err := openRex(t, c, ts.ep, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	c.call("session.detach", map[string]any{"session_id": sid}, nil)
	r.read(5*time.Second, func() bool { return false })
	if code, reason := closeStatus(r.err); code != websocket.StatusGoingAway || reason != "data provider canceled" {
		t.Errorf("after session.detach: %d %q (%v)", code, reason, r.err)
	}

	c.attach(sid)
	var tk struct {
		Ticket string `json:"ticket"`
	}
	c.call("data.connect", map[string]any{"session_id": sid, "block_id": bid, "data_ref_id": "terminal",
		"subprotocol": proto.DataTerminalRex}, &tk)
	c.call("session.detach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := clientcore.DialData(ctx, ts.ep, tk.Ticket, proto.DataTerminalRex)
	if err != nil {
		t.Fatalf("a ticket of a detached client: %v, want ACCEPT then a close", err)
	}
	defer d.Close()
	_, err = d.ReadRaw(ctx)
	if code, reason := closeStatus(err); code != websocket.StatusGoingAway || reason != "data provider canceled" {
		t.Errorf("a ticket of a detached client: %d %q (%v)", code, reason, err)
	}
}

// covers: TERM-PANELMODE-001
func TestPanelInputEncoding(t *testing.T) {
	c := dial(t, startServer(t, nil))
	sid := c.createSession("input", cmdBlock("/bin/cat")).SessionID
	var made struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", sid, "flavor", BrowserFlavor,
		"options", o("working_dir", t.TempDir())), &made)
	method := func(name string, args obj, out any) {
		t.Helper()
		c.call("block.method", o("session_id", sid, "block_id", made.ID, "method", name, "args", args), out)
	}
	// Activate the screen and read the first frame's negotiated modes.
	method("write", o("data", "R"), nil)
	var frame struct{ Content string }
	method("format", o("format", "vt", "extra_kitty_keyboard", true, "extra_modes", true), &frame)
	for _, seq := range []string{"\x1b[=31;1u", "\x1b[?7l", "\x1b[?2031h", "\x1b[?2004h"} {
		if !strings.Contains(frame.Content, seq) {
			t.Errorf("mode %q missing", seq)
		}
	}
	for _, tc := range []struct {
		key  string
		want int
	}{
		{"n", 21}, {"shift+j", 24}, {"space", 18}, {"ctrl+a", 16}, {"up", 16}, {"tab", 12}, {"backspace", 16}, {"esc", 14},
	} {
		var out struct {
			Written int `json:"bytes_written"`
		}
		method("input", o("parts", []any{o("key", tc.key)}), &out)
		if out.Written != tc.want {
			t.Errorf("%s wrote %d bytes, want %d", tc.key, out.Written, tc.want)
		}
	}
}
