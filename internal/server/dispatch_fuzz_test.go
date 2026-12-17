// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Fixed IDs so that the fuzzer can reach the objects of fuzzServer.
const (
	fzSession = "session:00000000-0000-7000-8000-000000000001"
	fzWindow  = "window:00000000-0000-7000-8000-000000000002"
	fzBlock1  = "block:00000000-0000-7000-8000-000000000003"
	fzBlock2  = "block:00000000-0000-7000-8000-000000000004"
	fzSplit   = "split:00000000-0000-7000-8000-000000000005"
	fzClient  = "client:00000000-0000-7000-8000-000000000006"
)

// fuzzMethods are the methods that are safe to call with arbitrary input:
// none of them starts a program, writes to one or stops the server.
var fuzzMethods = []string{
	"server.status", "server.version", "server.whoami", "help.all",
	"session.list", "session.attach", "session.view", "session.list_clients",
	"session.list_blocks", "session.describe_block", "session.focus_window",
	"session.focus_block", "session.zoom_block", "session.set_label",
	"session.set_window_label", "session.set_block_label",
	"session.close_window", "session.destroy", "block.close", "target.resolve",
}

// fuzzServer is a server (not listening) holding one session with one
// window split between two blocks that have no program.
func fuzzServer(t *testing.T) (*Server, *conn) {
	s, err := New(Config{Listen: "/tmp/ns-fuzz-unused.sock"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{srv: s, id: fzClient, connected: time.Now()}
	c.cond = sync.NewCond(&c.mu)
	s.conns[c] = true
	sess := &Session{ID: fzSession, Label: "fuzz", clients: map[*conn]bool{}, Revision: 1}
	b1 := &Block{ID: fzBlock1, Label: "shell", Creator: TerminalCreator, Flavor: TerminalShellFlavor}
	b2 := &Block{ID: fzBlock2, Label: "web", Creator: TerminalCreator, Flavor: TerminalShellFlavor}
	root := &Node{SplitID: fzSplit, Direction: "horizontal", Ratio: 0.5, Before: &Node{Block: b1}, After: &Node{Block: b2}}
	root.Before.parent, root.After.parent = root, root
	w := &Window{ID: fzWindow, LayerID: "layer:00000000-0000-7000-8000-000000000007", Label: "main", Root: root, Focused: fzBlock1, sess: sess}
	b1.win, b2.win = w, w
	sess.Windows, sess.Active = []*Window{w}, w.ID
	s.sessions = []*Session{sess}
	return s, c
}

// FuzzDispatch feeds arbitrary request payloads to the dispatcher. It must
// never panic, every error must carry its code's status, and every reply must
// encode.
//
// covers: SRV-DISPATCH-001, PROTO-REQ-003, PROTO-REQ-004, TREE-M-RESOLVE-001, TREE-M-CLOSE-001, TREE-M-FOCUS-001, TREE-M-LABEL-001
func FuzzDispatch(f *testing.F) {
	seeds := []struct {
		m       uint8
		name    string
		payload string
	}{
		{0, "", ``},
		{5, "", `{"session_id":"` + fzSession + `"}`},
		{6, "", `{"session_id":"` + fzSession + `","bogus":[1,2]}`},
		{9, "", `{"session_id":"` + fzSession + `","block_id":"` + fzBlock2 + `"}`},
		{12, "", `{"session_id":"` + fzSession + `","block_id":"` + fzBlock1 + `","zoomed":true}`},
		{12, "", `{"session_id":"` + fzSession + `","window_id":"` + fzWindow + `"}`},
		{15, "", `{"session_id":"` + fzSession + `","block_id":"` + fzBlock1 + `","label":""}`},
		{16, "", `{"session_id":"` + fzSession + `","window_id":"` + fzWindow + `"}`},
		{17, "", `{"session_id":"` + fzSession + `"}`},
		{18, "", `{"session_id":"` + fzSession + `","block_id":"` + fzBlock1 + `"}`},
		{18, "", `{"session_id":"` + fzSession + `","window_id":"` + fzWindow + `"}`},
		{19, "", `{"kinds":["block","window","session"],"queries":["","1","web","0005","` + fzBlock2 + `"],"scope":{"session":"` + fzBlock1 + `"}}`},
		{19, "", `{"queries":[""],"scope":{"session":"fuzz","window":"x"}}`},
		{255, "x", `{}`},
		{255, "block.event", `null`},
		{3, "", `[`},
		{7, "", `"str"`},
		{4, "", `null`},
	}
	for _, s := range seeds {
		f.Add(s.m, s.name, []byte(s.payload))
	}
	f.Fuzz(func(t *testing.T, m uint8, name string, payload []byte) {
		method := name
		if int(m) < len(fuzzMethods) {
			method = fuzzMethods[m]
		} else if _, ok := methods[method]; ok {
			// Unsafe methods (create, write, stop…) are not fuzzed.
			return
		}
		s, c := fuzzServer(t)
		out, perr := s.dispatch(c, method, json.RawMessage(payload))
		if perr != nil {
			if perr.Status != proto.StatusOf(perr.Code) {
				t.Fatalf("%s: error %+v has the wrong status", method, perr)
			}
			return
		}
		if _, err := json.Marshal(out); err != nil {
			t.Fatalf("%s: reply does not encode: %v", method, err)
		}
		// The tree stays consistent: every window has a root and a focused
		// block in it.
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, sess := range s.sessions {
			for _, w := range sess.Windows {
				if w.Root == nil || w.Root.find(w.Focused) == nil {
					t.Fatalf("%s: window %s lost its layout or focus", method, w.ID)
				}
			}
			if len(sess.Windows) > 0 && findWindow(sess, sess.Active) == nil {
				t.Fatalf("%s: active window %q not in session", method, sess.Active)
			}
		}
	})
}
