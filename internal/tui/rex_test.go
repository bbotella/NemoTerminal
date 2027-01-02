// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ghostty

package tui

import (
	"testing"

	"github.com/bbotella/NemoTerminal/internal/tui/pane"
)

// The UI shows and types into panes over rex.data.terminal.v1, as it does
// on a Rex server.
//
// covers: TUI-RENDER-004
func TestUIRexPanes(t *testing.T) {
	h := startUIWith(t, Options{paneProtocol: pane.ProtocolRex}, "/bin/sh", "-c", "echo ready; exec cat")
	h.waitText("ready")
	h.send("over rex\r")
	h.waitText("over rex")
}

// covers: TUI-PANEL-001
func TestRexPanelAttach(t *testing.T) {
	exercisePanelAttach(t, Options{paneProtocol: pane.ProtocolRex})
}
