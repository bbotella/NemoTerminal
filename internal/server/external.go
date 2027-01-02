// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockplugin"
	"github.com/bbotella/NemoTerminal/internal/blockui"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The block belongs to the session, not the current incarnation of
// the executable. No plugin code is called with Server.mu held.
type externalBlock struct {
	s          *Server
	b          *Block
	name, path string
	flavor     blockFlavor
	api        json.RawMessage
	options    json.RawMessage
	session    string // under Server.mu
	seq        uint64 // under Server.mu
	ownerKeys  atomic.Pointer[ownerKeys]
	lastKeys   string // under Server.mu
	closed     atomic.Bool
	proc       atomic.Pointer[blockplugin.Process]
	streamMu   sync.Mutex
	stream     *blockplugin.Terminal
	snapshotMu sync.Mutex
}

func (s *Server) external(b *Block, sid string, d *programCreator, raw json.RawMessage) *externalBlock {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	b.Creator = d.name
	f := d.flavors[b.Flavor]
	x := &externalBlock{s: s, b: b, name: d.plugin, session: sid, api: d.api, options: raw, flavor: f}
	if proto.IsID(b.ID, "block") && s.cfg.StateDir != "" {
		x.path = filepath.Join(s.cfg.StateDir, "plugins", "snapshots", d.plugin, b.ID)
	}
	b.external = x
	if slices.Contains(f.UI, "terminal") {
		s.newPanel(b, x)
	}
	return x
}

func pluginActor(c *conn) any {
	if c == nil {
		return nil
	}
	return o("client_id", c.id, "principal", c.principal)
}

func (x *externalBlock) create(p *blockplugin.Process, c *conn, restore bool) *proto.Error {
	x.s.mu.Lock()
	sid := x.session
	x.s.mu.Unlock()
	m := map[string]any{
		"type":       "block.create",
		"session_id": sid,
		"block_id":   x.b.ID,
		"creator":    x.b.Creator,
		"flavor":     x.flavor.Name,
		"options":    x.options,
		"timeout_ms": 30000,
	}
	if restore {
		m["type"] = "block.restore"
		if info, err := os.Lstat(x.path); err == nil && info.IsDir() {
			m["dir"] = x.path
		}
	} else if c != nil {
		m["caller"] = pluginActor(c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, e := p.Call(ctx, m)
	return e
}

// newExternal drops and reacquires the tree lock around the create call.
func (s *Server) newExternal(c *conn, sess *Session, b *Block, d *programCreator, raw json.RawMessage) *proto.Error {
	if d.proc == nil || s.stopping {
		return proto.Errorf("block_unavailable", "plugin %q is unavailable", d.plugin)
	}
	var schema any
	_ = json.Unmarshal(d.flavors[b.Flavor].Options, &schema)
	if e := (&nlua.BlockType{Options: schema}).Validate(raw); e != nil {
		return creationError(b.Flavor, e)
	}
	x := s.external(b, sess.ID, d, raw)
	before, _ := s.session(sess.ID)
	rev := sess.Revision
	s.mu.Unlock()
	err := x.create(d.proc, c, false)
	s.mu.Lock()
	if err != nil {
		b.end()
		return err
	}
	x.proc.Store(d.proc)
	now, _ := s.session(sess.ID)
	cur := s.programIndex().flavors[b.Flavor]
	if s.stopping || before != now || sess.Revision != rev || cur == nil || d.proc != cur.proc || before == nil && len(s.sessions) >= s.sessionLimit() {
		b.end()
		return proto.Errorf("conflict", "session or plugin changed during creation")
	}
	return nil
}

func (x *externalBlock) call(c *conn, name string, args json.RawMessage) (any, *proto.Error) {
	return x.callAction(c, name, "", args)
}

func (x *externalBlock) callAction(c *conn, name, action string, args json.RawMessage) (any, *proto.Error) {
	p := x.proc.Load()
	if p == nil || x.closed.Load() {
		return nil, proto.Errorf("block_unavailable", "plugin %q is unavailable", x.name)
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	d := x.s.programIndex().flavors[x.b.Flavor]
	if d == nil || p != d.proc {
		return nil, proto.Errorf("block_unavailable", "plugin has changed")
	}
	def, ok := d.methods[name].(map[string]any)
	if !ok {
		return nil, proto.Errorf("method_not_found", "method not found: %q", name)
	}
	if err := (&nlua.BlockType{Options: def["input_schema"]}).Validate(args); err != nil {
		return nil, proto.Errorf("bad_request", "invalid plugin arguments: %v", err)
	}
	m := map[string]any{"type": "block.call", "method": name, "args": args, "block_id": x.b.ID}
	if action != "" {
		if d.actions[action].method != name {
			return nil, proto.Errorf("conflict", "plugin action changed")
		}
		m["action"] = action
	}
	if c != nil {
		m["caller"] = pluginActor(c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return p.Call(ctx, m)
}

// These events run while holding Server.mu. Process.Send only enqueues.
func (x *externalBlock) event(typ string, payload any) {
	if p := x.proc.Load(); p != nil && !x.closed.Load() {
		x.seq++
		p.Send(o("type", "block.event", "block_id", x.b.ID, "seq", x.seq, "event", o("type", typ, "payload", payload)))
	}
}

func (x *externalBlock) announce() {
	x.event("session_attached", o("session_id", x.session, "block_id", x.b.ID))
	x.refreshKeys(true)
	if x.b.owner != nil {
		x.event("owner_changed", o("block_id", x.b.ID, "owner", x.b.owner.id, "reason", "create"))
	}
}

func (s *Server) processEvent(sess *Session, typ string, payload any) {
	switch typ {
	case "client_connected", "client_disconnected", "block_event", "block_owner_changed", "block_created":
	default:
		return
	}
	if len(s.programIndex().creators) == 0 {
		return
	}
	ev, ok := payload.(obj)
	if !ok || len(ev) == 0 {
		return
	}
	id, _ := ev[0].v.(string)
	if typ == "client_connected" || typ == "client_disconnected" {
		for _, b := range sess.allBlocks() {
			if x := b.external; x != nil {
				x.event(typ, o("client_id", id))
			}
		}
		return
	}
	if b, _ := findAnyBlock(sess, id); b != nil && b.external != nil {
		x := b.external
		switch typ {
		case "block_created":
			x.session = sess.ID
			x.announce()
		case "block_owner_changed":
			x.event("owner_changed", ev)
		default:
			x.event(typ, ev)
		}
	}
}

func closeProgramBlock(p *blockplugin.Process, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = p.Call(ctx, map[string]any{"type": "block.close", "block_id": id, "timeout_ms": 3000})
}

func (x *externalBlock) suspend(p *blockplugin.Process) {
	if !x.proc.CompareAndSwap(p, nil) {
		return
	}
	x.streamMu.Lock()
	if x.stream != nil {
		x.stream.Close()
		x.stream = nil
	}
	x.streamMu.Unlock()
}

func (x *externalBlock) end() {
	if !x.closed.CompareAndSwap(false, true) {
		return
	}
	if p := x.proc.Load(); p != nil {
		go func() { x.suspend(p); closeProgramBlock(p, x.b.ID) }()
	}
}

// A process supplies its own terminal output. There is no local frame
// renderer, key interpreter or shell behind the virtual screen.
func (x *externalBlock) Draw(int, int) []string { return nil }

func (x *externalBlock) Enabled(string) bool { return false }

func (x *externalBlock) Method(m string, a blockui.Args) (any, blockui.Effect, *proto.Error) {
	v, e := x.call(nil, m, rawJSON(a))
	return v, blockui.Effect{}, e
}

func (x *externalBlock) ensureTerminal() (*blockplugin.Terminal, error) {
	x.streamMu.Lock()
	defer x.streamMu.Unlock()
	p := x.proc.Load()
	if p == nil || x.closed.Load() {
		return nil, fmt.Errorf("plugin is unavailable")
	}
	if x.stream != nil {
		return x.stream, nil
	}
	t := x.b.term
	cols, rows := t.vt.Size()
	w, h := t.cellSize()
	size := o("columns", cols, "rows", rows, "cell_width", w, "cell_height", h)
	term := x.s.cfg.Term
	if term == "" {
		term = "xterm-256color"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := p.OpenTerminal(ctx, x.b.ID, size, term)
	if err != nil {
		return nil, err
	}
	if x.closed.Load() || x.proc.Load() != p {
		stream.Close()
		return nil, fmt.Errorf("plugin retired")
	}
	x.stream = stream
	go x.readTerminal(stream, p)
	return stream, nil
}

func (x *externalBlock) readTerminal(st *blockplugin.Terminal, p *blockplugin.Process) {
	defer func() {
		st.Close()
		x.streamMu.Lock()
		if x.stream == st {
			x.stream = nil
		}
		x.streamMu.Unlock()
	}()
	t := x.b.term
	data := make([]byte, 32<<10)
	for {
		n, err := st.Read(data)
		if n > 0 {
			t.outMu.Lock()
			if t.outDone || x.proc.Load() != p {
				t.outMu.Unlock()
				return
			}
			_, _ = t.vt.Write(data[:n])
			t.fanout(data[:n])
			t.outMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (x *externalBlock) write(c *conn, data []byte) (int, error) {
	st, err := x.ensureTerminal()
	if err != nil {
		return 0, err
	}
	var actor []byte
	if c != nil {
		actor = rawJSON(pluginActor(c))
	}
	if err := st.Input(actor, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (t *termBlock) writeFrom(c *conn, data []byte) (int, error) {
	if t.ui != nil {
		return t.ui.inputFrom(c, data)
	}
	return t.write(data)
}
