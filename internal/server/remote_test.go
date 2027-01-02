// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func registerPeer(t *testing.T, c *evConn, ep string) string {
	t.Helper()
	var saved struct {
		Host struct{ ID string }
		ID   string
	}
	c.call("hosts.put", o("host", o("label", "remote", "endpoints", []string{ep})), &saved)
	if saved.Host.ID != "" {
		return saved.Host.ID
	}
	if saved.ID == "" {
		t.Fatal("host id missing")
	}
	return saved.ID
}

// covers: TREE-HOST-001
func TestRemotePlacement(t *testing.T) {
	far := startServer(t, nil)
	near := startServer(t, nil)
	c := dial(t, near)
	other := dial(t, far)
	sid := c.createSession("main", cmdBlock("/bin/sleep", "80")).SessionID
	host := registerPeer(t, c, far.ep.String())
	makePane := func(label string) string {
		var r struct {
			IDs []string `json:"block_ids"`
		}
		opts := o("command", []string{"/bin/sh", "-c", "stty raw -echo; echo REMOTE; exec cat"}, "shell", "none")
		c.call("session.new_split", o("session_id", sid, "direction", "horizontal", "side", "after", "layout", o("block", o("flavor", TerminalShellFlavor, "host", host, "label", label, "options", opts))), &r)
		if len(r.IDs) != 1 {
			t.Fatalf("missing proxy %+v", r)
		}
		return r.IDs[0]
	}
	id, id2 := makePane("p1"), makePane("p2")
	var r struct{ Blocks []BlockInfo }
	c.call("session.list_blocks", o("session_id", sid), &r)
	if len(r.Blocks) != 3 || r.Blocks[1].Host != host || r.Blocks[1].HostID != far.srv.hostID {
		t.Fatalf("placement %+v", r.Blocks)
	}
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string
		}
	}
	other.call("session.list", o(), &list)
	if len(list.Sessions) != 1 || list.Sessions[0].Label != "main (remote)" {
		t.Fatalf("remote session %+v", list)
	}
	rid := list.Sessions[0].ID
	other.attach(rid)
	other.call("session.list_blocks", o("session_id", rid), &r)
	if len(r.Blocks) != 2 || r.Blocks[0].BlockID == id || r.Blocks[0].Placement != "detached" {
		t.Fatalf("remote blocks %+v", r)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !strings.Contains(c.capture(sid, id), "REMOTE") {
		if time.Now().After(deadline) {
			t.Fatal("no remote output")
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.call("session.own_block", o("session_id", sid, "block_id", id), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	stream, err := c.OpenTerminal(ctx, sid, id)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	_, err = stream.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.call("block.method", o("session_id", sid, "block_id", id, "method", "write", "args", o("data", "unique")), nil)
	var buf []byte
	for !bytes.Contains(buf, []byte("unique")) {
		v, err := stream.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, v.Data...)
	}
	if got := other.capture(rid, r.Blocks[0].BlockID); !strings.Contains(got, "unique") {
		t.Fatalf("far %q", got)
	}
	c.call("block.close", o("session_id", sid, "block_id", id), nil)
	c.call("block.close", o("session_id", sid, "block_id", id2), nil)
	for until := time.Now().Add(4 * time.Second); ; {
		list.Sessions = nil
		other.call("session.list", o(), &list)
		if len(list.Sessions) == 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("orphaned remote session %+v", list)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// covers: TREE-HOST-001
func TestRemoteFailureKeepsLocal(t *testing.T) {
	near := startServer(t, nil)
	c := dial(t, near)
	sid := c.createSession("local", nil).SessionID
	host := registerPeer(t, c, near.ep.String())
	for _, h := range []string{host, proto.NewID("host")} {
		got := c.callErr("session.new_block", o("session_id", sid, "host", h, "flavor", TerminalShellFlavor))
		if got == nil {
			t.Fatalf("host %s must fail", h)
		}
	}
	var r struct{ Blocks []json.RawMessage }
	c.call("session.list_blocks", o("session_id", sid), &r)
	if len(r.Blocks) != 0 {
		t.Fatal("unexpected local execution")
	}
}

// covers: TREE-HOST-001
func TestRemoteRestore(t *testing.T) {
	far := startServer(t, nil)
	dir := shortDir(t)
	near, stop := runServer(t, dir, true)
	c := dial(t, near)
	host := registerPeer(t, c, far.ep.String())
	sid := c.createSession("before", cmdBlock("/bin/sleep", "80")).SessionID
	var r struct {
		IDs []string `json:"block_ids"`
	}
	opts := o("command", []string{"/bin/sh", "-c", "echo ALIVE; exec sleep 90"}, "shell", "none")
	c.call("session.new_split", o("session_id", sid, "direction", "horizontal", "side", "after", "layout", o("block", o("flavor", TerminalShellFlavor, "host", host, "options", opts))), &r)
	id := r.IDs[0]
	for deadline := time.Now().Add(4 * time.Second); !strings.Contains(c.capture(sid, id), "ALIVE"); {
		if time.Now().After(deadline) {
			t.Fatal("not started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	pid := c.process(sid, id).Child.PID
	stop()
	again, _ := runServer(t, dir, true)
	after := dial(t, again)
	after.attach(sid)
	if got := after.capture(sid, id); !strings.Contains(got, "ALIVE") {
		t.Fatalf("restored %q", got)
	}
	if p := after.process(sid, id).Child; p == nil || p.PID != pid {
		t.Fatalf("replayed or switched process %+v", p)
	}
	after.call("block.close", o("session_id", sid, "block_id", id), nil)
}

// covers: TREE-RECONNECT-001
func TestRemoteReconnect(t *testing.T) {
	far := startServer(t, nil)
	near := startServer(t, nil)
	c := dial(t, near)
	sid := c.createSession("main", cmdBlock("/bin/sleep", "80")).SessionID
	host := registerPeer(t, c, far.ep.String())
	place := func() string {
		t.Helper()
		var made struct {
			ID string `json:"block_id"`
		}
		opts := o("command", []string{"/bin/sh", "-c", "echo ALIVE; exec sleep 70"}, "shell", "none")
		c.call("session.new_block", o("session_id", sid, "flavor", TerminalShellFlavor, "host", host, "options", opts), &made)
		return made.ID
	}
	id, stale := place(), place()
	c.call("session.own_block", o("session_id", sid, "block_ids", []string{id, stale}), nil)
	near.srv.mu.Lock()
	_, b, _, _ := near.srv.lookupBlock(blockReq{SessionID: sid, BlockID: id})
	g := b.remote.group
	remote := blockReq{SessionID: g.id, BlockID: b.remote.id}
	_, old, _, _ := near.srv.lookupBlock(blockReq{SessionID: sid, BlockID: stale})
	obsolete := blockReq{SessionID: g.id, BlockID: old.remote.id}
	near.srv.mu.Unlock()
	wait := func(what string, fn func() bool) {
		t.Helper()
		for until := time.Now().Add(4 * time.Second); !fn(); {
			if time.Now().After(until) {
				t.Fatalf("timeout: %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	owned := func() bool {
		far.srv.mu.Lock()
		defer far.srv.mu.Unlock()
		_, b, _, e := far.srv.lookupBlock(remote)
		return e == nil && b.owner != nil
	}
	drop := func() {
		near.srv.mu.Lock()
		peer := g.client
		near.srv.mu.Unlock()
		if peer == nil {
			t.Fatal("no control connection")
		}
		_ = peer.Close()
		wait("channel retirement", func() bool {
			near.srv.mu.Lock()
			defer near.srv.mu.Unlock()
			return g.client == nil
		})
	}
	wait("owner", owned)
	wait("other owner", func() bool {
		far.srv.mu.Lock()
		defer far.srv.mu.Unlock()
		_, blk, _, e := far.srv.lookupBlock(obsolete)
		return e == nil && blk.owner != nil
	})
	orig := c.process(sid, id).Child.PID
	drop()
	wait("disconnect", func() bool { return !owned() })
	// A process exited on the far host while both events and data
	// were offline. Its stale ID must not keep the other owner out.
	other := dial(t, far)
	other.attach(remote.SessionID)
	other.call("block.close", o("session_id", remote.SessionID, "block_id", obsolete.BlockID), nil)
	second := place()
	wait("offline close propagated", func() bool {
		near.srv.mu.Lock()
		defer near.srv.mu.Unlock()
		_, _, _, e := near.srv.lookupBlock(blockReq{SessionID: sid, BlockID: stale})
		return e != nil
	})
	if p := c.process(sid, id).Child; p == nil || p.PID != orig {
		t.Fatalf("process changed %+v", p)
	}
	wait("restored owner", owned)
	c.call("block.close", o("session_id", sid, "block_id", second), nil)
	wait("only first remains", func() bool {
		near.srv.mu.Lock()
		defer near.srv.mu.Unlock()
		return len(g.blocks) == 1
	})
	drop()
	c.call("block.close", o("session_id", sid, "block_id", id), nil)
	wait("remote cleanup", func() bool {
		far.srv.mu.Lock()
		defer far.srv.mu.Unlock()
		return len(far.srv.sessions) == 0
	})
}

// covers: TREE-RETIRE-001
func TestRemoteCloseLostReply(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "empty"
		if shared {
			name = "shared"
		}
		t.Run(name, func(t *testing.T) {
			far, near := startServer(t, nil), startServer(t, nil)
			c := dial(t, near)
			sid := c.createSession("near", nil).SessionID
			host := registerPeer(t, c, far.ep.String())
			var made struct {
				ID string `json:"block_id"`
			}
			c.call("session.new_block", o("session_id", sid, "flavor", BrowserFlavor, "host", host), &made)
			near.srv.mu.Lock()
			_, b, _, _ := near.srv.lookupBlock(blockReq{SessionID: sid, BlockID: made.ID})
			r := b.remote
			g := r.group
			peer, rid := g.client, g.id
			near.srv.mu.Unlock()
			var extra struct {
				ID string `json:"block_id"`
			}
			if shared {
				other := dial(t, far)
				other.attach(rid)
				other.call("session.new_block", o("session_id", rid, "flavor", BrowserFlavor), &extra)
			}
			// Delay the peer so that a disconnect can occur after writing a
			// request, but before reading a response. The peer may or may not
			// have seen the request by the time the stream closes.
			func() {
				g.gate <- struct{}{}
				far.srv.mu.Lock()
				defer far.srv.mu.Unlock()
				n := peer.Requests()
				func() {
					defer func() { <-g.gate }()
					c.call("block.close", o("session_id", sid, "block_id", made.ID), nil)
				}()
				for until := time.Now().Add(2 * time.Second); peer.Requests() == n; {
					if time.Now().After(until) {
						t.Fatal("no close sent")
					}
					time.Sleep(time.Millisecond)
				}
				near.srv.mu.Lock()
				if g.blocks[r.id] != b {
					t.Error("remote block forgotten before acknowledgment")
				}
				near.srv.mu.Unlock()
				for ch := range far.srv.conns {
					ch.closeNow()
				}
				select {
				case <-peer.Done():
				case <-time.After(2 * time.Second):
					t.Fatal("channel still active")
				}
			}()
			select {
			case <-r.retired:
			case <-time.After(6 * time.Second):
				t.Fatal("did not retire")
			}
			far.srv.mu.Lock()
			defer far.srv.mu.Unlock()
			session, err := far.srv.session(rid)
			if !shared {
				if err == nil {
					t.Errorf("orphaned remote session with %d blocks", len(session.allBlocks()))
				}
				return
			}
			if err != nil {
				t.Fatal("closed another client's session")
			}
			if left := session.allBlocks(); len(left) != 1 || left[0].ID != extra.ID {
				t.Fatalf("expected only the unrelated block, got %d blocks", len(left))
			}
		})
	}
}
