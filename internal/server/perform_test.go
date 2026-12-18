// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// performAsync starts a client.perform and returns where its outcome goes.
func performAsync(c *evConn, payload map[string]any) chan error {
	ch := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		ch <- c.Call(ctx, "client.perform", payload, nil)
	}()
	return ch
}

// nextCall waits for the next client_perform_requested on c and returns
// its call ID.
func nextCall(t *testing.T, c *evConn) string {
	t.Helper()
	evs := c.until(5*time.Second, isType("client_perform_requested"))
	var p struct {
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	return p.CallID
}

// covers: CFG-PERFORM-002, CFG-PERFORM-003
func TestPerformLimitAndTruncation(t *testing.T) {
	ts := startServer(t, nil)
	target := dial(t, ts)
	var tid string
	ts.srv.mu.Lock()
	for c := range ts.srv.conns {
		tid = c.id // the only client so far
	}
	ts.srv.mu.Unlock()
	asker := dial(t, ts)
	first := performAsync(asker, map[string]any{"client_id": tid, "action": "a"})
	if id := nextCall(t, target); id != "1" {
		t.Fatalf("first call ID = %q", id)
	}
	var waiting []chan error
	for range performMaxWaiting {
		waiting = append(waiting, performAsync(asker, map[string]any{"client_id": tid, "action": "b"}))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ts.srv.mu.Lock()
		n := 0
		for c := range ts.srv.conns {
			if c.id == tid {
				n = len(c.performQ)
			}
		}
		ts.srv.mu.Unlock()
		if n == performMaxWaiting+1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pe := asker.callErr("client.perform", map[string]any{"client_id": tid, "action": "c"})
	if pe.Code != "client_unavailable" || pe.Status != 409 || !strings.HasSuffix(pe.Message, "is busy: 16 requests are already waiting") {
		t.Errorf("17th waiting call: %+v", pe)
	}

	// A long error message is cut at 4096 bytes and marked.
	var out json.RawMessage
	target.call("client.reply", map[string]any{"call_id": "1", "error": map[string]any{"code": "refused", "message": strings.Repeat("é", 3000)}}, &out)
	err := <-first
	fe, ok := err.(*proto.Error)
	if !ok || fe.Code != "refused" || !strings.HasSuffix(fe.Message, "…") || len(fe.Message) > 4096+len("…") {
		t.Fatalf("truncated reply: %v", err)
	}

	// The next call in line is sent once the first is answered.
	if id := nextCall(t, target); id != "2" {
		t.Errorf("next call ID = %q", id)
	}
	target.Close()
	for _, ch := range waiting {
		if err := <-ch; err == nil || err.(*proto.Error).Code != "client_unavailable" {
			t.Errorf("call to a closed target: %v", err)
		}
	}
}

// A Lua action that asks its own client to perform waits on a line of its
// own, so the client can still answer with client.reply, and its other
// requests go on meanwhile.
//
// covers: CFG-PERFORM-002
func TestSelfPerformFromLua(t *testing.T) {
	ts, _ := startConfigServer(t, `rex.action{ name = "selfperform", title = "Self", run = function(ctx)
  local r, err = rex.client.perform{ action = "pane.split", timeout_ms = 5000 }
  return { got = r, err = err }
end }`)
	c := dial(t, ts)
	cr := c.createSession("work", nil)
	ch := make(chan json.RawMessage, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		raw, err := c.CallRaw(ctx, "client.action", map[string]any{"action": "selfperform", "session_id": cr.SessionID})
		if err != nil {
			t.Errorf("client.action: %v", err)
		}
		ch <- raw
	}()
	id := nextCall(t, c)
	var v json.RawMessage
	c.call("server.version", map[string]any{}, &v) // not held up by the action
	c.call("client.reply", map[string]any{"call_id": id, "result": map[string]any{"ok": true}}, nil)
	select {
	case raw := <-ch:
		if !strings.Contains(string(raw), `"ok":true`) {
			t.Errorf("action result = %s", raw)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the action did not finish")
	}
}
