// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// covers: TREE-POINTER-001
func TestPanelPointer(t *testing.T) {
	c := dial(t, startServer(t, nil))
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte("sample"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	sess := c.createSession("pointer", cmdBlock("/bin/cat")).SessionID
	var made struct {
		IDs []string `json:"block_ids"`
	}
	c.call("session.new_split", o("session_id", sess, "direction", "horizontal", "side", "after", "layout", o("block", o("flavor", BrowserFlavor, "options", o("working_dir", dir)))), &made)
	b := made.IDs[0]
	args := func(m string, p obj) obj { return o("session_id", sess, "block_id", b, "method", m, "args", p) }
	write := func(s string) { t.Helper(); c.call("block.method", args("write", o("data", s)), nil) }
	write("\x1b[<0;4;3M\x1b[<0;4;3m")
	check := func(want string) {
		t.Helper()
		var got struct{ Items []struct{ Name string } }
		c.call("block.method", args("selected", o()), &got)
		if len(got.Items) != 1 || got.Items[0].Name != want {
			t.Fatalf("got %#v, want %s", got, want)
		}
	}
	check("b.txt")
	write("/\x1b[200~a.txt\x1b[201~\r")
	check("a.txt")
	write("\x1b")
	if pe := c.callErr("block.method", args("clear", o())); pe == nil {
		t.Fatal("panel accepted clear")
	}
	for i := 0; i < 2; i++ {
		for _, act := range []string{"press", "release"} {
			c.call("block.event", o("session_id", sess, "block_id", b, "event", o("type", "mouse", "payload", o("action", act, "button", "left", "x", 3, "y", 1))), nil)
		}
	}
	var list struct{ Blocks []struct{ Flavor string } }
	c.call("session.list_blocks", o("session_id", sess), &list)
	for _, block := range list.Blocks {
		if block.Flavor == ViewerFlavor {
			return
		}
	}
	t.Fatal("double click did not open a file", list)
}

// covers: TREE-POINTER-001
func TestClearRemovesImages(t *testing.T) {
	if !strings.HasSuffix(string(clearScreen([]byte("\x1b[3J"))), "\x1b_Ga=d,d=A,q=2\x1b\\") {
		t.Fatal("missing image deletion")
	}
}

// covers: TREE-HELP-001
func TestPanelShortcutClick(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := dial(t, startServer(t, nil))
	sid := c.createSession("help", cmdBlock("/bin/cat")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", sid, "flavor", BrowserFlavor, "options", o("working_dir", dir)), &id)
	call := func(m string, args obj, out any) {
		c.call("block.method", o("session_id", sid, "block_id", id.ID, "method", m, "args", args), out)
	}
	show := func() int {
		t.Helper()
		call("write", o("data", "?"), nil)
		var reply struct{ Content string }
		call("format", o(), &reply)
		for i, line := range strings.Split(reply.Content, "\n") {
			if strings.Contains(strings.ToLower(line), "select next") {
				return i
			}
		}
		t.Fatalf("no selection shortcut in %q", reply.Content)
		return -1
	}
	hit := func(x, y int, want string) {
		t.Helper()
		for _, action := range []string{"press", "release"} {
			payload := o("action", action, "button", "left", "x", x, "y", y)
			c.call("block.event", o("session_id", sid, "block_id", id.ID,
				"event", o("type", "mouse", "payload", payload)), nil)
		}
		var sel struct{ Items []struct{ Name string } }
		call("selected", o(), &sel)
		if len(sel.Items) != 1 || sel.Items[0].Name != want {
			t.Fatalf("selection: %+v, want %s", sel, want)
		}
		if strings.Contains(strings.ToLower(c.capture(sid, id.ID)), "select next") {
			t.Fatal("popup still open")
		}
	}
	hit(40, show(), "b.txt")
	show()
	hit(0, 1, "b.txt")
	call("resize", o("rows", 5, "columns", 8), nil)
	call("write", o("data", "?jjkk\x1b"), nil)
}
