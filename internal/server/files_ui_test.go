// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// covers: TREE-FILES-001 TREE-UI-001
func TestBrowserViewer(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "alpha\nsecond\n")
	write("b.json", `{"key":42}`)
	write(".hidden", "secret")
	c := dial(t, startServer(t, nil))
	cr := c.createSession("ui", cmdBlock("/bin/sleep", "60"))
	s := cr.SessionID
	var made struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", BrowserFlavor, "options", o("working_dir", dir)), &made)
	b := made.ID
	call := func(id, m string, args obj, out any) {
		t.Helper()
		c.call("block.method", o("session_id", s, "block_id", id, "method", m, "args", args), out)
	}
	text := func(id string) string {
		var res struct{ Content string }
		call(id, "format", o(), &res)
		return res.Content
	}
	call(b, "write", o("data", " "), nil)
	var keys struct {
		Actions []struct {
			Action string
			Keys   []string
		}
	}
	call(b, "shortcuts", o(), &keys)
	if len(keys.Actions) < 10 || len(keys.Actions[0].Keys) == 0 {
		t.Fatal("no browser keymap")
	}
	if v := text(b); !strings.Contains(v, "a.txt") || strings.Contains(v, ".hidden") {
		t.Fatalf("browser: %s", v)
	}
	call(b, "filter", o("text", "b.j"), nil)
	var sel struct{ Items []struct{ Name, Path string } }
	call(b, "selected", o(), &sel)
	if len(sel.Items) != 1 || sel.Items[0].Name != "b.json" {
		t.Fatalf("selection: %#v", sel)
	}
	call(b, "rename", o("name", "c.json"), nil)
	path := filepath.Join(dir, "c.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	var result struct {
		ID       string `json:"block_id"`
		Mime     string
		Revision int
	}
	req := o("session_id", s, "items", []obj{o("kind", "file", "path", path)}, "idempotency_key", "open-file")
	c.call("session.open_items", req, &result)
	v := result.ID
	c.call("session.open_items", req, &result)
	if v == "" || result.ID != v || result.Mime != "application/json" {
		t.Fatalf("retry: %+v", result)
	}
	call(v, "write", o("data", " "), nil)
	if content := text(v); !strings.Contains(content, `"key": 42`) {
		t.Errorf("viewer: %s", content)
	}
	call(v, "toggle_hex", o(), nil)
	if !strings.Contains(text(v), "00000000") {
		t.Error("missing hex")
	}
	call(v, "show_view", o("view", "text"), nil)
	write("c.json", "different")
	call(v, "reload", o(), nil)
	if !strings.Contains(text(v), "different") {
		t.Error("missing updated content")
	}
	if err := c.callErr("block.method", o("session_id", s, "block_id", b, "method", "rename", "args", o("name", "../outside"))); err == nil {
		t.Error("accepted a path as a basename")
	}
}

// covers: TREE-FILES-001
func TestViewerSpecialFile(t *testing.T) {
	c := dial(t, startServer(t, nil))
	cr := c.createSession("files", cmdBlock("/bin/sleep", "60"))
	if err := c.callErr("session.open_items", o("session_id", cr.SessionID, "items", []obj{o("kind", "file", "path", "/dev/null")})); err == nil {
		t.Fatal("opened a device")
	}
}
