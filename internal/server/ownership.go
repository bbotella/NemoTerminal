// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Block ownership (TREE-OWNER-004 to TREE-OWNER-007). A block has at most one
// owner and a line of clients waiting for it: b.queue, the next owner last.
// A client asks for a block with session.own_block, either taking it at once
// ("take", the owner it displaces goes to the head of the line) or joining
// the line ("request", owning it at once when it has no owner). When an
// owner gives a block up, by session.disown_block, by leaving the session or
// by losing its connection, the block passes to the head of the line.

// ownerEvent emits block_owner_changed for b, which went from prev to its
// current owner (either may be nil). Called with s.mu held.
func (s *Server) ownerEvent(sess *Session, b *Block, prev *conn, reason string) {
	s.syncOwnerKeys(b)
	if b.audio != nil {
		b.audio.stop(false)
		go s.announceAudio(b)
	}
	if b.remote != nil {
		go b.remote.syncOwner()
	}
	ev := o("block_id", b.ID)
	if b.owner != nil {
		b.lastOwner = b.owner.id
		ev = append(ev, kv{"owner", b.owner.id})
	}
	if prev != nil {
		ev = append(ev, kv{"previous", prev.id})
	}
	s.emit(sess, "block_owner_changed", append(ev, kv{"reason", reason}))
	if b.owner != nil && b.term != nil && b.wanted(b.owner) != nil {
		// Applied once s.mu is let go (TERM-RESIZE-005): at once by the
		// request that changed the owner (settleSizes), and here for
		// changes no request waits for, such as a dropped connection.
		go s.applyOwnerSize(b)
	}
}

// unqueue takes c out of b's line, reporting whether it was in it.
func (b *Block) unqueue(c *conn) bool {
	i := slices.Index(b.queue, c)
	if i < 0 {
		return false
	}
	b.queue = slices.Delete(b.queue, i, i+1)
	return true
}

// forgetLost drops what b remembers of c as a lost client.
func (b *Block) forgetLost(c *conn) {
	if b.lostFrom == c {
		b.lostFrom = nil
	}
	if i := slices.Index(b.lostWait, c); i >= 0 {
		b.lostWait = slices.Delete(b.lostWait, i, i+1)
	}
}

// giveUp passes b, owned by c, to the head of its line, or leaves it without
// an owner when nobody waits (TREE-OWNER-006). It reports whether b is
// placed, so that the caller bumps the revision. Called with s.mu held.
func (s *Server) giveUp(sess *Session, b *Block, c *conn, reason string) bool {
	b.owner = nil
	if n := len(b.queue); n > 0 {
		b.owner = b.queue[n-1]
		b.queue = b.queue[:n-1]
	}
	s.ownerEvent(sess, b, c, reason)
	return b.win != nil
}

type ownReq struct {
	SessionID string   `json:"session_id"`
	BlockIDs  []string `json:"block_ids"`
	Mode      string   `json:"mode"`
}

// ownTargets resolves the blocks of an own_block or disown_block request
// for a caller that must be attached to the session itself, not only
// following every session (TREE-OWNER-004). Called with s.mu held.
func (s *Server) ownTargets(c *conn, req ownReq) (*Session, []*Block, *proto.Error) {
	if req.SessionID == "" {
		return nil, nil, proto.Errorf("bad_request", "session_id is required")
	}
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, nil, perr
	}
	if c != nil && !sess.clients[c] {
		if perr := attachedErr(c, sess); perr != nil {
			return nil, nil, perr
		}
		return nil, nil, proto.Errorf("bad_request", "the caller must be a client attached to the session")
	}
	if len(req.BlockIDs) == 0 {
		return sess, sess.allBlocks(), nil
	}
	var blocks []*Block
	for _, id := range req.BlockIDs {
		b, _ := findAnyBlock(sess, id)
		if b == nil {
			return nil, nil, proto.Errorf("bad_request", "block %s is not in the session", id)
		}
		if !slices.Contains(blocks, b) {
			blocks = append(blocks, b)
		}
	}
	return sess, blocks, nil
}

// ownersReply is the reply of own_block and disown_block: each block named,
// with its owner after the call when it has one.
func ownersReply(blocks []*Block) obj {
	out := make([]any, 0, len(blocks))
	for _, b := range blocks {
		e := o("block_id", b.ID)
		if b.owner != nil {
			e = append(e, kv{"owner", b.owner.id})
		}
		out = append(out, e)
	}
	return o("blocks", out)
}

// mOwnBlock implements session.own_block (TREE-OWNER-005).
func (s *Server) mOwnBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req ownReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	switch req.Mode {
	case "":
		req.Mode = "take"
	case "take", "request":
	default:
		return nil, proto.Errorf("bad_request", "unknown mode %q: expected \"take\" or \"request\"", req.Mode)
	}
	s.mu.Lock()
	sess, blocks, perr := s.ownTargets(c, req)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	placed := false
	var changed []*Block
	for _, b := range blocks {
		if b.owner == c {
			continue
		}
		prev := b.owner
		switch {
		case req.Mode == "take":
			b.unqueue(c)
			if prev != nil {
				b.queue = append(b.queue, prev)
			}
		case prev != nil: // a request waits its turn
			if !slices.Contains(b.queue, c) {
				b.queue = append(b.queue, c)
			}
			continue
		}
		if b.lostFrom != nil && b.lostFrom != c {
			// The lost owner is not given the block back; it waits
			// for it when it returns (TREE-OWNER-007).
			b.lostWait = append(b.lostWait, b.lostFrom)
		}
		b.owner, b.lostFrom = c, nil
		b.forgetLost(c)
		s.ownerEvent(sess, b, prev, req.Mode)
		placed = placed || b.win != nil
		changed = append(changed, b)
	}
	if placed {
		s.bump(sess)
	} else {
		s.noteActive(sess)
	}
	reply := ownersReply(blocks)
	s.mu.Unlock()
	s.settleSizes(changed)
	for _, b := range changed {
		if b.term != nil && b.term.ui != nil {
			b.term.ui.start()
		}
	}
	return reply, nil
}

// mDisownBlock implements session.disown_block (TREE-OWNER-006).
func (s *Server) mDisownBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req ownReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	sess, blocks, perr := s.ownTargets(c, req)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	placed := false
	var changed []*Block
	for _, b := range blocks {
		if b.owner != c {
			b.unqueue(c)
			continue
		}
		placed = s.giveUp(sess, b, c, "disown") || placed
		changed = append(changed, b)
	}
	if placed {
		s.bump(sess)
	} else {
		s.noteActive(sess)
	}
	reply := ownersReply(blocks)
	s.mu.Unlock()
	s.settleSizes(changed)
	return reply, nil
}

// desiredSize is the size a client last asked a block to have
// (TERM-RESIZE-005).
type desiredSize struct {
	c            *conn
	cols, rows   int
	cellW, cellH *int
	at           time.Time
}

// wanted is c's desired size of b, or nil. Called with s.mu held.
func (b *Block) wanted(c *conn) *desiredSize {
	for i := range b.desired {
		if b.desired[i].c == c {
			return &b.desired[i]
		}
	}
	return nil
}

// dropDesired forgets the sizes c asked of the blocks of sess, when it
// leaves the session. Called with s.mu held.
func dropDesired(sess *Session, c *conn) {
	for _, b := range sess.allBlocks() {
		b.desired = slices.DeleteFunc(b.desired, func(d desiredSize) bool { return d.c == c })
	}
}

// desiredJSON lists a block's desired sizes, the latest first, for
// block.method size. Called with s.mu held.
func (b *Block) desiredJSON() []any {
	out := make([]any, 0, len(b.desired))
	for _, d := range b.desired {
		out = append(out, o("client_id", d.c.id, "columns", d.cols, "rows", d.rows, "updated_at", d.at.Format(clientTime)))
	}
	return out
}

// requestSize records the size c asks of b, and applies it when c owns b
// or nobody does (TERM-RESIZE-005). A request without a connection is
// applied and not recorded. One from a client that has left the server, or
// left b's session without following every session (the RESIZE of a data
// stream that outlived its client's attachment), is dropped.
func (s *Server) requestSize(c *conn, b *Block, d desiredSize) {
	t := b.term
	if t == nil {
		return
	}
	t.sizeMu.Lock()
	defer t.sizeMu.Unlock()
	s.mu.Lock()
	if c != nil && (!s.conns[c] || (c.watch == "" && !s.inBlockSession(c, b))) {
		s.mu.Unlock()
		return
	}
	apply := c == nil || b.owner == nil || b.owner == c
	if c != nil {
		d.c, d.at = c, time.Now()
		b.desired = slices.DeleteFunc(b.desired, func(e desiredSize) bool { return e.c == c })
		b.desired = append([]desiredSize{d}, b.desired...)
	}
	s.mu.Unlock()
	if apply {
		t.applySize(d, true)
	}
}

// applyOwnerSize gives b the size its owner asked for, when the owner
// asked for one; it runs once ownership changes hands (TERM-RESIZE-005).
// Reading the owner and resizing under t.sizeMu keeps the last change's
// size, however these calls interleave.
func (s *Server) applyOwnerSize(b *Block) {
	t := b.term
	if t == nil {
		return
	}
	t.sizeMu.Lock()
	defer t.sizeMu.Unlock()
	s.mu.Lock()
	var d desiredSize
	ok := false
	if b.owner != nil {
		if w := b.wanted(b.owner); w != nil {
			d, ok = *w, true
		}
	}
	s.mu.Unlock()
	if ok {
		t.applySize(d, false)
	}
}

// settleSizes applies the owners' sizes of blocks whose owner a request
// may have changed, before the request answers (TERM-RESIZE-005). Called
// without s.mu.
func (s *Server) settleSizes(blocks []*Block) {
	for _, b := range blocks {
		if b.term != nil {
			s.applyOwnerSize(b)
		}
	}
}

// applySize resizes the terminal. Unless always is set, a size it already
// has changes nothing. Called with t.sizeMu held.
func (t *termBlock) applySize(d desiredSize, always bool) {
	cols, rows := t.size()
	cw, ch := t.cellSize()
	same := cols == d.cols && rows == d.rows && (d.cellW == nil || (cw == *d.cellW && ch == *d.cellH))
	if same && !always {
		return
	}
	if d.cellW != nil {
		t.cellW.Store(uint32(*d.cellW))
		t.cellH.Store(uint32(*d.cellH))
	}
	t.resizeAnnounced(d.cols, d.rows)
}

// inBlockSession reports whether c is attached to the session holding b.
// Called with s.mu held.
func (s *Server) inBlockSession(c *conn, b *Block) bool {
	for _, sess := range s.sessions {
		if sess.clients[c] {
			if f, _ := findAnyBlock(sess, b.ID); f == b {
				return true
			}
		}
	}
	return false
}
