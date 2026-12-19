// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

// covers: TUI-OPEN-004
func TestRefuseNesting(t *testing.T) {
	_, c := ghosttyServer(t)
	var cr struct {
		SessionID string `json:"session_id"`
	}
	ghCall(t, c, "session.create", map[string]any{"label": "here", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &cr)
	ghCall(t, c, "session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	var bl struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	ghCall(t, c, "session.list_blocks", map[string]any{"session_id": cr.SessionID}, &bl)
	ghCall(t, c, "session.set_block_label", map[string]any{"session_id": cr.SessionID, "block_id": bl.Blocks[0].BlockID, "label": "editor"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := refuseNesting(ctx, c, cr.SessionID, bl.Blocks[0].BlockID)
	if err == nil || !strings.Contains(err.Error(), `pane "editor" (`+bl.Blocks[0].BlockID+`)`) {
		t.Errorf("from one of its panes: %v", err)
	}
	if err := refuseNesting(ctx, c, cr.SessionID, "block:01a28000-0000-7000-8000-000000000000"); err != nil {
		t.Errorf("from a pane elsewhere: %v", err)
	}
	if err := refuseNesting(ctx, c, cr.SessionID, ""); err != nil {
		t.Errorf("outside any pane: %v", err)
	}
}

// covers: TUI-OPEN-001
func TestUISession(t *testing.T) {
	_, c := ghosttyServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// No session at all: one is made.
	sid, err := uiSession(ctx, c, "")
	if err != nil || sid == "" {
		t.Fatalf("with no session: %q %v", sid, err)
	}
	// Asked for by label.
	var cr struct {
		SessionID string `json:"session_id"`
	}
	ghCall(t, c, "session.create", map[string]any{"label": "named", "initial_windows": []any{map[string]any{"layout": sleeper}}}, &cr)
	if got, err := uiSession(ctx, c, "named"); err != nil || got != cr.SessionID {
		t.Errorf("by label: %q %v", got, err)
	}
	// With several and none asked for, one of them.
	if got, err := uiSession(ctx, c, ""); err != nil || (got != sid && got != cr.SessionID) {
		t.Errorf("default: %q %v", got, err)
	}
}
