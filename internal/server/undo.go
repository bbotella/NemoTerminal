// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ---- undoable close (TREE-UNDO-001 .. TREE-UNDO-004) ------------------------

// undoHold is how long an undoable close can be undone: 60 seconds, as
// measured on the reference (TREE-UNDO-001).
var undoHold = 60 * time.Second

// Clients on the original protocol opt in with a boolean. Explicit
// seconds take precedence and are clamped before converting to Duration.
type undoOptions struct {
	Undoable bool `json:"undoable"`
	Seconds  int  `json:"undoable_for_secs"`
}

func (u undoOptions) duration() time.Duration {
	if u.Seconds > 0 {
		return time.Duration(min(600, u.Seconds)) * time.Second
	}
	if u.Seconds == 0 && u.Undoable {
		return undoHold
	}
	return 0
}

// undoEntry is one close a client may undo. Its blocks keep running, in no
// window, until it is undone or freed.
type undoEntry struct {
	kind   string // "block", "window" or "session"
	owner  *conn
	sess   *Session
	win    *Window // the window to bring back, or the block's window
	index  int     // the window's place in its session, or the session's
	blocks []*Block
	// Where a block was: its parent split, which side of it, and the
	// sibling (a block or split ID) that took the split's place.
	splitID, direction, side, sibling string
	ratio                             float64
	// layer is the floating layer a held pane was alone in, and at its
	// place back to front.
	layer *Layer
	timer *time.Timer
}

// holding reports whether c may make its closes in sess undoable: only a
// client attached to the session can (TREE-UNDO-001). Called with s.mu held.
func holding(c *conn, sess *Session) bool {
	return c != nil && sess.clients[c]
}

// pushUndo records e for its owner and starts its clock. Called with s.mu
// held.
func (s *Server) pushUndo(e *undoEntry, hold time.Duration) {
	if s.undo == nil {
		s.undo = map[*conn][]*undoEntry{}
	}
	s.undo[e.owner] = append(s.undo[e.owner], e)
	e.timer = time.AfterFunc(hold, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.freeUndo(e)
	})
}

// holdBlock takes a placed block out of its window without ending it
// (TREE-UNDO-001). The last block of a window takes the window with it, and
// undoing brings the window back. Called with s.mu held.
func (s *Server) holdBlock(c *conn, sess *Session, w *Window, b *Block, hold time.Duration) int64 {
	n := w.find(b.ID)
	if n == nil || len(w.blocks()) == 1 {
		s.holdWindow(c, sess, w, hold)
		return sess.Revision
	}
	if n.parent == nil {
		// A whole layout of a window that has other panes: the tiled one,
		// or a floating layer of its own.
		e := &undoEntry{kind: "block", owner: c, sess: sess, win: w, blocks: []*Block{b}}
		if l := w.layerOf(b.ID); l != nil {
			e.layer, e.index = l, slices.Index(w.Floating, l)
		}
		removeBlock(w, b)
		b.win = nil
		s.pushUndo(e, hold)
		return s.bump(sess)
	}
	p := n.parent
	e := &undoEntry{kind: "block", owner: c, sess: sess, win: w, blocks: []*Block{b},
		splitID: p.SplitID, direction: p.Direction, ratio: p.Ratio, side: "before"}
	sib := p.After
	if p.After == n {
		e.side, sib = "after", p.Before
	}
	e.sibling = sib.SplitID
	if sib.Block != nil {
		e.sibling = sib.Block.ID
	}
	removeBlock(w, b)
	b.win = nil
	s.pushUndo(e, hold)
	return s.bump(sess)
}

// holdWindow takes a window out of its session without ending its blocks
// (TREE-UNDO-001). Called with s.mu held.
func (s *Server) holdWindow(c *conn, sess *Session, w *Window, hold time.Duration) {
	e := &undoEntry{kind: "window", owner: c, sess: sess, win: w, index: windowOrdinal(sess, w) - 1, blocks: w.blocks()}
	s.removeWindow(sess, w)
	for _, b := range e.blocks {
		b.win = nil
	}
	s.pushUndo(e, hold)
	s.bump(sess)
}

// hideSession destroys a session for everyone but keeps it, and its
// programs, so that c can bring it back (TREE-UNDO-002). Called with s.mu
// held.
func (s *Server) hideSession(c *conn, sess *Session, hold time.Duration) {
	e := &undoEntry{kind: "session", owner: c, sess: sess, index: slices.Index(s.sessions, sess), blocks: sess.allBlocks()}
	for cl := range sess.clients {
		s.releaseOwned(sess, cl, "disconnect")
		if cl != c {
			s.freeUndoIn(cl, sess) // they left it (TREE-UNDO-003)
		}
	}
	gone := o("type", "session_destroyed", "payload", o("session_id", sess.ID))
	for cl := range sess.clients {
		cl.sendEvent(gone)
	}
	s.watchers(gone, false, sess.clients)
	sess.clients = map[*conn]bool{}
	s.sessions = slices.DeleteFunc(s.sessions, func(x *Session) bool { return x == sess })
	s.pushUndo(e, hold)
	s.requestSave()
}

// freeUndo ends what e holds and forgets it. Blocks of a live session are
// announced with block_closed; a hidden session was already destroyed for
// everyone, so it ends silently (TREE-UNDO-003). Called with s.mu held.
func (s *Server) freeUndo(e *undoEntry) {
	list := s.undo[e.owner]
	i := slices.Index(list, e)
	if i < 0 {
		return
	}
	s.undo[e.owner] = slices.Delete(list, i, i+1)
	e.timer.Stop()
	live := e.kind != "session" && slices.Contains(s.sessions, e.sess)
	for _, b := range e.blocks {
		if live {
			s.emit(e.sess, "block_closed", b.eventFields("request"))
		}
		b.end()
	}
}

// freeUndoIn frees c's closes in sess, as when c leaves it; a hidden
// session c destroyed stays undoable (TREE-UNDO-003). Called with s.mu held.
func (s *Server) freeUndoIn(c *conn, sess *Session) {
	for _, e := range slices.Clone(s.undo[c]) {
		if e.sess == sess && e.kind != "session" {
			s.freeUndo(e)
		}
	}
}

// freeAllUndo frees every close of c, as when c is gone; with c nil, every
// close held in sess, as when sess is destroyed for good. Called with s.mu
// held.
func (s *Server) freeAllUndo(c *conn, sess *Session) {
	for owner, list := range s.undo {
		for _, e := range slices.Clone(list) {
			if (c != nil && owner == c) || (sess != nil && e.sess == sess) {
				s.freeUndo(e)
			}
		}
	}
}

// heldBlocks lists every block an undoable close holds, for the server's
// stop. Called with s.mu held.
func (s *Server) heldBlocks() []*Block {
	var out []*Block
	for _, list := range s.undo {
		for _, e := range list {
			out = append(out, e.blocks...)
		}
	}
	return out
}

// mUndoClose implements client.undo_close (TREE-UNDO-004).
func (s *Server) mUndoClose(c *conn, payload json.RawMessage) (any, *proto.Error) {
	if _, ok := readFields(payload)["client_id"]; ok {
		return nil, proto.Errorf("bad_request", `client undo close request: decoding client.undo_close input: "client_id" is not accepted: the request always acts as the calling client, %s`, c.id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A close whose programs have all ended is dropped, and the one before
	// it is undone instead (TREE-UNDO-005).
	var e *undoEntry
	for e == nil {
		list := s.undo[c]
		if len(list) == 0 {
			return nil, proto.Errorf("not_found", "nothing to undo")
		}
		e = list[len(list)-1]
		s.undo[c] = list[:len(list)-1]
		e.timer.Stop()
		if !s.pruneHeld(e) {
			e = nil
		}
	}
	sess := e.sess
	var w *Window
	switch e.kind {
	case "session":
		s.sessions = slices.Insert(s.sessions, min(e.index, len(s.sessions)), sess)
		s.watchers(o("type", "session_created", "payload", o("session", o("session_id", sess.ID, "label", sess.Label))), false, nil)
		if i := slices.Index(s.sessions, sess); i < len(s.sessions)-1 {
			s.watchers(o("type", "session_moved", "payload", o("session_id", sess.ID, "before_session_id", s.sessions[i+1].ID)), false, nil)
		}
		s.requestSave()
		w = sess.activeWindow()
		out := o("session_id", sess.ID)
		if w != nil {
			out = append(out, kv{"window_id", w.ID}, kv{"block_id", w.Focused})
		}
		return out, nil
	case "window":
		w = e.win
		sess.Windows = slices.Insert(sess.Windows, min(e.index, len(sess.Windows)), w)
		s.emit(sess, "window_created", o("window_id", w.ID, "label", w.Label))
	case "block":
		w = s.unholdBlock(e)
	}
	for _, b := range e.blocks {
		b.win = w
	}
	if e.kind == "window" {
		// A window comes back as it was: its focus and both zooms
		// (bump's fixZoom drops one whose block is gone), as observed.
		if b, _ := findBlock(sess, w.Focused); b == nil || w.find(w.Focused) == nil {
			w.Focused = e.blocks[0].ID
		}
	} else {
		// A block comes back focused. A floating zoom ends, and the tiled
		// zoom too when the block comes back into the tiled layer
		// (observed).
		w.FloatZoomed = ""
		if w.Root.find(e.blocks[0].ID) != nil {
			w.Zoomed = ""
		}
		w.Focused = e.blocks[0].ID
	}
	if sess.Active != w.ID || e.kind == "window" {
		sess.Active = w.ID
		s.emit(sess, "active_window_changed", o("window_id", w.ID))
	}
	s.bump(sess)
	// The caller owns what comes back (TREE-UNDO-004).
	for _, b := range e.blocks {
		prev := b.owner
		if prev == c {
			prev = nil // no "previous" when it was the caller's already
		}
		b.unqueue(c)
		b.owner = c
		s.ownerEvent(sess, b, prev, "take")
	}
	s.bump(sess)
	s.noteFocus(c, sess) // the restored focus is recorded for the caller (observed)
	return o("session_id", sess.ID, "window_id", w.ID, "block_id", w.Focused), nil
}

// ended reports whether b's program has ended and b would have closed
// with it, had it been in view.
func ended(b *Block) bool {
	t := b.term
	if t == nil {
		return false
	}
	select {
	case <-t.procDone: // reaped: no need to wait for its last output
		return t.closeOnExit
	default:
		return false
	}
}

// pruneHeld drops the blocks of e whose programs ended while held, as
// block_closed in a session in view, and reports whether anything is left
// to bring back (TREE-UNDO-005). Called with s.mu held.
func (s *Server) pruneHeld(e *undoEntry) bool {
	var gone []*Block
	e.blocks = slices.DeleteFunc(e.blocks, func(b *Block) bool {
		if ended(b) {
			gone = append(gone, b)
			return true
		}
		return false
	})
	for _, b := range gone {
		switch e.kind {
		case "window":
			removeBlock(e.win, b)
		case "session":
			s.pruneHidden(e.sess, b)
		}
		if e.kind != "session" {
			s.emit(e.sess, "block_closed", b.eventFields("request"))
		}
		b.end()
	}
	return e.kind == "session" || len(e.blocks) > 0
}

// pruneHidden takes b out of a hidden session, with no events, since no one
// sees the session; a window left empty goes too. Called with s.mu held.
func (s *Server) pruneHidden(sess *Session, b *Block) {
	sess.Detached = slices.DeleteFunc(sess.Detached, func(x *Block) bool { return x == b })
	for _, w := range sess.Windows {
		if w.find(b.ID) != nil && removeBlock(w, b) {
			sess.Windows = slices.DeleteFunc(sess.Windows, func(x *Window) bool { return x == w })
			if sess.Active == w.ID {
				sess.Active = s.nextActive(sess, 0)
			}
			return
		}
	}
}

// unholdBlock puts a held block back where it was: its parent split comes
// back around the sibling that took its place. When the sibling is gone, the
// block comes back in a window of its own (TREE-UNDO-004). Called with s.mu
// held.
func (s *Server) unholdBlock(e *undoEntry) *Window {
	sess, b := e.sess, e.blocks[0]
	w := e.win
	live := slices.Contains(sess.Windows, w)
	if e.splitID == "" && live {
		// It was a whole layout: its floating layer comes back at its
		// place, or it fills the tiled layout again if that is empty.
		if l := e.layer; l != nil {
			l.Root = &Node{Block: b}
			w.Floating = slices.Insert(w.Floating, min(e.index, len(w.Floating)), l)
			return w
		}
		if w.Root == nil {
			w.Root = &Node{Block: b}
			return w
		}
	}
	var sib *Node
	if slices.Contains(sess.Windows, w) {
		if sib = w.find(e.sibling); sib == nil {
			sib = w.findSplit(e.sibling)
		}
	}
	if sib == nil {
		w = newWindow(sess, "", &Node{Block: b})
		sess.Windows = append(sess.Windows, w)
		s.emit(sess, "window_created", o("window_id", w.ID, "label", w.Label))
		return w
	}
	moved := *sib
	child := &moved
	if child.Before != nil {
		child.Before.parent, child.After.parent = child, child
	}
	leaf := &Node{Block: b}
	*sib = Node{SplitID: e.splitID, Direction: e.direction, Ratio: e.ratio, parent: moved.parent}
	child.parent, leaf.parent = sib, sib
	sib.Before, sib.After = leaf, child
	if e.side == "after" {
		sib.Before, sib.After = child, leaf
	}
	return w
}
