// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"
	"time"
)

// covers: FS-BLOCK-002
func TestFSBlockNotKept(t *testing.T) {
	dir := shortDir(t)
	ts, stop := runServer(t, dir, true)
	c := dial(t, ts)
	cr := c.createSession("keep", cmdBlock("/bin/sh"))
	var made struct {
		BlockID string `json:"block_id"`
	}
	c.call("session.new_block", map[string]any{"session_id": cr.SessionID, "flavor": FSFlavor, "options": map[string]any{"working_dir": "/"}}, &made)
	perr := c.callAny("block.method", map[string]any{"session_id": cr.SessionID, "block_id": made.BlockID, "method": "write", "args": map[string]any{"data": "x"}})
	if perr == nil || perr.Code != "method_not_found" || perr.Message != `method not found: "write"` {
		t.Errorf("write on an fs block: %+v", perr)
	}
	time.Sleep(2 * saveDelay)
	stop()

	ts2, _ := runServer(t, dir, true)
	c2 := dial(t, ts2)
	c2.attach(cr.SessionID)
	var lb json.RawMessage
	c2.call("session.list_blocks", map[string]any{"session_id": cr.SessionID}, &lb)
	var blocks struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	_ = json.Unmarshal(lb, &blocks)
	for _, b := range blocks.Blocks {
		if b.Flavor == FSFlavor {
			t.Errorf("an fs block came back: %s", lb)
		}
	}
}
