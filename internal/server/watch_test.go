// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"time"
)

// covers: EVT-ALL-001
func TestAttachAll(t *testing.T) {
	ts := startServer(t, nil)
	sessW, allW := dial(t, ts), dial(t, ts)
	if e := sessW.callErr("session.attach_all", map[string]any{"event_scope": "bogus"}); e == nil || e.Code != "bad_request" {
		t.Fatalf("bad scope: %v, want bad_request", e)
	}
	sessW.call("session.attach_all", map[string]any{"event_scope": "session"}, nil)
	allW.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)

	maker := dial(t, ts)
	cr := maker.createSession("watched", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	sid := cr.SessionID
	isBlockEvent := func(e event) bool { return e.Type == "block_event" && e.Name == "process_changed" }

	got := allW.until(5*time.Second, isBlockEvent)
	types := map[string]bool{}
	for _, e := range got {
		types[e.Type] = true
	}
	if !types["client_joined"] || !types["session_created"] {
		t.Errorf("scope all saw %v, want client_joined and session_created before the block event", types)
	}

	maker.call("session.destroy", map[string]any{"session_id": sid}, nil)
	got = sessW.until(5*time.Second, func(e event) bool { return e.Outer == "session_destroyed" && e.SessionID == sid })
	seen := map[string]bool{}
	for _, e := range got {
		seen[e.Type] = true
	}
	if !seen["session_created"] || !seen["block_closed"] {
		t.Errorf("scope session saw %v, want session_created and block_closed", seen)
	}
	if seen["block_event"] || seen["client_joined"] || seen["client_left"] {
		t.Errorf("scope session saw %v; block events and client changes belong to scope all", seen)
	}
	allW.until(5*time.Second, func(e event) bool { return e.Outer == "session_destroyed" })
	maker.Close()
	allW.until(5*time.Second, func(e event) bool { return e.Type == "client_left" })
}

// covers: TREE-M-LABEL-001
func TestLabelEvents(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("lab", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	c.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	c.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "lab2"}, nil)
	got := c.until(5*time.Second, func(e event) bool { return e.Type == "session_view_changed" })
	if prev := got[len(got)-2]; prev.Type != "session_label_changed" || !strings.Contains(string(prev.Payload), `"label":"lab2"`) {
		t.Errorf("before the view change: %v, want session_label_changed lab2", prev)
	}
	wid := cr.InitialWindows[0].WindowID
	c.call("session.set_window_label", map[string]any{"session_id": cr.SessionID, "window_id": wid, "label": "Main"}, nil)
	got = c.until(5*time.Second, func(e event) bool { return e.Type == "session_view_changed" })
	if prev := got[len(got)-2]; prev.Type != "window_label_changed" || !strings.Contains(string(prev.Payload), `"label":"Main"`) {
		t.Errorf("before the view change: %v, want window_label_changed Main", prev)
	}
}
