// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// findBlock locates a block in a session. Called with s.mu held.
func findBlock(sess *Session, id string) (*Block, *Window) {
	for _, w := range sess.Windows {
		if n := w.find(id); n != nil {
			return n.Block, w
		}
	}
	return nil, nil
}

// errNoWindows is the error of a request that needs a window in a session
// that has none (TREE-EMPTY-001).
func errNoWindows() *proto.Error {
	return proto.Errorf("conflict", "session has no windows")
}

// findAnyBlock finds a block in a window or among the session's detached
// blocks; the window is nil for a detached block (TREE-DETACHED-001).
func findAnyBlock(sess *Session, id string) (*Block, *Window) {
	if b, w := findBlock(sess, id); b != nil {
		return b, w
	}
	for _, b := range sess.Detached {
		if b.ID == id {
			return b, nil
		}
	}
	return nil, nil
}

func findWindow(sess *Session, id string) *Window {
	for _, w := range sess.Windows {
		if w.ID == id {
			return w
		}
	}
	return nil
}

func (sess *Session) activeWindow() *Window {
	if w := findWindow(sess, sess.Active); w != nil {
		return w
	}
	if len(sess.Windows) > 0 {
		return sess.Windows[0]
	}
	return nil
}

func (s *Server) mNewWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID   string     `json:"session_id"`
		WindowLabel string     `json:"window_label"`
		Layout      *layoutReq `json:"layout"`
		Focus       *bool      `json:"focus"` // defaults to true
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Layout == nil {
		return nil, proto.Errorf("bad_request", "input: validating: layout is required")
	}
	if perr := layoutInputErr(req.Layout); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	if max := s.windowLimit(); len(sess.Windows) >= max { // TREE-CAP-002
		return nil, errWindowCap(max, "opening another")
	}
	if n, max := req.Layout.count(), s.paneLimit(); n > max { // TREE-CAP-003
		return nil, errPaneCap(proto.NewID("window"), n, max)
	}
	root, blocks, _, perr := s.buildLayout(c, sess, req.Layout)
	if perr != nil {
		return nil, perr
	}
	w := newWindow(sess, req.WindowLabel, root)
	for _, b := range blocks {
		b.win = w
	}
	w.Focused = blocks[0].ID
	sess.Windows = append(sess.Windows, w)
	s.announceBlocks(sess, c, blocks)
	s.emit(sess, "window_created", o("window_id", w.ID, "label", w.Label))
	if req.Focus == nil || *req.Focus || sess.Active == "" {
		sess.Active = w.ID
		s.emit(sess, "active_window_changed", o("window_id", w.ID))
	}
	// In the background, bump remembers the tiled selection but does
	// not record a visit to the pane (TREE-LAYER-004).
	rev := s.bump(sess)
	s.noteFocus(c, sess)
	return o("window_id", w.ID, "block_ids", blockIDs(blocks), "revision", rev), nil
}

func (s *Server) mNewSplit(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string     `json:"session_id"`
		AnchorID  *string    `json:"anchor_id"`
		WindowID  *string    `json:"window_id"`
		Direction string     `json:"direction"`
		Side      string     `json:"side"`
		Ratio     *float64   `json:"ratio"`
		Layout    *layoutReq `json:"layout"`
		Focus     bool       `json:"focus"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Direction != "horizontal" && req.Direction != "vertical" {
		return nil, proto.Errorf("bad_request", "direction must be horizontal or vertical")
	}
	if req.Side != "before" && req.Side != "after" {
		return nil, proto.Errorf("bad_request", "side must be before or after")
	}
	if !ratioOK(req.Ratio) {
		return nil, proto.Errorf("bad_request", "input: validating: split ratio must be greater than 0 and less than 1")
	}
	ratio := splitRatio(req.Ratio)
	if req.Layout == nil {
		return nil, proto.Errorf("bad_request", "input: validating: layout is required")
	}
	if perr := layoutInputErr(req.Layout); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	// Find the anchor node (TREE-M-SPLIT-001).
	var w *Window
	var anchor *Node
	anchorID := ""
	if req.AnchorID != nil && *req.AnchorID != "" {
		anchorID = *req.AnchorID
		for _, win := range sess.Windows {
			if n := win.find(anchorID); n != nil {
				w, anchor = win, n
				break
			}
			if n := win.findSplit(anchorID); n != nil {
				w, anchor = win, n
				break
			}
		}
	} else {
		if req.WindowID != nil && *req.WindowID != "" {
			w = findWindow(sess, *req.WindowID)
		} else {
			w = sess.activeWindow()
		}
		if w != nil {
			anchor = w.find(w.Focused)
			anchorID = w.Focused
		}
	}
	if anchor == nil {
		if b, _ := findAnyBlock(sess, anchorID); b != nil {
			return nil, errNotInWindow(anchorID) // a detached block (TREE-DETACHED-002)
		}
		return nil, proto.Errorf("not_found", "anchor %q not found", anchorID)
	}
	if n, max := len(w.blocks())+req.Layout.count(), s.paneLimit(); n > max { // TREE-CAP-003
		return nil, errPaneCap(w.ID, n, max)
	}
	sub, blocks, splits, perr := s.buildLayout(c, sess, req.Layout)
	if perr != nil {
		return nil, perr
	}
	for _, b := range blocks {
		b.win = w
	}
	// Replace anchor with a split holding (anchor, sub) in the requested order.
	moved := &Node{Block: anchor.Block, SplitID: anchor.SplitID, Direction: anchor.Direction,
		Ratio: anchor.Ratio, Before: anchor.Before, After: anchor.After}
	if moved.Before != nil {
		moved.Before.parent, moved.After.parent = moved, moved
	}
	splitID := proto.NewID("split")
	anchor.Block = nil
	anchor.SplitID, anchor.Direction, anchor.Ratio = splitID, req.Direction, ratio
	if req.Side == "after" {
		anchor.Before, anchor.After = moved, sub
	} else {
		anchor.Before, anchor.After = sub, moved
	}
	moved.parent, sub.parent = anchor, anchor
	s.announceBlocks(sess, c, blocks)
	if req.Focus {
		w.Focused = blocks[0].ID
		if sess.Active != w.ID {
			sess.Active = w.ID
			s.emit(sess, "active_window_changed", o("window_id", w.ID))
		}
	}
	// Focus on the new block ends a zoom it leaves, in bump; a split in the
	// background keeps the zoom (TREE-M-SPLIT-001, TREE-LAYER-006).
	rev := s.bump(sess)
	if req.Focus {
		s.noteFocus(c, sess)
	}
	return o("anchor_id", anchorID, "block_ids", blockIDs(blocks), "split_ids", append([]string{splitID}, splits...), "revision", rev), nil
}

type blockReq struct {
	SessionID string `json:"session_id"`
	BlockID   string `json:"block_id"`
	WindowID  string `json:"window_id"`
}

// lookupBlock resolves a block request. Called with s.mu held.
func (s *Server) lookupBlock(req blockReq) (*Session, *Block, *Window, *proto.Error) {
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, nil, nil, perr
	}
	id := req.BlockID
	if id == "" && req.WindowID != "" {
		if w := findWindow(sess, req.WindowID); w != nil {
			id = w.Focused
		}
	}
	b, w := findAnyBlock(sess, id)
	if b == nil {
		return nil, nil, nil, proto.Errorf("not_found", "block %s not found", id)
	}
	return sess, b, w, nil
}

// lookupPlacedBlock is lookupBlock for requests that need the block's
// window: a detached block is not found (TREE-DETACHED-002).
func (s *Server) lookupPlacedBlock(req blockReq) (*Session, *Block, *Window, *proto.Error) {
	sess, b, w, perr := s.lookupBlock(req)
	if perr == nil && w == nil {
		return nil, nil, nil, errNotInWindow(b.ID)
	}
	return sess, b, w, perr
}

// errNotInWindow is the error for a detached block given where a block in a
// window is needed.
func errNotInWindow(id string) *proto.Error {
	return blockNotFound(id)
}

func (s *Server) mListBlocks(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req sessionReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	s.noteActive(sess)
	out := []BlockInfo{}
	for _, b := range creationOrder(sess.allBlocks()) {
		out = append(out, s.placedBlockJSON(b, c))
	}
	return o("blocks", out), nil
}

// creationOrder sorts blocks by when they were created, whatever window
// holds them, as the reference lists them (TREE-M-BLOCKS-001); blocks made
// at the same instant keep the order of their (time-ordered) IDs.
func creationOrder(bs []*Block) []*Block {
	bs = slices.Clone(bs)
	slices.SortStableFunc(bs, func(a, b *Block) int {
		if c := a.created.Compare(b.created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return bs
}

func (s *Server) mDescribeBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req blockReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == "" && req.WindowID == "" {
		// Sent as null, block_id reads as the zero ID (TREE-M-REQUIRED-001).
		return nil, proto.Errorf("not_found", "block not found: block:00000000-0000-0000-0000-000000000000")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, b, _, perr := s.lookupBlock(req)
	if perr != nil {
		if perr.Code == "not_found" && req.BlockID != "" {
			perr = proto.Errorf("not_found", "block not found: %s", req.BlockID)
		}
		return nil, perr
	}
	// As reading the view does, describing a block records its session's
	// focus in the caller's history (LAYOUT-HISTORY-001, observed).
	s.noteFocus(c, sess)
	return o("block", s.placedBlockJSON(b, c), "api", s.blockAPI(b, c != nil && c.revision > 31)), nil
}

func (s *Server) mFocusWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string `json:"session_id"`
		WindowID  string `json:"window_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: window_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	w := findWindow(sess, req.WindowID)
	if w == nil {
		return nil, proto.Errorf("not_found", "window %s not found", req.WindowID)
	}
	if sess.Active == w.ID {
		s.noteFocus(c, sess)                     // recorded all the same (observed)
		return o("revision", sess.Revision), nil // nothing changes (LAYOUT-FOCUS-001)
	}
	sess.Active = w.ID
	s.emit(sess, "active_window_changed", o("window_id", w.ID))
	return s.focusResult(c, sess, true)
}

func (s *Server) mFocusBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req blockReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == "" && req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, b, w, perr := s.lookupPlacedBlock(req)
	if perr != nil {
		return nil, perr
	}
	return s.focusResult(c, sess, s.setFocus(sess, w, b))
}

func (s *Server) mZoomBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Zoom   *bool `json:"zoom"`   // the reference's name
		Zoomed *bool `json:"zoomed"` // accepted too
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, _ := s.session(req.SessionID); sess != nil && len(sess.Windows) == 0 {
		return nil, errNoWindows()
	}
	byBlock := req.BlockID != ""
	if req.BlockID == "" && req.WindowID == "" {
		// No block: the active window's focused one (TREE-M-REQUIRED-001).
		if sess, _ := s.session(req.SessionID); sess != nil {
			if w := sess.activeWindow(); w != nil {
				req.BlockID = w.Focused
			}
		}
	}
	sess, b, w, perr := s.lookupPlacedBlock(req.blockReq)
	if perr != nil {
		return nil, perr
	}
	// A block is zoomed while it is its layer's zoom, also when focus is on
	// a floating block over a tiled zoom (TREE-LAYER-006).
	zoom := !w.zoomOf(b.ID)
	if req.Zoomed != nil {
		zoom = *req.Zoomed
	}
	if req.Zoom != nil {
		zoom = *req.Zoom
	}
	// Activating the window, with focusing the block, is its own view
	// change, as observed; a request that changes nothing keeps the
	// revision (LAYOUT-ZOOM-001). Zooming out focuses the block too.
	// Only a named block activates its window; a window_id alone leaves the
	// active window as it is, as observed.
	focused := false
	if byBlock && sess.Active != w.ID {
		sess.Active = w.ID
		s.emit(sess, "active_window_changed", o("window_id", w.ID))
		focused = true
	}
	if w.Focused != b.ID {
		w.Focused = b.ID
		focused = true
	}
	// The block becomes its layer's remembered one, as on a focus
	// request, also when it had the focus already (TREE-LAYER-004).
	w.seen = ""
	if focused {
		s.bump(sess)
	}
	w.rememberLayer()
	tiled, floating := w.Zoomed, w.FloatZoomed
	switch {
	case !zoom:
		w.unzoom(b.ID)
	case w.Root.find(b.ID) != nil:
		w.Zoomed = b.ID
	default:
		w.FloatZoomed = b.ID
	}
	if w.Zoomed != tiled || w.FloatZoomed != floating {
		s.bump(sess)
	}
	s.noteFocus(c, sess)
	return o("block_id", b.ID, "zoomed", zoom, "revision", sess.Revision), nil
}

func (s *Server) mSetSessionLabel(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	if sess.Label == req.Label {
		return s.unchanged(sess) // no change, nothing announced (observed)
	}
	sess.Label = req.Label
	s.emit(sess, "session_label_changed", o("label", sess.Label)) // before the view change, as observed
	return o("revision", s.bump(sess)), nil
}

func (s *Server) mSetWindowLabel(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string `json:"session_id"`
		WindowID  string `json:"window_id"`
		Label     string `json:"label"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: window_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	w := findWindow(sess, req.WindowID)
	if w == nil {
		return nil, proto.Errorf("not_found", "window %s not found", req.WindowID)
	}
	label := req.Label
	if label == "" {
		label = defaultWindowLabel(w.ID)
	}
	if w.Label == label {
		return s.unchanged(sess) // no change, nothing announced (observed)
	}
	w.Label = label
	s.emit(sess, "window_label_changed", o("window_id", w.ID, "label", w.Label))
	return o("revision", s.bump(sess)), nil
}

func (s *Server) mSetBlockLabel(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Label string `json:"label"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == "" && req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, b, _, perr := s.lookupBlock(req.blockReq)
	if perr != nil {
		return nil, perr
	}
	label := req.Label
	if label == "" {
		label = "shell"
	}
	if b.Label == label {
		return s.unchanged(sess) // no change (observed)
	}
	b.Label = label
	if b.win == nil {
		// A detached block is in no view: the revision stays
		// (TREE-DETACHED-002).
		s.requestSave()
		return s.unchanged(sess)
	}
	return o("revision", s.bump(sess)), nil
}

// removeBlock takes a block out of its window's layout. The sibling takes the
// parent split's place. It returns true when the window became empty.
// Called with s.mu held.
func removeBlock(w *Window, b *Block) bool {
	return removeAndRefocus(w, b, true)
}

// A program exit has no client to supply focus history unless the
// block was owned at the instant it closed (TREE-EXIT-001).
func removeAndRefocus(w *Window, b *Block, history bool) bool {
	n := w.find(b.ID)
	if n == nil {
		return false
	}
	beside := w.paneBeside(b.ID)
	refocus := w.refocus
	if !history {
		refocus = w.refocusBeside
	}
	p := n.parent
	if p == nil {
		// The block was a whole layout: the tiled one empties, a floating
		// layer goes (TREE-LAYER-004).
		if l := w.layerOf(b.ID); l != nil {
			w.Floating = slices.DeleteFunc(w.Floating, func(x *Layer) bool { return x == l })
		} else {
			w.Root = nil
		}
		w.unzoom(b.ID)
		if w.Focused == b.ID && !w.empty() {
			refocus(beside)
		}
		return w.empty()
	}
	sib := p.Before
	if sib == n {
		sib = p.After
	}
	// Copy the sibling into the parent's place.
	*p = Node{Block: sib.Block, SplitID: sib.SplitID, Direction: sib.Direction, Ratio: sib.Ratio,
		Before: sib.Before, After: sib.After, parent: p.parent}
	if p.Before != nil {
		p.Before.parent, p.After.parent = p, p
	}
	if w.Focused == b.ID {
		refocus(beside)
	}
	w.unzoom(b.ID)
	return false
}

// eventFields snapshots a block before its label, window or process can change.
func (b *Block) eventFields(reason string) obj {
	fields := o("block_id", b.ID, "creator_name", b.Creator, "flavor", b.Flavor, "label", b.Label)
	if reason != "" {
		fields = append(fields, kv{"reason", reason})
	}
	return fields
}

// closeBlock removes a block, ends its program and emits the events of
// TREE-M-CLOSE-001. Called with s.mu held.
func (s *Server) closeBlock(sess *Session, w *Window, b *Block, reason string) int64 {
	if w == nil {
		// A detached block leaves no view to change (TREE-DETACHED-002).
		sess.Detached = slices.DeleteFunc(sess.Detached, func(x *Block) bool { return x == b })
		s.emit(sess, "block_closed", b.eventFields(reason))
		b.end()
		return sess.Revision
	}
	history := reason != "exit" || b.owner != nil
	if removeAndRefocus(w, b, history) {
		want := ""
		if !history && len(sess.Windows) > 1 {
			idx := windowOrdinal(sess, w) - 1
			if idx == len(sess.Windows)-1 {
				want = sess.Windows[idx-1].ID
			} else {
				want = sess.Windows[idx+1].ID
			}
		}
		s.dropEmptyWindow(sess, w, want)
	}
	rev := s.bump(sess)
	s.emit(sess, "block_closed", b.eventFields(reason))
	b.end()
	return rev
}

// removeWindow drops a window and picks a new active one: window_closed,
// then active_window_changed (empty when no window is left), as observed.
// Called with s.mu held.
func (s *Server) removeWindow(sess *Session, w *Window) {
	s.dropEmptyWindow(sess, w, "")
}

func (s *Server) mBlockClose(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var full struct {
		blockReq
		undoOptions
	}
	if err := decode(payload, &full); err != nil {
		return nil, err
	}
	req := full.blockReq
	if req.BlockID == "" && req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "block_id or window_id is required")
	}
	s.mu.Lock()
	sess, b, w, perr := s.lookupBlock(req)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	before := focusOf(sess)
	if hold := full.duration(); hold > 0 && w != nil && holding(c, sess) {
		rev := s.holdBlock(c, sess, w, b, hold) // TREE-UNDO-001
		s.noteMoved(c, sess, before)
		s.mu.Unlock()
		return o("block_id", b.ID, "revision", rev), nil
	}
	rev := s.closeBlock(sess, w, b, "request")
	s.noteMoved(c, sess, before)
	s.mu.Unlock()
	waitReaped(termsOf([]*Block{b}))
	return o("block_id", b.ID, "revision", rev), nil
}

func (s *Server) mCloseWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string `json:"session_id"`
		WindowID  string `json:"window_id"`
		undoOptions
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if len(sess.Windows) == 0 {
		s.mu.Unlock()
		return nil, errNoWindows()
	}
	w := findWindow(sess, req.WindowID)
	if req.WindowID == "" {
		w = sess.activeWindow() // TREE-M-REQUIRED-001
	}
	if w == nil {
		s.mu.Unlock()
		return nil, proto.Errorf("not_found", "window %s not found", req.WindowID)
	}
	if hold := req.duration(); hold > 0 && holding(c, sess) {
		s.holdWindow(c, sess, w, hold) // TREE-UNDO-001
		rev := sess.Revision
		s.noteFocus(c, sess) // also when the focus stays (observed)
		s.mu.Unlock()
		return o("revision", rev), nil
	}
	blocks := w.blocks()
	s.removeWindow(sess, w)
	rev := s.bump(sess)
	s.noteFocus(c, sess) // also when the focus stays (observed)
	for _, b := range blocks {
		s.emit(sess, "block_closed", b.eventFields("request"))
		b.end()
	}
	s.mu.Unlock()
	waitReaped(termsOf(blocks))
	return o("revision", rev), nil // the reference's output schema has only the revision
}

// destroy removes a session (TREE-M-CLOSE-001). Called with s.mu held.
func (s *Server) destroy(sess *Session, by *conn) {
	// The destroying client is announced as gone, but still receives the
	// closing events and session_destroyed, as the reference does
	// (TREE-M-CLOSE-001).
	if by != nil && sess.clients[by] {
		s.emit(sess, "client_disconnected", o("client_id", by.id, "principal", by.principal))
	}
	s.freeAllUndo(nil, sess) // TREE-UNDO-003
	blocks := sess.allBlocks()
	if len(sess.Windows) > 0 {
		sess.Windows = nil
		sess.Active = ""
		s.bump(sess)
	}
	sess.Detached = nil
	for i := len(blocks) - 1; i >= 0; i-- {
		s.emit(sess, "block_closed", blocks[i].eventFields("session"))
		blocks[i].end()
	}
	gone := o("type", "session_destroyed", "payload", o("session_id", sess.ID))
	for c := range sess.clients {
		c.sendEvent(gone)
	}
	s.watchers(gone, false, sess.clients)
	s.agent.sessionGone(sess.ID)
	sess.clients = map[*conn]bool{}
	for i, x := range s.sessions {
		if x == sess {
			s.sessions = append(s.sessions[:i], s.sessions[i+1:]...)
			break
		}
	}
}

func (s *Server) mDestroy(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		sessionReq
		undoOptions
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if hold := req.duration(); hold > 0 && holding(c, sess) && len(sess.Windows) > 0 {
		s.hideSession(c, sess, hold) // TREE-UNDO-002
		s.mu.Unlock()
		return o(), nil
	}
	blocks := sess.allBlocks()
	s.destroy(sess, c)
	s.mu.Unlock()
	waitReaped(termsOf(blocks))
	s.maybeExitEmpty()
	return o(), nil
}

// blockEvent emits a block event from a terminal goroutine.
func (s *Server) blockEvent(b *Block, name string, payload any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.sessions {
		if blk, _ := findAnyBlock(x, b.ID); blk != nil {
			s.emitBlock(x, b, name, payload)
			return
		}
	}
}

// onChildExit handles a program's exit (TERM-EXIT-001).
func (s *Server) onChildExit(b *Block, info *ExitInfo) {
	s.mu.Lock()
	var sess *Session
	var w *Window
	for _, x := range s.sessions {
		if blk, win := findAnyBlock(x, b.ID); blk != nil {
			sess, w = x, win
			break
		}
	}
	if sess == nil {
		s.mu.Unlock()
		return
	}
	s.emitBlock(sess, b, "child_exited", info)
	if b.term.closeOnExit {
		// The session stays when this was its last block (TREE-EMPTY-001).
		s.closeBlock(sess, w, b, "exit")
	}
	s.mu.Unlock()
}
