// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// A pane whose block is not a terminal says what it is, beside a terminal
// that goes on working.
//
// covers: TUI-RENDER-005
func TestUIOtherPane(t *testing.T) {
	h := startUI(t, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	var blocks struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	h.call("session.list_blocks", map[string]any{"session_id": h.sid}, &blocks)
	h.call("session.new_split", map[string]any{"session_id": h.sid, "anchor_id": blocks.Blocks[0].BlockID,
		"direction": "horizontal", "side": "after",
		"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.onboarding.onboarding", "label": "tour"}}}, nil)
	h.waitText("tour")
	h.waitText("com.superlogical.onboarding.onboard")
	h.waitText("not a terminal")
	if strings.Contains(h.text(), "lost") {
		t.Errorf("the onboarding pane shows as lost:\n%s", h.text())
	}
	h.send("still here\r")
	h.waitText("still here")
}
