// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
)

// serverConn returns the server side of the control connection whose
// welcome is welcome.
func serverConn(t *testing.T, ts *testServer, welcome []byte) *conn {
	t.Helper()
	var w proto.Welcome
	if err := json.Unmarshal(welcome, &w); err != nil {
		t.Fatalf("welcome %q: %v", welcome, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ts.srv.mu.Lock()
		for c := range ts.srv.conns {
			if c.id == w.Client.ID {
				ts.srv.mu.Unlock()
				return c
			}
		}
		ts.srv.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("no server connection for client %s", w.Client.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitConnGone waits until the server has dropped c.
func waitConnGone(t *testing.T, ts *testServer, c *conn, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		ts.srv.mu.Lock()
		present := ts.srv.conns[c]
		ts.srv.mu.Unlock()
		if !present {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server still holds the connection %v later", d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// readEventsToClose reads complete messages until the connection ends and
// returns the event seqs in order and the final error.
func readEventsToClose(t *testing.T, ws *websocket.Conn, d time.Duration) ([]int64, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var seqs []int64
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				t.Fatalf("connection still open after %v; read %d events", d, len(seqs))
			}
			return seqs, err
		}
		var m proto.Message
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("partial or malformed message (%d bytes): %v", len(data), err)
		}
		if m.Type == "event" && m.Seq != nil {
			seqs = append(seqs, *m.Seq)
		}
	}
}

// checkConsecutive fails unless seqs are 1, 2, 3, ….
func checkConsecutive(t *testing.T, seqs []int64) {
	t.Helper()
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d (gap or reorder)", i, s, i+1)
		}
	}
}

// covers: SRV-DISPATCH-003
func TestSlowControlClientDisconnected(t *testing.T) {
	ts := startServer(t, nil)
	rc, welcome := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli","platform":"test","name":"slow","version":"0"}}`)
	rc.ws.SetReadLimit(4 << 20)
	sc := serverConn(t, ts, welcome)

	// The client never reads while about 100 MiB of events are queued for
	// it, well past the 64 MiB bound.
	big := strings.Repeat("x", 1<<20)
	for i := 0; i < 100; i++ {
		sc.sendEvent(map[string]any{"type": "test_event", "payload": map[string]any{"i": i, "pad": big}})
		sc.mu.Lock()
		q, closed := sc.queuedBytes, sc.closed
		sc.mu.Unlock()
		if q > maxQueuedBytes {
			t.Fatalf("after %d events the queue holds %d bytes, over the %d bound", i+1, q, maxQueuedBytes)
		}
		if closed {
			break
		}
	}
	sc.mu.Lock()
	closed := sc.closed
	sc.mu.Unlock()
	if !closed {
		t.Fatal("a client 100 MiB behind was not disconnected")
	}
	waitConnGone(t, ts, sc, 30*time.Second)

	// What does arrive is whole messages in seq order, then the close.
	seqs, err := readEventsToClose(t, rc.ws, 30*time.Second)
	checkConsecutive(t, seqs)
	// A client whose socket is full cannot receive a close frame: being
	// disconnected is what counts (SRV-DISPATCH-003).
	if err == nil {
		t.Fatalf("connection still open after %d events", len(seqs))
	}
}

// covers: EVT-STREAM-002, PROTO-EVT-001
func TestEventSeqNoGapsForSlowReader(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("seq", nil)
	rc, _ := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli","platform":"test","name":"slow","version":"0"}}`)
	id := rc.send("session.attach", map[string]any{"session_id": cr.SessionID})
	evs, resp := rc.readUntilResponse(id, 5*time.Second)
	if resp.Error != nil {
		t.Fatalf("attach: %+v", resp.Error)
	}
	// While rc reads nothing, another client makes many changes.
	const n = 500
	for i := 0; i < n; i++ {
		c.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "seq-" + string(rune('a'+i%26))}, nil)
	}
	// A marker request: every event caused above comes before its reply.
	id = rc.send("session.list", nil)
	more, resp := rc.readUntilResponse(id, 20*time.Second)
	if resp.Error != nil {
		t.Fatalf("list: %+v", resp.Error)
	}
	evs = append(evs, more...)
	if len(evs) < n {
		t.Fatalf("got %d events for %d changes: events were dropped", len(evs), n)
	}
	seqs := make([]int64, len(evs))
	for i, e := range evs {
		seqs[i] = e.Seq
	}
	checkConsecutive(t, seqs)
}

// covers: EVT-STREAM-002
func TestEventQueueCountLimit(t *testing.T) {
	ts := startServer(t, nil)
	rc, welcome := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli","platform":"test","name":"slow","version":"0"}}`)
	sc := serverConn(t, ts, welcome)
	// 100,001 small events (about 10 MiB, far below the byte bound) are
	// queued for a client that never reads: nemo queues up to 100,000 and
	// then closes with 1008.
	// Some messages leave the queue for the kernel's socket buffer, so send
	// a margin beyond the limit.
	for i := 0; i <= 110000; i++ {
		sc.sendEvent(map[string]any{"type": "test_event", "payload": map[string]any{"i": i}})
	}
	sc.mu.Lock()
	closed := sc.closed
	sc.mu.Unlock()
	if !closed {
		t.Fatal("a client 110,001 events behind stays connected (EVT-STREAM-002)")
	}
	waitConnGone(t, ts, sc, 30*time.Second)
	seqs, err := readEventsToClose(t, rc.ws, 30*time.Second)
	checkConsecutive(t, seqs)
	// The close frame (1008) is best effort: a client that does not read
	// may only see the connection end (SRV-DISPATCH-003).
	if err == nil {
		t.Error("connection did not end")
	}
}

// covers: PROTO-REQ-005
func TestOversizedMessageClosed1009(t *testing.T) {
	ts := startServer(t, nil)
	rc, welcome := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"cli","platform":"test","name":"big","version":"0"}}`)
	var w proto.Welcome
	if err := json.Unmarshal(welcome, &w); err != nil {
		t.Fatal(err)
	}
	max := w.Limits.MaxMessageBytes
	if max <= 0 {
		t.Fatalf("welcome has no limits.max_message_bytes: %s", welcome)
	}
	// A message of exactly the limit is accepted.
	pad := func(n int) []byte {
		head := []byte(`{"type":"request","id":"r1","method":"session.list","payload":{"pad":"`)
		tail := []byte(`"}}`)
		b := append(head, bytes.Repeat([]byte("a"), n-len(head)-len(tail))...)
		return append(b, tail...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rc.ws.Write(ctx, websocket.MessageText, pad(max)); err != nil {
		t.Fatal(err)
	}
	if m := rc.read(5 * time.Second); m.Type != "response" || m.ID != "r1" || m.Error != nil {
		t.Fatalf("message of exactly max_message_bytes: reply %+v", m)
	}
	// One byte more closes the connection with 1009.
	if err := rc.ws.Write(ctx, websocket.MessageText, pad(max+1)); err != nil {
		t.Fatal(err)
	}
	_, _, err := rc.ws.Read(ctx)
	if got := websocket.CloseStatus(err); got != websocket.StatusMessageTooBig {
		t.Fatalf("after an oversized message: %v (status %d), want close 1009", err, got)
	}
}

// covers: DATA-TERM-003
func TestSlowDataClientDropped(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	// About 12 MiB of output, then a marker; the program then waits.
	cr := c.createSession("flood", cmdBlock("/bin/sh", "-c",
		"stty -echo; read go; yes 0123456789012345678901234567890123456789 | head -c 12000000; echo; echo FLOOD-DONE; exec sleep 600"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	slow, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	// Start the flood through the control channel; slow reads nothing.
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write", "args": map[string]any{"data": "go\n"}}, nil)

	// The program is not slowed down: it finishes all its output while
	// the data client reads nothing, and other clients get answers.
	// (The PTY buffers only a few KiB, so reaching the final sleep means
	// the server read nearly all of the output.) capture is not used: the
	// whole text would exceed the client's message limit.
	deadline := time.Now().Add(60 * time.Second)
	for {
		if p := c.process(sid, bid); p.Child != nil && p.Child.Name == "sleep" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the program did not finish its output while a data client was not reading")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The slow client, once it reads, gets what was queued and then a
	// close with 1008.
	var got int
	var last error
	for {
		f, err := slow.Read(ctx)
		if err != nil {
			last = err
			break
		}
		if f.Kind == proto.FrameOutput {
			got += len(f.Data)
		}
	}
	if ctx.Err() != nil {
		t.Fatal("slow data connection was not closed")
	}
	if code := websocket.CloseStatus(last); code != websocket.StatusPolicyViolation {
		t.Fatalf("slow data connection ended with %v (status %d) after %d output bytes, want close 1008", last, code, got)
	}
	if got >= 12000000 {
		t.Errorf("slow client received all %d bytes; it should have been dropped", got)
	}
	// The block keeps running and a new data connection gets a fresh
	// snapshot.
	d2, err := c.OpenTerminal(ctx, sid, bid)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	f, err := d2.Read(ctx)
	if err != nil || f.Kind != proto.FrameSnapshot {
		t.Fatalf("reattach: frame kind %#x err %v, want a SNAPSHOT", f.Kind, err)
	}
	if !bytes.Contains(f.Data, []byte("FLOOD-DONE")) {
		// The last bytes may still have been on their way.
		readUntil(t, d2, "FLOOD-DONE")
	}
}
