// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Layout operations (spec/features/017-layout-ops): moving, swapping and
// resizing panes, moving focus by direction or order, reordering windows and
// sessions, moving a window to another session, and stepping back through
// focus history.

// layoutMethods is merged into the dispatch table by methods.go.
var layoutMethods = map[string]handler{
	"session.move_block":            (*Server).mMoveBlock,
	"session.swap_blocks":           (*Server).mSwapBlocks,
	"session.resize_pane":           (*Server).mResizePane,
	"session.focus_direction":       (*Server).mFocusDirection,
	"session.focus_next_pane":       (*Server).mFocusNextPane,
	"session.focus_previous_pane":   (*Server).mFocusPreviousPane,
	"session.focus_next_window":     (*Server).mFocusNextWindow,
	"session.focus_previous_window": (*Server).mFocusPreviousWindow,
	"session.move_window":           (*Server).mMoveWindow,
	"session.transfer_window":       (*Server).mTransferWindow,
	"session.move":                  (*Server).mSessionMove,
	"server.focus_history.reverse":  (*Server).mFocusHistoryReverse,
	"focus_history.reverse":         (*Server).mFocusHistoryReverse,
}

// ---- focus --------------------------------------------------------------------

// setFocus makes b the focused block of w and w the active window. A zoom
// that focus leaves ends (LAYOUT-FOCUS-001, fixZoom). It reports whether
// anything changed; the caller bumps the revision. Called with s.mu held.
func (s *Server) setFocus(sess *Session, w *Window, b *Block) bool {
	changed := false
	if sess.Active != w.ID {
		sess.Active = w.ID
		s.emit(sess, "active_window_changed", o("window_id", w.ID))
		changed = true
	}
	if w.Focused != b.ID {
		w.Focused = b.ID
		changed = true
	}
	if l := w.layerOf(b.ID); l != nil && l.Minimized {
		l.Minimized = false // focusing a pane shows its layer (TREE-LAYER-004)
		changed = true
	}
	if w.fixZoom() {
		changed = true
	}
	// A focus request joins the history even when the block already had
	// focus, chosen when a layer was hidden, and makes the block its
	// layer's remembered one even when a move brought it there with the
	// focus (TREE-LAYER-004).
	w.seen = ""
	w.rememberLayer()
	return changed
}

// focusResult finishes a focus request: the revision goes up only when the
// focus changed (LAYOUT-FOCUS-001), and the place joins the caller's focus
// history, also when it had the focus already (observed). Called with s.mu
// held.
func (s *Server) focusResult(c *conn, sess *Session, changed bool) (any, *proto.Error) {
	if !changed {
		s.noteFocus(c, sess)
		return o("revision", sess.Revision), nil
	}
	rev := s.bump(sess)
	s.noteFocus(c, sess)
	return o("revision", rev), nil
}

type wrapReq struct {
	SessionID string `json:"session_id"`
	Wrap      bool   `json:"wrap"`
}

// paneRect is a block and its rect in its window (TREE-RECT-001 arithmetic).
type paneRect struct {
	id    string
	r     rect
	layer int // -1 for the tiled layer, else the floating layer's index (back to front)
}

// paneRects lists a window's blocks in layout order with their rects.
func paneRects(w *Window) []paneRect {
	var out []paneRect
	layer := -1
	var walk func(n LayoutNode)
	walk = func(n LayoutNode) {
		if n.Split == nil {
			out = append(out, paneRect{n.BlockID, n.Rect, layer})
			return
		}
		walk(n.Split.Before)
		walk(n.Split.After)
	}
	if w.Root != nil {
		walk(layoutJSON(w.Root, rect{0, 0, 1, 1}))
	}
	for i, l := range w.Floating {
		if !l.Minimized {
			layer = i
			walk(layoutJSON(l.Root, l.Bounds))
		}
	}
	return out
}

// pickDirection chooses the block to focus from the block self with rect f
// moving in dir (LAYOUT-FOCUS-002): among the other blocks lying wholly on
// that side of f, the one whose top-left corner is nearest to f's. Ties go to
// the block in the layer further in front (a floating layer over the tiled
// one, a front floating layer over one behind it), then to the last in
// layout order (observed). With wrap and nothing on that side, f is moved
// one layer across to the opposite side and the search runs again. It
// returns "" when nothing qualifies.
func pickDirection(panes []paneRect, self string, f rect, dir string, wrap bool) string {
	pick := func(f rect) string {
		best, bestD, bestL := "", math.Inf(1), -1
		for _, p := range panes {
			if p.id == self {
				continue
			}
			x, y, w, h := p.r[0], p.r[1], p.r[2], p.r[3]
			var gap float64
			switch dir {
			case "left":
				gap = f[0] - (x + w)
			case "right":
				gap = x - (f[0] + f[2])
			case "up":
				gap = f[1] - (y + h)
			default:
				gap = y - (f[1] + f[3])
			}
			if gap < 0 {
				continue
			}
			dx, dy := x-f[0], y-f[1]
			if d := dx*dx + dy*dy; d < bestD || d == bestD && p.layer >= bestL {
				best, bestD, bestL = p.id, d, p.layer
			}
		}
		return best
	}
	if id := pick(f); id != "" || !wrap {
		return id
	}
	switch dir {
	case "left":
		f[0]++
	case "right":
		f[0]--
	case "up":
		f[1]++
	default:
		f[1]--
	}
	return pick(f)
}

func (s *Server) mFocusDirection(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string `json:"session_id"`
		Direction string `json:"direction"`
		Wrap      bool   `json:"wrap"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	switch req.Direction {
	case "left", "right", "up", "down":
	default:
		return nil, proto.Errorf("bad_request", "input: validating: direction must be left, right, up, or down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	w := sess.activeWindow()
	if w == nil {
		return nil, errNoWindows()
	}
	panes := paneRects(w)
	var f rect
	for _, p := range panes {
		if p.id == w.Focused {
			f = p.r
		}
	}
	var id string
	if c != nil && c.revision > 31 {
		history := s.layout.history[c.principal.UID]
		visits := make([]paneVisit, 0, len(history))
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].session == sess.ID {
				visits = append(visits, paneVisit{block: history[i].block})
			}
		}
		id = adjacent(panes, w.Focused, f, req.Direction, req.Wrap, visits)
	} else {
		id = pickDirection(panes, w.Focused, f, req.Direction, req.Wrap)
	}
	if id == "" {
		return s.unchanged(sess)
	}
	b, _ := findBlock(sess, id)
	return s.focusResult(c, sess, s.setFocus(sess, w, b))
}

// stepPane moves focus through the active window's blocks in layout order
// (LAYOUT-FOCUS-003).
func (s *Server) stepPane(c *conn, payload json.RawMessage, step int) (any, *proto.Error) {
	var req wrapReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	w := sess.activeWindow()
	if w == nil {
		return nil, errNoWindows()
	}
	bs := w.shownBlocks() // tiled, then floating back to front (TREE-LAYER-005)
	i := 0
	for j, b := range bs {
		if b.ID == w.Focused {
			i = j
		}
	}
	n, ok := stepIndex(i, step, len(bs), req.Wrap)
	if !ok {
		return s.unchanged(sess)
	}
	return s.focusResult(c, sess, s.setFocus(sess, w, bs[n]))
}

// stepIndex moves i by step within [0, n), wrapping when asked.
func stepIndex(i, step, n int, wrap bool) (int, bool) {
	j := i + step
	if j < 0 || j >= n {
		if !wrap || n < 2 {
			return i, false
		}
		j = (j + n) % n
	}
	return j, j != i
}

func (s *Server) mFocusNextPane(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.stepPane(c, payload, 1)
}

func (s *Server) mFocusPreviousPane(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.stepPane(c, payload, -1)
}

// stepWindow moves the active window through the session's window order
// (LAYOUT-FOCUS-003).
func (s *Server) stepWindow(c *conn, payload json.RawMessage, step int) (any, *proto.Error) {
	var req wrapReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	cur := sess.activeWindow()
	if cur == nil {
		return nil, errNoWindows()
	}
	n, ok := stepIndex(windowOrdinal(sess, cur)-1, step, len(sess.Windows), req.Wrap)
	if !ok {
		return s.unchanged(sess)
	}
	w := sess.Windows[n]
	sess.Active = w.ID
	s.emit(sess, "active_window_changed", o("window_id", w.ID))
	return s.focusResult(c, sess, true)
}

func (s *Server) mFocusNextWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.stepWindow(c, payload, 1)
}

func (s *Server) mFocusPreviousWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.stepWindow(c, payload, -1)
}

// ---- moving and swapping blocks -------------------------------------------------

// detachLeaf takes block id's leaf out of w's layout; its sibling takes the
// parent split's place. It returns the removed split's ID ("" when the block
// was the whole layout, which leaves w empty) and the node that took the
// parent's place. Focus and zoom are left to the caller. Called with s.mu
// held.
func detachLeaf(w *Window, id string) (string, *Node) {
	n := w.find(id)
	if n == nil {
		return "", nil
	}
	p := n.parent
	if p == nil {
		if l := w.layerOf(id); l != nil {
			w.Floating = slices.DeleteFunc(w.Floating, func(x *Layer) bool { return x == l })
		} else {
			w.Root = nil
		}
		return "", nil
	}
	sib := p.Before
	if sib == n {
		sib = p.After
	}
	removed := p.SplitID
	*p = Node{Block: sib.Block, SplitID: sib.SplitID, Direction: sib.Direction, Ratio: sib.Ratio,
		Before: sib.Before, After: sib.After, parent: p.parent}
	if p.Before != nil {
		p.Before.parent, p.After.parent = p, p
	}
	return removed, p
}

// insertBeside splits the leaf anchor into a new split holding the anchor and
// b, with b on side, and returns the new split's ID.
func insertBeside(anchor *Node, b *Block, direction, side string, ratio float64) string {
	kept := &Node{Block: anchor.Block, parent: anchor}
	leaf := &Node{Block: b, parent: anchor}
	anchor.Block = nil
	anchor.SplitID, anchor.Direction, anchor.Ratio = proto.NewID("split"), direction, ratio
	if side == "before" {
		anchor.Before, anchor.After = leaf, kept
	} else {
		anchor.Before, anchor.After = kept, leaf
	}
	return anchor.SplitID
}

// dropEmptyWindow removes a window whose last block moved away: it emits
// window_closed, then, when the window was active, active_window_changed for
// the window that replaces it (want, when not empty, else the newest active
// one left, as observed). Called with s.mu held.
func (s *Server) dropEmptyWindow(sess *Session, w *Window, want string) {
	idx := windowOrdinal(sess, w) - 1
	if idx < 0 {
		return
	}
	sess.Windows = append(sess.Windows[:idx], sess.Windows[idx+1:]...)
	s.emit(sess, "window_closed", o("window_id", w.ID))
	if sess.Active != w.ID {
		return
	}
	sess.Active = want
	if want == "" {
		sess.Active = s.nextActive(sess, idx)
	}
	if sess.Active == "" {
		s.emit(sess, "active_window_changed", o())
		return
	}
	s.emit(sess, "active_window_changed", o("window_id", sess.Active))
}

func (s *Server) mMoveBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID     string   `json:"session_id"`
		BlockID       *string  `json:"block_id"`
		AnchorBlockID *string  `json:"anchor_block_id"`
		Direction     *string  `json:"direction"`
		Side          *string  `json:"side"`
		Ratio         *float64 `json:"ratio"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	switch {
	case req.BlockID == nil || *req.BlockID == "":
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	case req.AnchorBlockID == nil || *req.AnchorBlockID == "":
		return nil, proto.Errorf("bad_request", "input: validating: anchor_block_id is required")
	case *req.BlockID == *req.AnchorBlockID:
		return nil, proto.Errorf("bad_request", "input: validating: block_id and anchor_block_id must differ")
	}
	direction, side, ratio := "horizontal", "after", 0.5
	if req.Direction != nil {
		direction = *req.Direction
	}
	if req.Side != nil {
		side = *req.Side
	}
	if req.Ratio != nil {
		ratio = *req.Ratio
	}
	if direction != "horizontal" && direction != "vertical" {
		return nil, proto.Errorf("bad_request", "input: validating: direction must be horizontal or vertical")
	}
	if side != "before" && side != "after" {
		return nil, proto.Errorf("bad_request", "input: validating: side must be before or after")
	}
	if !(ratio > 0 && ratio < 1) {
		return nil, proto.Errorf("bad_request", "input: validating: split ratio must be greater than 0 and less than 1")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	// A detached block may be moved into a window (TREE-DETACHED-002).
	b, src := findAnyBlock(sess, *req.BlockID)
	if b == nil {
		return nil, blockNotFound(*req.BlockID)
	}
	anchorBlock, dst := findBlock(sess, *req.AnchorBlockID)
	if anchorBlock == nil {
		return nil, blockNotFound(*req.AnchorBlockID)
	}
	if src != dst { // TREE-CAP-003: a block from elsewhere adds a pane
		if n, max := len(dst.blocks())+1, s.paneLimit(); n > max {
			return nil, errPaneCap(dst.ID, n, max)
		}
	}
	if src == nil {
		sess.Detached = slices.DeleteFunc(sess.Detached, func(x *Block) bool { return x == b })
		created := insertBeside(dst.find(anchorBlock.ID), b, direction, side, ratio)
		b.win = dst
		return o("created_split_id", created, "revision", s.bump(sess)), nil
	}
	wasFocused := src.Focused == b.ID
	before := focusOf(sess)
	beside := src.neighbor(b.ID, false)
	removed, _ := detachLeaf(src, b.ID)
	if src != dst {
		// The window the block leaves (LAYOUT-MOVE-001).
		src.unzoom(b.ID)
		if src.empty() {
			want := ""
			if wasFocused {
				want = dst.ID
			}
			s.dropEmptyWindow(sess, src, want)
		} else if wasFocused && beside != nil {
			// Prefer a shown neighbour, including hidden ones only if
			// necessary. It neither joins the history nor becomes its layer's
			// remembered block (observed).
			src.Focused, src.seen = beside.ID, beside.ID
		} else if wasFocused {
			src.refocusShown() // no adjacent pane (TREE-LAYER-004)
		}
	}
	created := insertBeside(dst.find(anchorBlock.ID), b, direction, side, ratio)
	b.win = dst
	if wasFocused {
		// Focus travels with the block, and its window becomes active,
		// also when the block stays in its window. Focus that a move
		// brings does not make the block its layer's remembered one
		// (TREE-LAYER-004, observed).
		dst.Focused, dst.seen = b.ID, b.ID
		if src != dst {
			dst.endZoomsFor(b.ID)
		}
		if sess.Active != dst.ID {
			sess.Active = dst.ID
			s.emit(sess, "active_window_changed", o("window_id", dst.ID))
		}
	}
	rev := s.bump(sess)
	s.noteMoved(c, sess, before) // focus that travels with the block is recorded (observed)
	out := o("created_split_id", created)
	if removed != "" {
		out = append(out, kv{"removed_split_id", removed})
	}
	return append(out, kv{"revision", rev}), nil
}

func blockNotFound(id string) *proto.Error {
	return proto.Errorf("not_found", "block %s not found in any window", id)
}

func (s *Server) mSwapBlocks(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID    string  `json:"session_id"`
		BlockID      *string `json:"block_id"`
		OtherBlockID *string `json:"other_block_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	switch {
	case req.BlockID == nil || *req.BlockID == "":
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	case req.OtherBlockID == nil || *req.OtherBlockID == "":
		return nil, proto.Errorf("bad_request", "input: validating: other_block_id is required")
	case *req.BlockID == *req.OtherBlockID:
		return nil, proto.Errorf("bad_request", "input: validating: block_id and other_block_id must differ")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	a, wa := findBlock(sess, *req.BlockID)
	if a == nil {
		return nil, blockNotFound(*req.BlockID)
	}
	b, wb := findBlock(sess, *req.OtherBlockID)
	if b == nil {
		return nil, blockNotFound(*req.OtherBlockID)
	}
	swapBlocks(sess, a, wa, b, wb, func(w *Window) {
		sess.Active = w.ID
		s.emit(sess, "active_window_changed", o("window_id", w.ID))
	})
	return o("revision", s.bump(sess)), nil
}

// swapBlocks exchanges the places of a (in wa) and b (in wb)
// (LAYOUT-SWAP-001). The active window's focus stays on its block; any
// other window's focus stays on its place, so it moves to the block that
// took it. Within one window the zoom stays on its block. Across windows a
// zoom on a block that left ends, and when the active window's focused
// block moved, activate is called with the window it moved to, whose zoom
// on another block ends.
func swapBlocks(sess *Session, a *Block, wa *Window, b *Block, wb *Window, activate func(*Window)) {
	// In the active window, a swap of the focused block makes it its
	// layer's remembered one, as a focus request does; focus a swap
	// hands to another block does not (TREE-LAYER-004, observed).
	na, nb := wa.find(a.ID), wb.find(b.ID)
	na.Block, nb.Block = b, a
	a.win, b.win = wb, wa
	if wa == wb {
		if sess.Active == wa.ID && (wa.Focused == a.ID || wa.Focused == b.ID) {
			wa.seen = ""
		}
		if sess.Active != wa.ID {
			switch wa.Focused {
			case a.ID:
				wa.Focused, wa.seen = b.ID, b.ID
			case b.ID:
				wa.Focused, wa.seen = a.ID, a.ID
			}
		}
		return
	}
	var follow *Window
	var followed *Block
	if sess.Active == wa.ID && wa.Focused == a.ID {
		follow, followed = wb, a
	} else if sess.Active == wb.ID && wb.Focused == b.ID {
		follow, followed = wa, b
	}

	// A block that takes the focused one's place across windows gets the
	// focus without becoming its layer's remembered one (observed).
	if wa.Focused == a.ID {
		wa.Focused, wa.seen = b.ID, b.ID
	}
	if wb.Focused == b.ID {
		wb.Focused, wb.seen = a.ID, a.ID
	}
	wa.unzoom(a.ID)
	wb.unzoom(b.ID)
	if follow != nil {
		follow.Focused, follow.seen = followed.ID, "" // its layer remembers it (observed)
		follow.endZoomsFor(followed.ID)
		activate(follow)
	}
}

// ---- resizing ----------------------------------------------------------------

func (s *Server) mResizePane(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID     string   `json:"session_id"`
		Direction     *string  `json:"direction"`
		BeforeBlockID *string  `json:"before_block_id"`
		AfterBlockID  *string  `json:"after_block_id"`
		Ratio         *float64 `json:"ratio"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	var missing []string
	if req.Direction == nil {
		missing = append(missing, "direction")
	}
	if req.BeforeBlockID == nil {
		missing = append(missing, "before_block_id")
	}
	if req.AfterBlockID == nil {
		missing = append(missing, "after_block_id")
	}
	if req.Ratio == nil {
		missing = append(missing, "ratio")
	}
	if len(missing) > 0 {
		return nil, proto.Errorf("bad_request", "validating input: validating root: required: missing properties: %q", missing)
	}
	if *req.Direction != "horizontal" && *req.Direction != "vertical" {
		return nil, proto.Errorf("bad_request", "input: validating: direction must be horizontal or vertical")
	}
	if r := *req.Ratio; !(r > 0 && r < 1) {
		return nil, proto.Errorf("bad_request", "input: validating: ratio must be finite, greater than 0, and less than 1")
	}
	if *req.BeforeBlockID == *req.AfterBlockID {
		return nil, proto.Errorf("bad_request", "input: validating: before_block_id and after_block_id must differ")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	before, wb := findBlock(sess, *req.BeforeBlockID)
	if before == nil {
		return nil, blockNotFound(*req.BeforeBlockID)
	}
	after, wa := findBlock(sess, *req.AfterBlockID)
	if after == nil {
		return nil, blockNotFound(*req.AfterBlockID)
	}
	if wa != wb {
		return nil, proto.Errorf("bad_request", "blocks %s and %s are not in the same window", before.ID, after.ID)
	}
	split := splitBetween(wb.rootOf(before.ID), before.ID, after.ID)
	if split == nil || split.Direction != *req.Direction {
		return nil, proto.Errorf("bad_request", "no %s split has block %s before it and block %s after it", *req.Direction, before.ID, after.ID)
	}
	if split.Ratio == *req.Ratio {
		return s.unchanged(sess) // no change (observed)
	}
	split.Ratio = *req.Ratio
	return o("revision", s.bump(sess)), nil
}

// splitBetween returns the split whose before side holds block x and whose
// after side holds block y (LAYOUT-RESIZE-001), or nil.
func splitBetween(n *Node, x, y string) *Node {
	for n != nil && n.Block == nil {
		bx, by := n.Before.find(x) != nil, n.Before.find(y) != nil
		switch {
		case bx && !by:
			if n.After.find(y) != nil {
				return n
			}
			return nil
		case bx && by:
			n = n.Before
		case !bx && !by:
			n = n.After
		default:
			return nil
		}
	}
	return nil
}

// ---- window and session order -------------------------------------------------

// reorder moves item i of n items before item before (-1: to the end) and
// returns the new order as indexes.
func reorder(n, i, before int) []int {
	out := make([]int, 0, n)
	for j := 0; j < n; j++ {
		if j == i {
			continue
		}
		if j == before {
			out = append(out, i)
		}
		out = append(out, j)
	}
	if before < 0 {
		out = append(out, i)
	}
	return out
}

func identity(order []int) bool {
	for i, j := range order {
		if i != j {
			return false
		}
	}
	return true
}

func (s *Server) mMoveWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID      string  `json:"session_id"`
		WindowID       *string `json:"window_id"`
		BeforeWindowID *string `json:"before_window_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.WindowID == nil || *req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: window_id is required")
	}
	before := ""
	if req.BeforeWindowID != nil {
		before = *req.BeforeWindowID
	}
	if before == *req.WindowID {
		return nil, proto.Errorf("bad_request", "input: validating: before_window_id must identify a different window")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	w := findWindow(sess, *req.WindowID)
	if w == nil {
		return nil, proto.Errorf("not_found", "window %s not found", *req.WindowID)
	}
	bi := -1
	if before != "" {
		bw := findWindow(sess, before)
		if bw == nil {
			return nil, proto.Errorf("not_found", "window %s not found", before)
		}
		bi = windowOrdinal(sess, bw) - 1
	}
	order := reorder(len(sess.Windows), windowOrdinal(sess, w)-1, bi)
	if identity(order) {
		return s.unchanged(sess)
	}
	ws := make([]*Window, len(order))
	for i, j := range order {
		ws[i] = sess.Windows[j]
	}
	sess.Windows = ws
	return o("revision", s.bump(sess)), nil
}

func (s *Server) mSessionMove(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID       string  `json:"session_id"`
		BeforeSessionID *string `json:"before_session_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if absentSession(req.SessionID) == "" {
		s.mu.Lock()
		_, perr := s.session("")
		s.mu.Unlock()
		return nil, perr // TREE-ID-002: no session_id names the zero session
	}
	before := ""
	if req.BeforeSessionID != nil {
		before = absentSession(*req.BeforeSessionID) // TREE-ID-002
	}
	if before == req.SessionID {
		return nil, proto.Errorf("bad_request", "before_session_id must identify a different session")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	idx := func(x *Session) int {
		for i, y := range s.sessions {
			if y == x {
				return i
			}
		}
		return -1
	}
	bi := -1
	if before != "" {
		bs, perr := s.session(before)
		if perr != nil {
			return nil, proto.Errorf("session_not_found", "before session %s not found", before)
		}
		bi = idx(bs)
	}
	order := reorder(len(s.sessions), idx(sess), bi)
	if identity(order) {
		return o(), nil
	}
	ss := make([]*Session, len(order))
	for i, j := range order {
		ss[i] = s.sessions[j]
	}
	s.sessions = ss
	ev := o("session_id", sess.ID)
	if before != "" {
		ev = append(ev, kv{"before_session_id", before})
	}
	// A server-level event, like session_created (LAYOUT-SESSMOVE-001).
	s.watchers(o("type", "session_moved", "payload", ev), false, nil)
	s.requestSave()
	return o(), nil
}

func (s *Server) mTransferWindow(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID      string  `json:"session_id"`
		WindowID       string  `json:"window_id"`
		ToSessionID    string  `json:"to_session_id"`
		BeforeWindowID *string `json:"before_window_id"`
		Focus          *bool   `json:"focus"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.WindowID == "" {
		return nil, proto.Errorf("bad_request", "window_id is required") // TREE-M-REQUIRED-001
	}
	// TREE-ID-002: the destination is read like session_id.
	if req.ToSessionID = absentSession(req.ToSessionID); req.ToSessionID == "" {
		return nil, proto.Errorf("bad_request", "to_session_id is required")
	}
	if req.ToSessionID == req.SessionID {
		return nil, proto.Errorf("bad_request", "to_session_id must identify a different session; use session.move_window to reorder windows within a session")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	dst, perr := s.session(req.ToSessionID)
	if perr != nil {
		return nil, perr
	}
	w := findWindow(src, req.WindowID)
	if w == nil {
		return nil, proto.Errorf("not_found", "window %s not found", req.WindowID)
	}
	var before *Window
	if req.BeforeWindowID != nil && *req.BeforeWindowID != "" {
		if before = findWindow(dst, *req.BeforeWindowID); before == nil {
			return nil, proto.Errorf("not_found", "window %s not found", *req.BeforeWindowID)
		}
	}
	if max := s.windowLimit(); len(dst.Windows) >= max { // TREE-CAP-002
		return nil, errWindowCap(max, "moving another in")
	}
	blocks := w.blocks()
	// Leave the source session. It stays even when this was its last window
	// (LAYOUT-TRANSFER-001). Unlike a close, the window that takes its
	// place, else the new last one, becomes active (observed).
	next := ""
	if i := windowOrdinal(src, w) - 1; i+1 < len(src.Windows) {
		next = src.Windows[i+1].ID
	} else if i > 0 {
		next = src.Windows[i-1].ID
	}
	s.dropEmptyWindow(src, w, next)
	srcRev := s.bumpTree(src)
	for _, b := range blocks {
		b.owner, b.lostFrom, b.queue, b.lostWait = nil, nil, nil, nil
		s.emit(src, "block_closed", b.eventFields("request"))
	}
	// Join the destination.
	w.sess = dst
	if before != nil {
		i := windowOrdinal(dst, before) - 1
		dst.Windows = append(dst.Windows[:i], append([]*Window{w}, dst.Windows[i:]...)...)
	} else {
		dst.Windows = append(dst.Windows, w)
	}
	for _, b := range blocks {
		if b.term != nil {
			if b.term.ui != nil {
				if m, ok := b.term.ui.model.(*luaPanel); ok {
					m.move(dst.ID)
				}
			}
			s.agent.terminalMoved(b.ID, dst.ID) // FWD-AGENT-003
		}
		s.emit(dst, "block_created", b.eventFields(""))
		if c != nil && dst.clients[c] {
			b.owner, b.lostFrom, b.lastOwner = c, nil, c.id
			s.emit(dst, "block_owner_changed", o("block_id", b.ID, "owner", c.id, "reason", "create"))
		}
		s.syncOwnerKeys(b)
	}
	s.emit(dst, "window_created", o("window_id", w.ID, "label", w.Label))
	if (req.Focus != nil && *req.Focus) || dst.Active == "" {
		dst.Active = w.ID
		s.emit(dst, "active_window_changed", o("window_id", w.ID))
	}
	dstRev := s.bumpTree(dst)
	// Nothing is recorded, not even focus given at the destination; a
	// walk back replaces a newest entry the move left stale (observed).
	return o("revision", srcRev, "to_revision", dstRev), nil
}

// ---- focus history -------------------------------------------------------------

// focusEntry is one place in a principal's focus history.
type focusEntry struct {
	seq     uint64
	session string
	block   string
}

// layoutState is the server's layout bookkeeping, guarded by Server.mu.
type layoutState struct {
	visits  []paneVisit // newest first, shared between sessions
	seq     uint64
	history map[int][]focusEntry // by principal UID
}

// maxFocusHistory bounds each principal's history.
const maxFocusHistory = 512

// noteFocus records where focus is in sess as the newest place in the
// calling principal's history, unless it is already the newest; an older
// entry for the same place leaves the history, so each place is in it once
// (LAYOUT-HISTORY-001). Called with s.mu held.
func (s *Server) noteFocus(c *conn, sess *Session) {
	if c == nil {
		return
	}
	w := sess.activeWindow()
	if w == nil || w.Focused == "" {
		return
	}
	s.noteActive(sess)
	st := &s.layout
	if st.history == nil {
		st.history = map[int][]focusEntry{}
	}
	h := st.history[c.principal.UID]
	if n := len(h); n > 0 && h[n-1].session == sess.ID && h[n-1].block == w.Focused {
		return
	}
	h = slices.DeleteFunc(h, func(e focusEntry) bool { return e.session == sess.ID && e.block == w.Focused })
	st.seq++
	h = append(h, focusEntry{seq: st.seq, session: sess.ID, block: w.Focused})
	if len(h) > maxFocusHistory {
		h = append([]focusEntry(nil), h[len(h)-maxFocusHistory:]...)
	}
	st.history[c.principal.UID] = h
}

// focusOf is where focus is in sess: its active window's focused block.
func focusOf(sess *Session) string {
	if w := sess.activeWindow(); w != nil {
		return w.Focused
	}
	return ""
}

// noteMoved records the focus in the caller's history when the request
// moved it away from before, as when a close, a minimize or a detach picks
// the next block (LAYOUT-HISTORY-001, observed). Called with s.mu held.
func (s *Server) noteMoved(c *conn, sess *Session, before string) {
	if focusOf(sess) != before {
		s.noteFocus(c, sess)
	}
}

func (s *Server) mFocusHistoryReverse(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID    string `json:"session_id"`
		NotSessionID string `json:"not_session_id"`
		WindowID     string `json:"window_id"`
		NotWindowID  string `json:"not_window_id"`
		Cursor       uint64 `json:"cursor"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.layout.history[c.principal.UID]
	if len(h) == 0 {
		return o("reversed", false), nil
	}
	// Going back starts from where focus is now in the newest entry's
	// session. When that is no longer the newest entry's place (its tab
	// moved away, or focus moved without being recorded), the entry is
	// replaced by the current focus, and the old place leaves the history
	// (observed).
	newest := h[len(h)-1]
	current := newest.block
	for _, x := range s.sessions {
		if x.ID == newest.session {
			if f := focusOf(x); f != "" {
				current = f
			}
		}
	}
	if current != newest.block {
		h = slices.DeleteFunc(h[:len(h)-1], func(e focusEntry) bool { return e.session == newest.session && e.block == current })
		s.layout.seq++
		h = append(h, focusEntry{seq: s.layout.seq, session: newest.session, block: current})
		s.layout.history[c.principal.UID] = h
	}
	// A client attached to sessions only goes back within them, or to the
	// session it names.
	attached := map[string]bool{}
	for _, sess := range s.sessions {
		if sess.clients[c] {
			attached[sess.ID] = true
		}
	}
	for i := len(h) - 1; i >= 0; i-- {
		e := h[i]
		if (req.Cursor > 0 && e.seq >= req.Cursor) || e.block == current {
			continue
		}
		var sess *Session
		for _, x := range s.sessions {
			if x.ID == e.session {
				sess = x
			}
		}
		if sess == nil {
			continue
		}
		b, w := findBlock(sess, e.block)
		switch {
		case b == nil,
			req.SessionID != "" && sess.ID != req.SessionID,
			req.NotSessionID != "" && sess.ID == req.NotSessionID,
			req.WindowID != "" && w.ID != req.WindowID,
			req.NotWindowID != "" && w.ID == req.NotWindowID,
			len(attached) > 0 && !attached[sess.ID] && sess.ID != req.SessionID:
			continue
		}
		if s.setFocus(sess, w, b) {
			s.bump(sess)
		}
		s.noteFocus(c, sess)
		return o("reversed", true, "cursor", e.seq, "session_id", sess.ID, "window_id", w.ID, "block_id", b.ID), nil
	}
	return o("reversed", false), nil
}

// ---- window scope ----------------------------------------------------------------

// Prefer panes sharing an edge. In a floating layout there need not be
// one. In that case the nearest pane in the given direction is eligible.
// Focus history belongs to the calling principal, not the whole server.
func adjacent(panes []paneRect, self string, f rect, dir string, wrap bool, visits []paneVisit) string {
	const eps = 1e-8
	axis := 0
	if dir == "up" || dir == "down" {
		axis = 1
	}
	across := 1 - axis
	negative := dir == "left" || dir == "up"
	rank := make(map[string]int, len(visits))
	for i, v := range visits {
		rank[v.block] = len(visits) - i
	}
	for {
		best := ""
		bestTouches := false
		bestD := math.Inf(1)
		bestLayer := -1
		for _, p := range panes {
			if p.id == self {
				continue
			}
			gap := p.r[axis] - f[axis] - f[axis+2]
			if negative {
				gap = f[axis] - p.r[axis] - p.r[axis+2]
			}
			if gap < -eps {
				continue
			}
			overlap := min(f[across]+f[across+2], p.r[across]+p.r[across+2]) - max(f[across], p.r[across])
			touches := gap <= eps && overlap > eps
			dx, dy := p.r[0]-f[0], p.r[1]-f[1]
			dist := dx*dx + dy*dy
			better := false
			switch {
			case touches != bestTouches:
				better = touches
			case touches && rank[p.id] != rank[best]:
				better = rank[p.id] > rank[best]
			case math.Abs(dist-bestD) > eps:
				better = dist < bestD
			case rank[p.id] != rank[best]:
				better = rank[p.id] > rank[best]
			default:
				better = p.layer >= bestLayer
			}
			if better {
				best, bestTouches, bestD, bestLayer = p.id, touches, dist, p.layer
			}
		}
		if best != "" || !wrap {
			return best
		}
		if negative {
			f[axis]++
		} else {
			f[axis]--
		}
		wrap = false
	}
}
