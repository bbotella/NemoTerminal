// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
)

// runServer runs a server on dir until the returned stop function is called.
func runServer(t *testing.T, dir string, restore bool) (*testServer, func()) {
	t.Helper()
	srv, err := New(Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		Version: "test", Restore: restore})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{srv: srv, dir: dir, ep: srv.Endpoint(), done: make(chan error, 1)}
	go func() { ts.done <- srv.Serve(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case <-ts.done:
		case <-time.After(8 * time.Second):
			t.Fatal("Serve did not return")
		}
	}
	t.Cleanup(stop)
	return ts, stop
}

func inspect(c *evConn, id string) map[string]any {
	var v map[string]any
	c.attach(id)
	c.call("session.view", map[string]any{"session_id": id}, &v)
	if inner, ok := v["view"].(map[string]any); ok {
		v = inner
	}
	delete(v, "revision")
	delete(v, "clients")
	return v
}

// covers: PERSIST-SAVE-001, PERSIST-RESTORE-001, PERSIST-RESTORE-002
func TestRestoreTree(t *testing.T) {
	dir := shortDir(t)
	cwd, _ := filepath.EvalSymlinks(shortDir(t))
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	ratio := 0.3
	sh := func(label string) *layout {
		return &layout{Block: &blockSpec{Label: label, Options: map[string]any{
			"command": []string{"/bin/sh"}, "cwd": cwd}}}
	}
	cr := c.createSession("work", &layout{Split: &splitSpec{Direction: "horizontal", Ratio: &ratio,
		Before: sh("left"), After: sh("right")}})
	// A block placed before an older one: list order (creation) differs
	// from layout order, and must survive the restart.
	c.call("session.new_split", map[string]any{"session_id": cr.SessionID, "anchor_id": cr.InitialWindows[0].BlockIDs[0],
		"direction": "vertical", "side": "before", "layout": sh("third")}, nil)
	listed := func(c *evConn) string {
		var r json.RawMessage
		c.call("session.list_blocks", map[string]any{"session_id": cr.SessionID}, &r)
		return string(r)
	}
	// The split's block is c's (TREE-OWNER-001) and ownership is not saved:
	// read the tree once c has gone and released it.
	c.Close()
	r := dial(t, ts)
	r.attach(cr.SessionID)
	blocksBefore := listed(r)
	for deadline := time.Now().Add(3 * time.Second); strings.Contains(blocksBefore, `"owner"`) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		blocksBefore = listed(r)
	}
	time.Sleep(2 * saveDelay)
	before := inspect(r, cr.SessionID)
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	after := inspect(c2, cr.SessionID)
	if got := listed(c2); got != blocksBefore {
		t.Errorf("list_blocks after restart\n got  %s\n want %s", got, blocksBefore)
	}
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) != string(b2) {
		t.Fatalf("restored tree differs\nbefore %s\nafter  %s", b1, b2)
	}
	var rev struct {
		Revision int64 `json:"revision"`
	}
	c2.call("session.view", map[string]any{"session_id": cr.SessionID}, &rev)
	if rev.Revision < generationStep {
		t.Errorf("revision after restore = %d, want ≥ %d", rev.Revision, int64(generationStep))
	}
	// Restored blocks run the user's shell in the saved directory.
	right := cr.InitialWindows[0].BlockIDs[1]
	deadline := time.Now().Add(3 * time.Second)
	for {
		p := c2.process(cr.SessionID, right)
		if p.Child != nil && p.Child.Cwd == cwd {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restored block cwd = %+v, want %s", p.Child, cwd)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// covers: PERSIST-OFF-001
func TestRestoreOff(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, false)
	c := dial(t, ts)
	c.createSession("work", cmdBlock("/bin/sh"))
	stop()
	if matches, _ := filepath.Glob(filepath.Join(dir, "state", "servers", "*", "snapshot.json")); len(matches) > 0 {
		t.Fatalf("snapshot written with restore off: %v", matches)
	}
}

// covers: PERSIST-FORMAT-002
func TestNewerSnapshotKept(t *testing.T) {
	dir := shortDir(t)
	ep := "unix://" + filepath.Join(dir, "s.sock")
	snapDir := persist.Dir(filepath.Join(dir, "state"), ep)
	os.MkdirAll(snapDir, 0o700)
	newer := []byte(`{"version":99,"sessions":[]}`)
	os.WriteFile(filepath.Join(snapDir, "snapshot.json"), newer, 0o600)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	c.createSession("work", cmdBlock("/bin/sh"))
	time.Sleep(2 * saveDelay)
	stop()
	got, _ := os.ReadFile(filepath.Join(snapDir, "snapshot.json"))
	if string(got) != string(newer) {
		t.Fatalf("newer snapshot overwritten: %s", got)
	}
}

// covers: PERSIST-SAVE-001
func TestSaveWhileRunning(t *testing.T) {
	// Without a stop (as after kill -9), the debounced save alone must have
	// written the tree.
	dir := shortDir(t)
	ts, _ := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("live", cmdBlock("/bin/sh"))
	c.call("session.set_label", map[string]any{"session_id": cr.SessionID, "label": "renamed"}, nil)
	snapDir := persist.Dir(filepath.Join(dir, "state"), "unix://"+filepath.Join(dir, "s.sock"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap, _ := persist.Load(snapDir)
		if snap != nil && len(snap.Sessions) == 1 && snap.Sessions[0].Label == "renamed" &&
			snap.Sessions[0].Windows[0].Root.Block.ID == cr.InitialWindows[0].BlockIDs[0] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot not saved while running: %+v", snap)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// covers: PERSIST-FORMAT-003, PERSIST-RESTORE-003, TERM-RESIZE-002
func TestRestoreDamagedInput(t *testing.T) {
	dir := shortDir(t)
	snapDir := persist.Dir(filepath.Join(dir, "state"), "unix://"+filepath.Join(dir, "s.sock"))
	os.MkdirAll(snapDir, 0o700)
	os.WriteFile(filepath.Join(snapDir, "snapshot.json"), []byte(`{"version":1,"sessions":[`), 0o600)
	ts, stop := runServer(t, dir, true)
	dial(t, ts)
	stop()
	if m, _ := filepath.Glob(filepath.Join(snapDir, "snapshot.json.corrupt-*")); len(m) != 1 {
		t.Fatalf("corrupt snapshot not kept aside: %v", m)
	}

	// Duplicate IDs are skipped; a huge saved size is clamped.
	leaf := func(id string) *persist.Node {
		return &persist.Node{Block: &persist.Block{ID: id, Label: "b", Creator: TerminalCreator, Flavor: TerminalShellFlavor,
			Cols: 65535, Rows: 65535}}
	}
	snap := &persist.Snapshot{Generation: 1, Sessions: []persist.Session{
		{ID: "session:1", Label: "a", Windows: []persist.Window{{ID: "window:1", LayerID: "layer:1",
			Root: &persist.Node{SplitID: "split:1", Direction: "vertical", Ratio: 0.5, Before: leaf("block:1"), After: leaf("block:1")}}}},
		{ID: "session:1", Label: "dup", Windows: []persist.Window{{ID: "window:2", LayerID: "layer:2", Root: leaf("block:2")}}},
	}}
	if err := persist.Save(snapDir, snap); err != nil {
		t.Fatal(err)
	}
	ts2, _ := runServer(t, dir, true)
	dial(t, ts2)
	ts2.srv.mu.Lock()
	defer ts2.srv.mu.Unlock()
	if n := len(ts2.srv.sessions); n != 1 {
		t.Fatalf("sessions = %d, want 1", n)
	}
	w := ts2.srv.sessions[0].Windows[0]
	if w.Root.Block == nil || w.Root.Block.ID != "block:1" {
		t.Fatalf("root = %+v, want the single block:1 (duplicate dropped)", w.Root)
	}
	if cols, rows := w.Root.Block.term.vt.Size(); cols > maxGridCols || rows > maxGridRows {
		t.Errorf("restored grid = %dx%d", cols, rows)
	}
}

// covers: TREE-LAYER-007
func TestRestoreLayers(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("work", &layout{Block: &blockSpec{Label: "tiled", Options: map[string]any{"command": []string{"/bin/sh"}}}})
	sid := cr.SessionID
	shell := map[string]any{"block": map[string]any{"flavor": TerminalShellFlavor,
		"options": map[string]any{"command": []string{"/bin/sh"}}}}
	var l1, l2 struct {
		LayerID string `json:"layer_id"`
	}
	c.call("session.new_layer", map[string]any{"session_id": sid, "bounds": []float64{0.1, 0.1, 0.5, 0.5}, "layout": shell, "focus": true}, &l1)
	c.call("session.new_layer", map[string]any{"session_id": sid, "bounds": map[string]float64{"x": 0.2, "y": 0.3, "w": 0.4, "h": 0.5}, "layout": shell}, &l2)
	c.call("session.set_layer_state", map[string]any{"session_id": sid, "layer_id": l2.LayerID, "state": "minimized"}, nil)
	c.Close() // ownership is not saved
	r := dial(t, ts)
	var before map[string]any
	for deadline := time.Now().Add(3 * time.Second); ; {
		before = inspect(r, sid)
		b, _ := json.Marshal(before)
		if !strings.Contains(string(b), `"owner"`) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(2 * saveDelay)
	stop()

	ts2, _ := runServer(t, dir, true)
	after := inspect(dial(t, ts2), sid)
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) != string(b2) {
		t.Fatalf("restored layers differ\nbefore %s\nafter  %s", b1, b2)
	}
	if !strings.Contains(string(b2), `"state":"minimized"`) || strings.Count(string(b2), `"kind":"floating"`) != 2 {
		t.Errorf("layers not restored: %s", b2)
	}
}

// A floating layer's last focused block outlives a restart: showing the
// layer again focuses it.
//
// covers: TREE-LAYER-004, PERSIST-RESTORE-001
func TestRestoreLayerFocus(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	sleep := func() *layout {
		return &layout{Block: &blockSpec{Options: map[string]any{"command": []string{"/bin/sleep", "60"}}}}
	}
	cr := c.createSession("work", sleep())
	sid, a := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	split := func(anchor string) string {
		var r struct {
			BlockIDs []string `json:"block_ids"`
		}
		c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor, "direction": "horizontal", "side": "after",
			"layout": sleep()}, &r)
		return r.BlockIDs[0]
	}
	cID := split(a)
	var fl struct {
		LayerID string `json:"layer_id"`
	}
	c.call("session.float_block", map[string]any{"session_id": sid, "block_id": cID, "bounds": []float64{0.1, 0.1, 0.4, 0.4}}, &fl)
	d := split(cID)
	for _, id := range []string{d, a} {
		c.call("session.focus_block", map[string]any{"session_id": sid, "block_id": id}, nil)
	}
	time.Sleep(2 * saveDelay)
	c.Close()
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(sid)
	c2.call("session.set_layer_state", map[string]any{"session_id": sid, "layer_id": fl.LayerID, "state": "normal", "focus": true}, nil)
	v := inspect(c2, sid)
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"focused_block_id":"`+d+`"`) {
		t.Fatalf("after restart, showing the layer focused other than %s: %s", d, b)
	}
}

// TestRestoreTiledFocus: after a restart, closing the focused floating layer
// returns focus to the tiled block that had it last, not to the first one.
func TestRestoreTiledFocus(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	sleep := func() *layout {
		return &layout{Block: &blockSpec{Options: map[string]any{"command": []string{"/bin/sleep", "60"}}}}
	}
	cr := c.createSession("work", sleep())
	sid, a := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	split := func(anchor string) string {
		var r struct {
			BlockIDs []string `json:"block_ids"`
		}
		c.call("session.new_split", map[string]any{"session_id": sid, "anchor_id": anchor, "direction": "horizontal", "side": "after",
			"layout": sleep()}, &r)
		return r.BlockIDs[0]
	}
	b := split(a)
	cID := split(b)
	var fl struct {
		LayerID string `json:"layer_id"`
	}
	c.call("session.float_block", map[string]any{"session_id": sid, "block_id": cID, "bounds": []float64{0.1, 0.1, 0.4, 0.4}}, &fl)
	for _, id := range []string{b, cID} {
		c.call("session.focus_block", map[string]any{"session_id": sid, "block_id": id}, nil)
	}
	time.Sleep(2 * saveDelay)
	c.Close()
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(sid)
	c2.call("session.close_layer", map[string]any{"session_id": sid, "layer_id": fl.LayerID}, nil)
	v := inspect(c2, sid)
	js, _ := json.Marshal(v)
	if !strings.Contains(string(js), `"focused_block_id":"`+b+`"`) {
		t.Fatalf("after restart, closing the layer focused other than %s: %s", b, js)
	}
}
