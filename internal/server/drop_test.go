// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"testing"
)

// covers: TERM-BATCH-001 TREE-FILES-001
func TestPanelDropAndList(t *testing.T) {
	c := dial(t, startServer(t, nil))
	cr := c.createSession("drops", cmdBlock("/bin/cat"))
	id := cr.InitialWindows[0].BlockIDs[0]
	args := func(m string, p any) obj {
		return o("session_id", cr.SessionID, "block_id", id, "method", m, "args", p)
	}
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "hello"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Status  string
		Entries []struct {
			Name string
			File bool
		}
	}
	c.call("block.method", args("list_dir", o("files", true, "path", d)), &result)
	if result.Status != "ok" || len(result.Entries) != 1 || !result.Entries[0].File {
		t.Fatalf("entries %+v", result)
	}
	c.call("block.method", args("drop", o("items", []obj{o("kind", "text", "mime", "text/plain", "data", []byte("hello"))})), nil)
	if pe := c.callErr("block.method", args("drop", o("items", []obj{o("kind", "file", "name", "../outside")}))); pe == nil {
		t.Error("allowed a drop outside of the destination")
	}
}
