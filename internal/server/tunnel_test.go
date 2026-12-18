// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// covers: FWD-BLOCK-004
func TestTunnelRestored(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("keep", cmdBlock("/bin/sh"))
	sock := filepath.Join(dir, "t.sock")
	var made struct {
		BlockID string `json:"block_id"`
	}
	c.call("session.new_block", map[string]any{"session_id": cr.SessionID, "flavor": TunnelListen, "label": "fwd",
		"options": map[string]any{"path": sock, "client_target": "x:1"}}, &made)
	time.Sleep(2 * saveDelay)
	stop()
	if _, err := net.Dial("unix", sock); err == nil {
		t.Fatal("the socket still answers after the server stopped")
	}

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(cr.SessionID)
	var info map[string]any
	c2.call("block.method", map[string]any{"session_id": cr.SessionID, "block_id": made.BlockID, "method": "info"}, &info)
	b, _ := json.Marshal(info)
	if info["address"] != sock || info["client_target"] != "x:1" || info["last_owner"] != nil || !strings.Contains(string(b), `"connections":0`) {
		t.Errorf("restored info = %s", b)
	}
	nc, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("the restored tunnel does not listen: %v", err)
	}
	// Nobody owns it: the connection ends at once.
	_ = nc.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := nc.Read(make([]byte, 1)); n != 0 || err == nil || strings.Contains(err.Error(), "timeout") {
		t.Errorf("read from an unowned tunnel: %d, %v", n, err)
	}
	nc.Close()
}
