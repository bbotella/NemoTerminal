// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
)

// covers: TREE-READ-001
func TestPanelDirectoryCancel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "before"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	next := t.TempDir()
	ts := startServer(t, nil)
	c := dial(t, ts)
	sid := c.createSession("folders", nil).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", sid, "flavor", BrowserFlavor, "options", o("working_dir", dir)), &id)
	ts.srv.mu.Lock()
	_, b, _, _ := ts.srv.lookupBlock(blockReq{SessionID: sid, BlockID: id.ID})
	ts.srv.mu.Unlock()
	p := b.term.ui
	p.start()
	call := func(name string, args obj) error {
		t.Helper()
		_, e := p.method(nil, name, rawJSON(args))
		if e != nil {
			return e
		}
		return nil
	}
	for _, m := range []string{"go_to", "filter", "rename", "cancel_read"} {
		if e := call(m, o()); e == nil {
			t.Fatal("accepted", m)
		}
	}
	for _, cancel := range []bool{true, false} {
		finished := make(chan struct{})
		p.mu.Lock()
		p.readFolderLocked(func(ctx context.Context) (*blockui.Browser, error) {
			<-ctx.Done()
			defer close(finished)
			// Even a reader that returns a stale success after cancellation
			// cannot overwrite the next selection.
			return &blockui.Browser{Dir: "stale"}, nil
		})
		p.mu.Unlock()
		if e := call("filter", o("text", "x")); e == nil {
			t.Fatal("filtered a pending read")
		}
		want := dir
		if cancel {
			if e := call("cancel_read", o()); e != nil {
				t.Fatal(e)
			}
		} else {
			if e := call("go_to", o("path", next)); e != nil {
				t.Fatal(e)
			}
			want = next
		}
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Fatal("read still active")
		}
		for until := time.Now().Add(time.Second); ; {
			p.mu.Lock()
			model := p.model.(*blockui.Browser)
			loading, got, sel := model.Loading, model.Dir, model.Selection().Name
			p.mu.Unlock()
			if !loading {
				if got != want || cancel && sel != "before" {
					t.Fatalf("dir=%q selection=%q", got, sel)
				}
				break
			}
			if time.Now().After(until) {
				t.Fatal("still loading")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if e := call("go_to", o("path", filepath.Join(dir, "before"))); e != nil || p.directory() != next {
		t.Fatalf("navigation to file: %v %s", e, p.directory())
	}
}
