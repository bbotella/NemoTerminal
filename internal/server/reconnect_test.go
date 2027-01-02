// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type welcomeMsg struct {
	Client struct {
		ID      string `json:"id"`
		Token   string `json:"reconnect_token"`
		Resumed *bool  `json:"resumed"`
	} `json:"client"`
}

func parseWelcome(t *testing.T, b []byte) welcomeMsg {
	t.Helper()
	var w welcomeMsg
	if err := json.Unmarshal(b, &w); err != nil {
		t.Fatalf("welcome %q: %v", b, err)
	}
	return w
}

func helloWith(token any, name, label string) string {
	h := map[string]any{"type": "hello", "client": map[string]any{"kind": "app", "platform": "test", "name": name, "version": "1", "label": label}, "api_revision": 31}
	if token != nil {
		h["reconnect_token"] = token
	}
	b, _ := json.Marshal(h)
	return string(b)
}

// covers: SRV-CLIENT-005, PROTO-HELLO-001, PROTO-HELLO-002, SRV-CLIENT-004
func TestReconnectLostClient(t *testing.T) {
	ts := startServer(t, func(c *Config) { c.LostClientTTL = 1500 * time.Millisecond })
	watcher := dial(t, ts)
	sess := watcher.createSession("back", cmdBlock("/bin/sh", "-c", "sleep 600"))
	sid := sess.SessionID
	anchor := sess.InitialWindows[0].BlockIDs[0]
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)
	all := dial(t, ts)
	all.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)

	victim, wb := dialRaw(t, ts.ep, helloWith(nil, "one", "first"))
	w1 := parseWelcome(t, wb)
	if w1.Client.Resumed != nil {
		t.Errorf("a fresh client's welcome has resumed: %s", wb)
	}
	vid := w1.Client.ID
	rawCall(t, victim, "session.attach", map[string]any{"session_id": sid})
	var split struct {
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(rawCall(t, victim, "session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor,
		"direction": "horizontal", "side": "after", "layout": cmdBlock("/bin/sh", "-c", "sleep 600")}), &split)
	owned := split.BlockIDs[0]
	watcher.until(3*time.Second, isType("session_view_changed"))

	victim.ws.CloseNow()
	watcher.until(3*time.Second, func(e event) bool { return e.Type == "session_view_changed" })

	all.call("server.status", nil, nil)
	all.drain()

	// A new connection with the token takes the lost client back.
	back, wb := dialRaw(t, ts.ep, helloWith(w1.Client.Token, "two", "second"))
	w2 := parseWelcome(t, wb)
	if w2.Client.ID != vid || w2.Client.Resumed == nil || !*w2.Client.Resumed {
		t.Fatalf("resuming welcome = %s, want client %s resumed", wb, vid)
	}
	if w2.Client.Token == w1.Client.Token || len(w2.Client.Token) != 22 {
		t.Errorf("resuming welcome reissued token %q", w2.Client.Token)
	}
	evs := watcher.until(3*time.Second, isType("session_view_changed"))
	evs = slices.DeleteFunc(evs, func(e event) bool { return e.Type == "block_event" })
	if got := types(evs); !slices.Equal(got, []string{"client_connection_changed", "block_owner_changed", "session_view_changed"}) {
		t.Fatalf("events on resume = %v", got)
	}
	if e := evs[0]; e.field("client_id") != vid || e.field("connection_state") != "connected" || e.field("connection_lost_at") != "" || e.field("principal") == "" {
		t.Errorf("client_connection_changed = %s", e.Raw)
	}
	if e := evs[1]; e.field("block_id") != owned || e.field("owner") != vid || e.field("reason") != "restore" {
		t.Errorf("block_owner_changed = %s", e.Raw)
	}
	allEvs := all.until(3*time.Second, isType("client_changed"))
	for _, e := range allEvs {
		if e.Type == "client_joined" || e.Type == "client_left" {
			t.Errorf("watchers saw %s on resume", e.Type)
		}
	}

	// The resumed connection is still attached: it hears the session
	// without attaching again, its first event numbered 1, and the
	// client keeps its ID and connection time but takes the new hello's
	// info.
	var insp struct {
		Client struct {
			lostClient
			Info struct {
				Name  string `json:"name"`
				Label string `json:"label"`
			} `json:"info"`
		} `json:"client"`
	}
	_ = json.Unmarshal(rawCall(t, back, "client.inspect", map[string]any{"client_id": vid}), &insp)
	if insp.Client.State != "connected" || !slices.Equal(insp.Client.SessionIDs, []string{sid}) || insp.Client.Info.Name != "two" || insp.Client.Info.Label != "second" {
		t.Errorf("client.inspect after resume = %+v", insp.Client)
	}
	watcher.call("session.set_label", map[string]any{"session_id": sid, "label": "back2"}, nil)
	m := back.read(3 * time.Second)
	if m.Type != "event" || m.Seq == nil || *m.Seq != 1 {
		t.Errorf("first message on the resumed connection = %+v", m)
	}

	// The lost client's timer no longer applies.
	time.Sleep(1700 * time.Millisecond)
	if cl := clientByID(watcher, "client.list", map[string]any{}, vid); cl == nil || cl.State != "connected" {
		t.Errorf("resumed client after the old TTL = %+v", cl)
	}

	// The spent token, an unknown one and one that is not a string make a
	// new client.
	for _, tok := range []any{w1.Client.Token, "nope", 5} {
		_, wb := dialRaw(t, ts.ep, helloWith(tok, "three", ""))
		if w := parseWelcome(t, wb); w.Client.ID == vid || w.Client.Resumed != nil {
			t.Errorf("token %v: welcome %s", tok, wb)
		}
	}
}

// covers: SRV-CLIENT-005
func TestReconnectConnectedClient(t *testing.T) {
	ts := startServer(t, nil)
	watcher := dial(t, ts)
	sess := watcher.createSession("take", cmdBlock("/bin/sh", "-c", "sleep 600"))
	sid := sess.SessionID
	anchor := sess.InitialWindows[0].BlockIDs[0]
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)

	first, wb := dialRaw(t, ts.ep, helloWith(nil, "one", ""))
	w1 := parseWelcome(t, wb)
	rawCall(t, first, "session.attach", map[string]any{"session_id": sid})
	var split struct {
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(rawCall(t, first, "session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor,
		"direction": "horizontal", "side": "after", "layout": cmdBlock("/bin/sh", "-c", "sleep 600")}), &split)
	watcher.until(3*time.Second, isType("session_view_changed"))

	// Taking over a connected client cuts its old connection and keeps
	// its blocks; its sessions hear nothing.
	second, wb := dialRaw(t, ts.ep, helloWith(w1.Client.Token, "one", ""))
	if w := parseWelcome(t, wb); w.Client.ID != w1.Client.ID || w.Client.Resumed == nil {
		t.Fatalf("takeover welcome = %s", wb)
	}
	var blocks struct {
		Blocks []struct {
			ID    string `json:"block_id"`
			Owner string `json:"owner"`
		} `json:"blocks"`
	}
	_ = json.Unmarshal(rawCall(t, second, "session.list_blocks", map[string]any{"session_id": sid}), &blocks)
	for _, b := range blocks.Blocks {
		if b.ID == split.BlockIDs[0] && b.Owner != w1.Client.ID {
			t.Errorf("owner after takeover = %q", b.Owner)
		}
	}
	if _, err := readRaw(first, 2*time.Second); err != nil {
		t.Errorf("old connection after the takeover: %v", err)
	}
	watcher.call("server.status", nil, nil)
	for _, e := range watcher.drain() {
		if e.Type == "client_connection_changed" || e.Type == "block_owner_changed" || e.Type == "client_disconnected" {
			t.Errorf("takeover emitted %s", e.Raw)
		}
	}
}

// covers: SRV-CLIENT-005
func TestReconnectSkipsReownedBlocks(t *testing.T) {
	ts := startServer(t, func(c *Config) { c.LostClientTTL = 5 * time.Second })
	watcher := dial(t, ts)
	sess := watcher.createSession("src", cmdBlock("/bin/sh", "-c", "sleep 600"))
	sid := sess.SessionID
	dst := watcher.createSession("dst", cmdBlock("/bin/sh", "-c", "sleep 600")).SessionID
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)
	watcher.call("session.attach", map[string]any{"session_id": dst}, nil)

	victim, wb := dialRaw(t, ts.ep, helloWith(nil, "one", ""))
	w1 := parseWelcome(t, wb)
	rawCall(t, victim, "session.attach", map[string]any{"session_id": sid})
	var win struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(rawCall(t, victim, "session.new_window", map[string]any{"session_id": sid, "layout": cmdBlock("/bin/sh", "-c", "sleep 600")}), &win)
	victim.ws.CloseNow()
	watcher.until(3*time.Second, func(e event) bool { return e.Type == "block_owner_changed" && e.field("reason") == "lost" })

	// Moving the window to another session changes its block's owner, so
	// the block is not given back.
	watcher.call("session.transfer_window", map[string]any{"session_id": sid, "window_id": win.WindowID, "to_session_id": dst}, nil)
	watcher.until(3*time.Second, func(e event) bool { return e.Type == "block_created" })
	watcher.call("server.status", nil, nil)
	watcher.drain()

	_, wb = dialRaw(t, ts.ep, helloWith(w1.Client.Token, "one", ""))
	if w := parseWelcome(t, wb); w.Client.ID != w1.Client.ID {
		t.Fatalf("welcome = %s", wb)
	}
	evs := watcher.until(3*time.Second, isType("client_connection_changed"))
	time.Sleep(300 * time.Millisecond)
	watcher.call("server.status", nil, nil)
	evs = append(evs, watcher.drain()...)
	for _, e := range evs {
		if e.Type == "block_owner_changed" {
			t.Errorf("a block owned by someone else since the loss was restored: %s", e.Raw)
		}
	}
}

// drain returns the events already received, without waiting.
func (c *evConn) drain() []event {
	var got []event
	for {
		select {
		case e, ok := <-c.Events():
			if !ok {
				return got
			}
			got = append(got, decodeEvent(e.Seq, e.Payload))
		default:
			return got
		}
	}
}

// readRaw reads r until its connection ends, and returns why; nil means
// it was still open after timeout.
func readRaw(r *rawConn, timeout time.Duration) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		_, _, err := r.ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, errors.New("still open")
			}
			return nil, nil
		}
	}
}

// covers: SRV-CLIENT-005
// A token presented by a connection of another user takes nothing back.
func TestReconnectNeedsSameUser(t *testing.T) {
	c := &conn{id: "client:x", principal: Principal{UID: 501}, token: "tok"}
	s := &Server{conns: map[*conn]bool{c: true}}
	if got, handled := s.takeOver("tok", Principal{UID: 502}, nil, proto.ClientInfo{}, "new", proto.APIRevision); handled || got != nil {
		t.Fatalf("another user took the client back: %v %v", got, handled)
	}
	if c.token != "tok" {
		t.Fatalf("the token was spent by another user: %q", c.token)
	}
}
