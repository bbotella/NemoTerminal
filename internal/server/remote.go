// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A remote session contains only detached blocks. The near side owns the
// layout, labels, IDs and client list. The far side owns programs, files
// and terminal state. Never run a remote request in the local environment.
type remoteKey struct{ local, host string }

type remoteSession struct {
	s     *Server
	key   remoteKey
	label string
	// gate serializes setup, reconnect and retirement. Never wait for it
	// while holding Server.mu. The session tree stays live during network I/O.
	gate chan struct{}
	// Mutable fields below, including the block index, are under Server.mu.
	client     *clientcore.Conn
	id, hostID string
	blocks     map[string]*Block
	guests     map[*conn]*guestRoute
	pending    int
}

type remoteBlock struct {
	group   *remoteSession
	id      string
	ui      blockUI
	api     map[string]any
	closing atomic.Bool
	retired chan struct{}
	streams map[*relayStream]*conn // under Server.mu
	gone    bool                   // original has already been closed by the other end
}

func (s *Server) remoteFor(sess *Session, host string) *remoteSession {
	if s.remotes == nil {
		s.remotes = map[remoteKey]*remoteSession{}
	}
	key := remoteKey{sess.ID, host}
	if g := s.remotes[key]; g != nil {
		return g
	}
	g := &remoteSession{s: s, key: key, label: sess.Label + " (remote)", gate: make(chan struct{}, 1), blocks: map[string]*Block{}}
	s.remotes[key] = g
	return g
}

// newPlacedBlock enters and returns with the tree locked. A new session
// isn't in s.sessions yet. Reject a stale anchor if the caller changed
// the layout before the host answered.
func (s *Server) newPlacedBlock(c *conn, sess *Session, host *string, flavor, label string, raw json.RawMessage, detached bool) (*Block, *proto.Error) {
	if host == nil {
		return s.newBlockOf(c, sess, flavor, label, raw, detached)
	}
	if !strings.HasPrefix(*host, "host:") {
		return nil, proto.Errorf("bad_request", "host ID must start with host: %q", *host)
	}
	if s.stopping || !s.devicePolicy.Remote.Allowed {
		return nil, proto.Errorf("refused", "remote blocks are disabled")
	}
	if s.cfg.NoFS && (flavor == FSFlavor || flavor == BrowserFlavor || flavor == ViewerFlavor) {
		return nil, proto.Errorf("refused", "file access is disabled")
	}
	g := s.remoteFor(sess, *host)
	g.pending++
	before, _ := s.session(sess.ID)
	rev := sess.Revision
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	select {
	case g.gate <- struct{}{}:
	case <-ctx.Done():
		s.mu.Lock()
		g.pending--
		if g.pending == 0 && len(g.blocks) == 0 {
			// Retirement also serializes with a pending close.
			go g.retireIfUnused()
		}
		return nil, hostError(ctx.Err())
	}
	defer func() { <-g.gate }()
	b, e := g.create(ctx, flavor, label, raw)
	s.mu.Lock()
	g.pending--
	if e != nil {
		g.retireEmpty()
		return nil, e
	}
	g.blocks[b.remote.id] = b
	now, _ := s.session(sess.ID)
	if s.stopping || !s.devicePolicy.Remote.Allowed || now != before || sess.Revision != rev || (before == nil && len(s.sessions) >= s.sessionLimit()) {
		b.end()
		return nil, proto.Errorf("conflict", "session changed while opening a remote block")
	}
	return b, nil
}

// connect is called with gate held. Authenticate through the endpoint's
// normal client transport. Check a pinned host identity on every reconnect.
func (g *remoteSession) connect(ctx context.Context) (*clientcore.Conn, *proto.Error) {
	s := g.s
	s.mu.Lock()
	permitted := !s.stopping && s.devicePolicy.Remote.Allowed
	c, sid, identity := g.client, g.id, g.hostID
	s.mu.Unlock()
	if !permitted {
		return nil, proto.Errorf("refused", "remote access is disabled")
	}
	if !disconnected(c) {
		return c, nil
	}
	hosts, _, perr := s.hostList()
	if perr != nil {
		return nil, perr
	}
	var h listedHost
	for _, v := range hosts {
		if v.id == g.key.host {
			h = v
			break
		}
	}
	if h.id == "" {
		return nil, proto.Errorf("not_found", "unknown host %q", g.key.host)
	}
	pinned := h.obj.str("host_id")
	var endpoints []string
	if json.Unmarshal(h.obj.get("endpoints"), &endpoints) != nil || len(endpoints) == 0 {
		endpoints = []string{h.endpoint}
	}
	var last error
	for _, addr := range endpoints {
		ep, err := clientcore.ParseEndpoint(addr)
		if err != nil {
			last = err
			continue
		}
		if ep.Network == "plugin" || ep.Network == "web" {
			ep.NetworkSocket = s.endpoint.Address
		}
		if ep.Network == localipc.Network && ep.Address == s.endpoint.Address {
			return nil, proto.Errorf("conflict", "host %q is this server", h.label)
		}
		peer, err := clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo(s.cfg.Version))
		if err != nil {
			last = err
			continue
		}
		var status struct {
			Instance string `json:"instance_id"`
			Host     string `json:"host_id"`
		}
		if err = peer.Call(ctx, "server.status", nil, &status); err != nil {
			peer.Close()
			last = err
			continue
		}
		if status.Instance == s.instanceID || status.Host == "" || (pinned != "" && status.Host != pinned) || (identity != "" && status.Host != identity) {
			peer.Close()
			return nil, proto.Errorf("conflict", "server identity mismatch on host %q", h.label)
		}
		created := sid == ""
		if created {
			var res struct {
				ID string `json:"session_id"`
			}
			if err = peer.Call(ctx, "session.create", o("label", g.label), &res); err != nil {
				peer.Close()
				return nil, hostError(err)
			}
			sid = res.ID
		}
		if err = peer.Call(ctx, "session.attach", o("session_id", sid), nil); err != nil {
			if created {
				cleanupSession(peer, sid)
			}
			peer.Close()
			return nil, hostError(err)
		}
		// During a disconnection there is no event stream. Reconcile
		// against a complete list before re-requesting ownership.
		var live map[string]bool
		if !created {
			var list struct {
				Blocks []struct {
					ID string `json:"block_id"`
				}
			}
			if err = peer.Call(ctx, "session.list_blocks", o("session_id", sid), &list); err != nil {
				peer.Close()
				return nil, hostError(err)
			}
			if list.Blocks == nil {
				peer.Close()
				return nil, proto.Errorf("block_unavailable", "remote session did not list its blocks")
			}
			live = make(map[string]bool, len(list.Blocks))
			for _, b := range list.Blocks {
				if b.ID == "" {
					peer.Close()
					return nil, proto.Errorf("block_unavailable", "incomplete list of remote blocks")
				}
				live[b.ID] = true
			}
		}
		s.mu.Lock()
		if s.stopping || !s.devicePolicy.Remote.Allowed {
			s.mu.Unlock()
			if created {
				cleanupSession(peer, sid)
			}
			peer.Close()
			return nil, proto.Errorf("refused", "remote access is disabled")
		}
		// Reassert the interest of attached local owners after a
		// reconnect. Request the blocks instead of taking them from
		// a different owner who may have appeared while offline.
		var owned []string
		if !created {
			for id, b := range g.blocks {
				if b.remote.closing.Load() {
					b.remote.gone = !live[id]
					continue
				}
				if !live[id] {
					g.farEvent(b, "block_closed", "", nil)
					continue
				}
				if b.owner != nil && !b.remote.gone {
					owned = append(owned, id)
				}
			}
		}
		if len(owned) > 0 {
			s.mu.Unlock()
			if err = peer.Call(ctx, "session.own_block", o("session_id", sid, "mode", "request", "block_ids", owned), nil); err != nil {
				peer.Close()
				return nil, hostError(err)
			}
			s.mu.Lock()
			if s.stopping || !s.devicePolicy.Remote.Allowed {
				s.mu.Unlock()
				peer.Close()
				return nil, proto.Errorf("refused", "remote access is disabled")
			}
		}
		g.client = peer
		if g.id == "" {
			g.id = sid
			g.hostID = status.Host
		}
		s.mu.Unlock()
		go g.listen(peer, sid)
		return peer, nil
	}
	return nil, proto.Errorf("block_unavailable", "cannot reach host %q: %v", h.label, last)
}

func hostError(err error) *proto.Error {
	var perr *proto.Error
	if errors.As(err, &perr) {
		return perr
	}
	return proto.Errorf("block_unavailable", "remote block: %v", err)
}

func (g *remoteSession) create(ctx context.Context, flavor, label string, opts json.RawMessage) (*Block, *proto.Error) {
	c, e := g.connect(ctx)
	if e != nil {
		return nil, e
	}
	var r struct {
		ID string `json:"block_id"`
	}
	req := o("session_id", g.id, "flavor", flavor)
	if len(opts) > 0 {
		req = append(req, kv{"options", opts})
	}
	if err := c.Call(ctx, "session.new_block", req, &r); err != nil {
		return nil, hostError(err)
	}
	var d struct {
		Block BlockInfo
		API   map[string]any
	}
	ids := o("session_id", g.id, "block_id", r.ID)
	if err := c.Call(ctx, "session.describe_block", ids, &d); err != nil {
		_ = c.Call(ctx, "block.close", ids, nil)
		return nil, hostError(err)
	}
	if label == "" {
		label = d.Block.Label
	}
	rb := &remoteBlock{group: g, id: r.ID, ui: d.Block.blockUI, api: d.API, retired: make(chan struct{})}
	b := &Block{ID: proto.NewID("block"), Label: label, Creator: d.Block.CreatorName, Flavor: flavor, created: time.Now(), remote: rb}
	return b, nil
}

// Get a live connection for an existing block, without re-running it.
// A failed request is never retried, as it may have already taken effect.
func (r *remoteBlock) peer(ctx context.Context) (*clientcore.Conn, *proto.Error) {
	g := r.group
	s := g.s
	s.mu.Lock()
	active := g.blocks[r.id] != nil && !r.gone && !r.closing.Load() && s.devicePolicy.Remote.Allowed && !s.stopping
	c := g.client
	s.mu.Unlock()
	if !active {
		return nil, proto.Errorf("block_unavailable", "remote block is not available")
	}
	if !disconnected(c) {
		return c, nil
	}
	select {
	case g.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, hostError(ctx.Err())
	}
	defer func() { <-g.gate }()
	s.mu.Lock()
	active = g.blocks[r.id] != nil && !r.gone && !r.closing.Load()
	s.mu.Unlock()
	if !active {
		return nil, proto.Errorf("block_unavailable", "remote block has closed")
	}
	return g.connect(ctx)
}

func (r *remoteBlock) forward(method string, payload json.RawMessage) (any, *proto.Error) {
	result, _, e := r.request(method, payload)
	return result, e
}

func (r *remoteBlock) request(method string, payload json.RawMessage) (json.RawMessage, *clientcore.Conn, *proto.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, e := r.peer(ctx)
	if e != nil {
		return nil, nil, e
	}
	fields := readFields(payload)
	if fields == nil {
		return nil, nil, proto.Errorf("bad_request", "missing block arguments")
	}
	fields["session_id"] = rawJSON(r.group.id)
	fields["block_id"] = rawJSON(r.id)
	result, err := c.CallRaw(ctx, method, fields)
	if err != nil {
		return nil, nil, hostError(err)
	}
	return result, c, nil
}

func (g *remoteSession) listen(c *clientcore.Conn, sid string) {
	s := g.s
	for ev := range c.Events() {
		var v struct {
			Type    string
			Payload struct {
				SID   string `json:"session_id"`
				Event struct {
					Type    string
					Payload struct {
						ID      string `json:"block_id"`
						Name    string
						Payload json.RawMessage
					}
				}
			}
		}
		if json.Unmarshal(ev.Payload, &v) != nil || v.Payload.SID != sid {
			continue
		}
		e := v.Payload.Event
		if e.Type != "block_event" && e.Type != "block_closed" && v.Type != "session_destroyed" {
			continue
		}
		s.mu.Lock()
		// A short-lived command can exit while session.new_block's reply
		// is in flight. Let registration finish before routing its event.
		if g.pending > 0 && g.blocks[e.Payload.ID] == nil {
			s.mu.Unlock()
			g.gate <- struct{}{}
			<-g.gate
			s.mu.Lock()
		}
		if g.client != c || s.stopping {
			s.mu.Unlock()
			continue
		}
		if v.Type == "session_destroyed" {
			for _, b := range g.blocks {
				g.farEvent(b, "block_closed", "", nil)
			}
		} else if b := g.blocks[e.Payload.ID]; b != nil {
			g.farEvent(b, e.Type, e.Payload.Name, e.Payload.Payload)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	if g.client == c {
		g.client = nil
		g.guests = nil
		for _, b := range g.blocks {
			b.remote.dropStreams(nil)
		}
	}
	s.mu.Unlock()
	_ = c.Close()
}

func (g *remoteSession) farEvent(b *Block, typ, name string, payload json.RawMessage) {
	s := g.s
	for _, sess := range s.sessions {
		if blk, w := findAnyBlock(sess, b.ID); blk == b {
			if typ == "block_closed" {
				b.remote.gone = true
				s.closeBlock(sess, w, b, "exit")
			} else {
				s.emitBlock(sess, b, name, payload)
			}
			return
		}
	}
}

// Destroy only the empty session we created. Other clients can have
// added blocks to it while it was visible on the far host.
func cleanupSession(c *clientcore.Conn, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var v struct{ Blocks []json.RawMessage }
	if err := c.Call(ctx, "session.list_blocks", o("session_id", id), &v); err == nil && v.Blocks != nil && len(v.Blocks) == 0 {
		_ = c.Call(ctx, "session.destroy", o("session_id", id), nil)
	}
}

func (g *remoteSession) retireIfUnused() {
	g.gate <- struct{}{}
	defer func() { <-g.gate }()
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	if g.s.remotes[g.key] == g {
		g.retireEmpty()
	}
}

// Called with the tree lock and the group's gate held.
func (g *remoteSession) retireEmpty() {
	if g.pending != 0 || len(g.blocks) > 0 {
		return
	}
	delete(g.s.remotes, g.key)
	if c := g.client; c != nil {
		g.client = nil
		sid := g.id
		go func() { cleanupSession(c, sid); _ = c.Close() }()
	}
}

func (r *remoteBlock) end() {
	if r.closing.CompareAndSwap(false, true) {
		go r.retire()
	}
}

// Keep the entry in the group until its close is resolved. Otherwise
// another close (or a new block) could observe an idle group while
// a request on the old connection was still in flight.
func (r *remoteBlock) retire() {
	defer close(r.retired)
	g := r.group
	s := g.s
	g.gate <- struct{}{}
	defer func() { <-g.gate }()
	s.mu.Lock()
	r.dropStreams(nil)
	keep := s.stopping && s.cfg.Restore
	s.mu.Unlock()
	if !keep {
		r.closePeer()
	}
	s.mu.Lock()
	delete(g.blocks, r.id)
	c, sid := g.client, g.id
	empty := g.pending == 0 && len(g.blocks) == 0
	if empty {
		delete(s.remotes, g.key)
		g.client = nil
	}
	s.mu.Unlock()
	if empty && c != nil {
		if !keep {
			cleanupSession(c, sid)
		}
		_ = c.Close()
	}
}

// The only recovery here is for a close of a specific persistent ID.
// Each reconnect first checks the host and lists the original session.
// If the close was received but its reply was lost, that list marks r
// gone and there is nothing to send. Never replay a program's input.
func (r *remoteBlock) closePeer() {
	g, s := r.group, r.group.s
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		s.mu.Lock()
		c, sid := g.client, g.id
		allowed := s.devicePolicy.Remote.Allowed && sid != ""
		mustDial := disconnected(c)
		stop := s.stopping
		s.mu.Unlock()
		if !allowed || (stop && mustDial) {
			return
		}
		if mustDial {
			var e *proto.Error
			c, e = g.connect(ctx)
			if e != nil {
				s.log.Warn("reconnecting to close remote block", "block", r.id, "err", e.Message)
				return
			}
		}
		s.mu.Lock()
		skip := r.gone || !s.devicePolicy.Remote.Allowed || g.client != c || (s.stopping && s.cfg.Restore)
		s.mu.Unlock()
		if skip {
			return
		}
		err := c.Call(ctx, "block.close", o("session_id", sid, "block_id", r.id), nil)
		if err == nil {
			return
		}
		var reply *proto.Error
		if errors.As(err, &reply) || attempt > 0 || ctx.Err() != nil {
			s.log.Warn("closing remote block", "block", r.id, "err", err)
			return
		}
		// An I/O error can precede the event reader noticing the loss.
		s.mu.Lock()
		if g.client == c {
			g.client = nil
			for _, b := range g.blocks {
				b.remote.dropStreams(nil)
			}
		}
		s.mu.Unlock()
		_ = c.Close()
	}
}

// Keep the relay's ownership in step with local clients. Read the current
// state after acquiring the gate, so racing attach/detach events coalesce.
func (r *remoteBlock) syncOwner() {
	g := r.group
	s := g.s
	g.gate <- struct{}{}
	defer func() { <-g.gate }()
	s.mu.Lock()
	b := g.blocks[r.id]
	if b == nil || s.stopping || r.gone || r.closing.Load() || !s.devicePolicy.Remote.Allowed {
		s.mu.Unlock()
		return
	}
	owned := b.owner != nil
	c := g.client
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	method := "session.disown_block"
	if owned {
		method = "session.own_block"
		if disconnected(c) {
			// connect restores the current owners.
			_, _ = g.connect(ctx)
			return
		}
	}
	if c != nil {
		_ = c.Call(ctx, method, o("session_id", g.id, "block_ids", []string{r.id}), nil)
	}
}

func disconnected(c *clientcore.Conn) bool {
	if c == nil {
		return true
	}
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}
