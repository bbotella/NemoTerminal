// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"
)

// An onboarding block comes back after a restart on the step it was on; an
// fs block placed in a window does not, and its split gives way to the
// other side.
//
// covers: ONBOARD-BLOCK-003 FS-BLOCK-002
func TestOnboardingRestored(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("keep", cmdBlock("/bin/sh"))
	c.attach(cr.SessionID)
	var win struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{"session_id": cr.SessionID, "layout": map[string]any{"split": map[string]any{
		"direction": "horizontal",
		"before":    map[string]any{"block": map[string]any{"flavor": OnboardingFlavor, "options": map[string]any{"step": "theme"}}},
		"after":     map[string]any{"block": map[string]any{"flavor": FSFlavor, "options": map[string]any{"working_dir": "/"}}},
	}}}, &win)
	if len(win.BlockIDs) != 2 {
		t.Fatalf("new_window made %v", win.BlockIDs)
	}
	ob, fsb := win.BlockIDs[0], win.BlockIDs[1]
	var st map[string]any
	c.call("block.method", map[string]any{"session_id": cr.SessionID, "block_id": ob, "method": "set_step", "args": map[string]any{"step": "keys"}}, &st)
	c.call("session.zoom_block", map[string]any{"session_id": cr.SessionID, "block_id": fsb}, nil)
	time.Sleep(2 * saveDelay)
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(cr.SessionID)
	c2.call("block.method", map[string]any{"session_id": cr.SessionID, "block_id": ob, "method": "state"}, &st)
	if st["step"] != "keys" || st["generation"] != float64(1) {
		t.Errorf("restored state = %v, want step keys at generation 1", st)
	}
	var view struct {
		Windows []struct {
			WindowID string `json:"window_id"`
			Focused  string `json:"focused_block_id"`
			Zoomed   string `json:"zoomed_block_id"`
			Layers   []struct {
				Layout struct {
					BlockID string `json:"block_id"`
					Split   any    `json:"split"`
				} `json:"layout"`
			} `json:"layers"`
		} `json:"windows"`
	}
	c2.call("session.view", map[string]any{"session_id": cr.SessionID}, &view)
	found := false
	for _, w := range view.Windows {
		if w.WindowID != win.WindowID {
			continue
		}
		found = true
		if w.Zoomed != "" || w.Focused != ob {
			t.Errorf("focused %q, zoomed %q: want the onboarding block focused and nothing zoomed", w.Focused, w.Zoomed)
		}
		if l := w.Layers[0].Layout; l.BlockID != ob || l.Split != nil {
			t.Errorf("the window's layout is %+v, want the onboarding block alone", l)
		}
	}
	if !found {
		t.Errorf("the window is gone after the restart")
	}
	var blocks struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	c2.call("session.list_blocks", map[string]any{"session_id": cr.SessionID}, &blocks)
	for _, b := range blocks.Blocks {
		if b.BlockID == fsb {
			t.Errorf("the fs block came back")
		}
	}
}
