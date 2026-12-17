// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// rawCall sends a request on a raw connection and returns its response.
func rawCall(t *testing.T, r *rawConn, method string, payload any) json.RawMessage {
	t.Helper()
	id := r.send(method, payload)
	_, m := r.readUntilResponse(id, 5*time.Second)
	if m.Error != nil {
		t.Fatalf("%s: %v", method, m.Error)
	}
	return m.Payload
}

type lostClient struct {
	ID          string   `json:"client_id"`
	State       string   `json:"connection_state"`
	LostAt      string   `json:"connection_lost_at"`
	SessionIDs  []string `json:"session_ids"`
	ConnectedAt string   `json:"connected_at"`
}

func clientByID(c *evConn, method string, payload any, id string) *lostClient {
	c.t.Helper()
	var out struct {
		Clients []lostClient `json:"clients"`
	}
	c.call(method, payload, &out)
	for i := range out.Clients {
		if out.Clients[i].ID == id {
			return &out.Clients[i]
		}
	}
	return nil
}

// covers: SRV-CLIENT-004, TREE-OWNER-002, SRV-CLIENT-001
func TestLostClient(t *testing.T) {
	ts := startServer(t, func(c *Config) { c.LostClientTTL = 1500 * time.Millisecond })
	watcher := dial(t, ts)
	sess := watcher.createSession("lost", cmdBlock("/bin/sh", "-c", "sleep 600"))
	sid := sess.SessionID
	anchor := sess.InitialWindows[0].BlockIDs[0]
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)
	all := dial(t, ts)
	all.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)

	hello := `{"type":"hello","client":{"kind":"app","platform":"test","name":"victim","version":"1","label":"victim"}}`
	victim, welcome := dialRaw(t, ts.ep, hello)
	var w struct {
		Client struct {
			ID string `json:"id"`
		} `json:"client"`
	}
	_ = json.Unmarshal(welcome, &w)
	vid := w.Client.ID
	rawCall(t, victim, "session.attach", map[string]any{"session_id": sid})
	var split struct {
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(rawCall(t, victim, "session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor,
		"direction": "horizontal", "side": "after", "layout": cmdBlock("/bin/sh", "-c", "sleep 600")}), &split)
	owned := split.BlockIDs[0]
	watcher.until(3*time.Second, func(e event) bool { return e.Type == "block_owner_changed" && e.field("reason") == "create" })
	watcher.until(3*time.Second, isType("session_view_changed"))

	// A client attached to nothing leaves at once when its connection drops.
	loner, _ := dialRaw(t, ts.ep, `{"type":"hello","client":{"kind":"app","platform":"test","name":"loner","version":"1"}}`)
	loner.ws.CloseNow()
	all.until(3*time.Second, func(e event) bool { return e.Type == "client_left" })

	// The victim drops without closing: it is lost, its block is released.
	before := time.Now()
	victim.ws.CloseNow()
	evs := watcher.until(3*time.Second, isType("session_view_changed"))
	evs = slices.DeleteFunc(evs, func(e event) bool { return e.Type == "block_event" })
	if got := types(evs); !slices.Equal(got, []string{"client_connection_changed", "block_owner_changed", "session_view_changed"}) {
		t.Fatalf("events on loss = %v", got)
	}
	if e := evs[0]; e.field("client_id") != vid || e.field("connection_state") != "lost" || e.field("connection_lost_at") == "" || e.field("principal") == "" {
		t.Errorf("client_connection_changed = %s", e.Raw)
	}
	if e := evs[1]; e.field("block_id") != owned || e.field("previous") != vid || e.field("reason") != "lost" || e.field("owner") != "" {
		t.Errorf("block_owner_changed = %s", e.Raw)
	}

	cl := clientByID(watcher, "client.list", map[string]any{}, vid)
	if cl == nil || cl.State != "lost" || !slices.Equal(cl.SessionIDs, []string{sid}) {
		t.Fatalf("client.list entry = %+v", cl)
	}
	lostAt, err := time.Parse(time.RFC3339Nano, cl.LostAt)
	if err != nil || lostAt.Before(before.Add(-time.Second)) {
		t.Errorf("connection_lost_at = %q (%v)", cl.LostAt, err)
	}
	if cl := clientByID(watcher, "session.list_clients", map[string]any{"session_id": sid}, vid); cl == nil || cl.State != "lost" || cl.LostAt == "" {
		t.Errorf("session.list_clients entry = %+v", cl)
	}
	var insp struct {
		Client lostClient `json:"client"`
	}
	watcher.call("client.inspect", map[string]any{"client_id": vid}, &insp)
	if insp.Client.State != "lost" {
		t.Errorf("client.inspect = %+v", insp.Client)
	}
	var res struct {
		Results []struct {
			Status string `json:"status"`
		} `json:"results"`
	}
	watcher.call("target.resolve", map[string]any{"kinds": []string{"client"}, "queries": []string{"victim"}}, &res)
	if len(res.Results) != 1 || res.Results[0].Status != "resolved" {
		t.Errorf("resolving a lost client: %+v", res.Results)
	}
	pe := watcher.callErr("client.perform", map[string]any{"client_id": vid, "action": "x"})
	if pe.Code != "client_unavailable" || pe.Status != 409 || pe.Message != `"victim" is waiting to reconnect` {
		t.Errorf("client.perform on a lost client: %+v", pe)
	}

	// After the TTL it leaves: client_disconnected, then client_left.
	evs = watcher.until(5*time.Second, isType("client_disconnected"))
	if e := evs[len(evs)-1]; e.field("client_id") != vid {
		t.Errorf("client_disconnected = %s", e.Raw)
	}
	if time.Since(before) < 1400*time.Millisecond {
		t.Errorf("lost client left after %v, before its TTL", time.Since(before))
	}
	all.until(3*time.Second, func(e event) bool { return e.Type == "client_left" && e.field("client_id") == vid })
	if cl := clientByID(watcher, "client.list", map[string]any{}, vid); cl != nil {
		t.Errorf("client still listed after its TTL: %+v", cl)
	}

	// A connection closed properly leaves at once.
	clean, _ := dialRaw(t, ts.ep, hello)
	rawCall(t, clean, "session.attach", map[string]any{"session_id": sid})
	clean.ws.Close(websocket.StatusNormalClosure, "")
	evs = watcher.until(3*time.Second, isType("client_disconnected"))
	if slices.Contains(types(evs), "client_connection_changed") {
		t.Errorf("a clean close made the client lost: %v", types(evs))
	}
}
