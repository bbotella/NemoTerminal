// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Floating layers (TREE-LAYER-001 .. 007) and session.detach_block
// (TREE-DETACH-001).

func init() {
	methods["session.new_layer"] = (*Server).mNewLayer
	methods["session.close_layer"] = (*Server).mCloseLayer
	methods["session.raise_layer"] = (*Server).mRaiseLayer
	methods["session.lower_layer"] = (*Server).mLowerLayer
	methods["session.resize_layer"] = (*Server).mResizeLayer
	methods["session.set_layer_state"] = (*Server).mSetLayerState
	methods["session.float_block"] = (*Server).mFloatBlock
	methods["session.detach_block"] = (*Server).mDetachBlock
}

// readBounds reads a layer's bounds, given as [x, y, w, h] or as
// {x, y, w, h}, and checks that they lie within the window.
func readBounds(raw json.RawMessage) (rect, *proto.Error) {
	var r rect
	var list []float64
	if json.Unmarshal(raw, &list) == nil {
		if len(list) != 4 {
			return r, proto.Errorf("bad_request", "decoding input: rectangle must be [x, y, w, h], got %d numbers", len(list))
		}
		copy(r[:], list)
	} else {
		var obj struct{ X, Y, W, H float64 }
		if err := json.Unmarshal(raw, &obj); err != nil {
			return r, proto.Errorf("bad_request", "decoding input: rectangle must be [x, y, w, h] or {x, y, w, h}")
		}
		r = rect{obj.X, obj.Y, obj.W, obj.H}
	}
	ok := r[2] > 0 && r[3] > 0 && r[0] >= 0 && r[1] >= 0 && r[0]+r[2] <= 1 && r[1]+r[3] <= 1
	for _, v := range r {
		ok = ok && !math.IsInf(v, 0) && !math.IsNaN(v)
	}
	if !ok {
		return r, proto.Errorf("bad_request", "input: validating: bounds must be a finite normalized rectangle with positive size contained within the unit square")
	}
	return r, nil
}

// checkIDForm refuses an ID of the wrong kind, with the reference's
// decoding message.
func checkIDForm(kind, id string) *proto.Error {
	if id != "" && !strings.HasPrefix(id, kind+":") {
		return proto.Errorf("bad_request", "decoding input: %s ID must start with %q: %q", kind, kind+":", id)
	}
	return nil
}

// findLayer finds layer id in sess: a floating layer, or, with l nil, the
// tiled layer of w. Called with s.mu held.
func findLayer(sess *Session, id string) (w *Window, l *Layer, ok bool) {
	for _, w := range sess.Windows {
		if w.LayerID == id {
			return w, nil, true
		}
		if l := w.layer(id); l != nil {
			return w, l, true
		}
	}
	return nil, nil, false
}

// layerReq is the common part of the layer methods.
type layerReq struct {
	SessionID string  `json:"session_id"`
	LayerID   *string `json:"layer_id"`
}

// lookupLayer checks a layer request's ID and finds the layer. Called with
// s.mu held.
func (s *Server) lookupLayer(req layerReq) (*Session, *Window, *Layer, *proto.Error) {
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, nil, nil, perr
	}
	w, l, ok := findLayer(sess, *req.LayerID)
	if !ok {
		return nil, nil, nil, proto.Errorf("not_found", "layer %s not found", *req.LayerID)
	}
	return sess, w, l, nil
}

// checkLayerReq checks a layer ID's presence and form.
func checkLayerReq(req layerReq) *proto.Error {
	if req.LayerID == nil || *req.LayerID == "" {
		return proto.Errorf("bad_request", "input: validating: layer_id is required")
	}
	return checkIDForm("layer", *req.LayerID)
}

func (s *Server) mNewLayer(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string          `json:"session_id"`
		WindowID  *string         `json:"window_id"`
		Bounds    json.RawMessage `json:"bounds"`
		Layout    *layoutReq      `json:"layout"`
		Focus     bool            `json:"focus"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.WindowID != nil {
		if perr := checkIDForm("window", *req.WindowID); perr != nil {
			return nil, perr
		}
	}
	bounds, perr := readBounds(req.Bounds)
	if perr != nil {
		return nil, perr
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
	var w *Window
	if req.WindowID != nil && *req.WindowID != "" {
		if w = findWindow(sess, *req.WindowID); w == nil {
			return nil, proto.Errorf("not_found", "window %s not found", *req.WindowID)
		}
	} else if w = sess.activeWindow(); w == nil {
		return nil, errNoWindows()
	}
	if n, max := len(w.blocks())+req.Layout.count(), s.paneLimit(); n > max { // TREE-CAP-003
		return nil, errPaneCap(w.ID, n, max)
	}
	root, blocks, _, perr := s.buildLayout(sess, req.Layout)
	if perr != nil {
		return nil, perr
	}
	l := &Layer{ID: proto.NewID("layer"), Bounds: bounds, Root: root}
	w.Floating = append(w.Floating, l)
	for _, b := range blocks {
		b.win = w
	}
	s.announceBlocks(sess, c, blocks)
	if req.Focus {
		s.setFocus(sess, w, blocks[0])
	}
	rev := s.bump(sess)
	if req.Focus {
		s.noteFocus(c, sess)
	}
	return o("layer_id", l.ID, "block_ids", blockIDs(blocks), "revision", rev), nil
}

func (s *Server) mCloseLayer(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req layerReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkLayerReq(req); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	sess, w, l, perr := s.lookupLayer(req)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if l == nil {
		s.mu.Unlock()
		return nil, proto.Errorf("bad_request", "cannot close tiled layer %s", w.LayerID)
	}
	before := focusOf(sess)
	blocks := l.Root.leaves(nil)
	w.Floating = slices.DeleteFunc(w.Floating, func(x *Layer) bool { return x == l })
	for _, z := range []string{w.Zoomed, w.FloatZoomed} {
		if z != "" && w.find(z) == nil {
			w.unzoom(z)
		}
	}
	if w.Focused != "" && w.find(w.Focused) == nil && !w.empty() {
		w.refocus(nil) // as for a closed block, a minimized layer included (observed)
	}
	for _, b := range blocks {
		s.emit(sess, "block_closed", o("block_id", b.ID))
		b.end()
	}
	if w.empty() {
		s.removeWindow(sess, w)
	}
	rev := s.bump(sess)
	s.noteMoved(c, sess, before)
	s.mu.Unlock()
	waitReaped(termsOf(blocks))
	return o("revision", rev), nil
}

func (s *Server) mRaiseLayer(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.restackLayer(payload, true)
}

func (s *Server) mLowerLayer(c *conn, payload json.RawMessage) (any, *proto.Error) {
	return s.restackLayer(payload, false)
}

// restackLayer moves a floating layer to the front or back, or just in
// front of or behind another (TREE-LAYER-003).
func (s *Server) restackLayer(payload json.RawMessage, raise bool) (any, *proto.Error) {
	var req struct {
		layerReq
		RelativeLayerID *string `json:"relative_layer_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkLayerReq(req.layerReq); perr != nil {
		return nil, perr
	}
	rel := ""
	if req.RelativeLayerID != nil {
		rel = *req.RelativeLayerID
	}
	if perr := checkIDForm("layer", rel); perr != nil {
		return nil, perr
	}
	if rel == *req.LayerID {
		return nil, proto.Errorf("bad_request", "input: validating: relative_layer_id must identify a different layer")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, w, l, perr := s.lookupLayer(req.layerReq)
	if perr != nil {
		return nil, perr
	}
	if l == nil {
		return nil, proto.Errorf("bad_request", "cannot raise or lower tiled layer %s", w.LayerID)
	}
	order := slices.DeleteFunc(slices.Clone(w.Floating), func(x *Layer) bool { return x == l })
	at := 0 // to the back
	if raise {
		at = len(order) // to the front
	}
	if rel != "" {
		rw, rl, ok := findLayer(sess, rel)
		switch {
		case !ok:
			return nil, proto.Errorf("not_found", "layer %s not found", rel)
		case rl == nil:
			return nil, proto.Errorf("bad_request", "relative layer %s is a tiled layer, not a floating layer", rel)
		case rw != w:
			return nil, proto.Errorf("bad_request", "relative layer %s is not in the same window as layer %s", rel, l.ID)
		}
		at = slices.Index(order, rl)
		if raise {
			at++
		}
	}
	order = slices.Insert(order, at, l)
	if slices.Equal(order, w.Floating) {
		return o("revision", sess.Revision), nil
	}
	w.Floating = order
	return o("revision", s.bump(sess)), nil
}

func (s *Server) mResizeLayer(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		layerReq
		Bounds json.RawMessage `json:"bounds"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkLayerReq(req.layerReq); perr != nil {
		return nil, perr
	}
	bounds, perr := readBounds(req.Bounds)
	if perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, w, l, perr := s.lookupLayer(req.layerReq)
	if perr != nil {
		return nil, perr
	}
	if l == nil {
		return nil, proto.Errorf("bad_request", "cannot resize tiled layer %s", w.LayerID)
	}
	if l.Bounds == bounds {
		return o("revision", sess.Revision), nil
	}
	l.Bounds = bounds
	return o("revision", s.bump(sess)), nil
}

func (s *Server) mSetLayerState(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		layerReq
		State string `json:"state"`
		Focus bool   `json:"focus"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkLayerReq(req.layerReq); perr != nil {
		return nil, perr
	}
	if req.State != "normal" && req.State != "minimized" {
		return nil, proto.Errorf("bad_request", "input: validating: state must be 'normal' or 'minimized'")
	}
	if req.Focus && req.State != "normal" {
		return nil, proto.Errorf("bad_request", "input: validating: focus needs state to be 'normal'")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, w, l, perr := s.lookupLayer(req.layerReq)
	if perr != nil {
		return nil, perr
	}
	if l == nil {
		if req.State == "minimized" {
			return nil, proto.Errorf("bad_request", "cannot change tiled layer state %s", w.LayerID)
		}
		return o("revision", sess.Revision), nil
	}
	if req.State == "minimized" {
		if l.Minimized {
			return o("revision", sess.Revision), nil
		}
		l.Minimized = true
		if len(w.shownBlocks()) == 0 {
			l.Minimized = false
			return nil, proto.Errorf("bad_request", "cannot minimize layer %s: it has the window's last visible panes", l.ID)
		}
		if w.layerOf(w.FloatZoomed) == l {
			w.FloatZoomed = ""
		}
		before := focusOf(sess)
		if w.layerOf(w.Focused) == l {
			w.refocusShownNear(w.paneBeside(w.Focused))
		}
		rev := s.bump(sess)
		s.noteMoved(c, sess, before)
		return o("revision", rev), nil
	}
	changed := l.Minimized
	l.Minimized = false
	if req.Focus {
		// Raised, focused and its window made active, as one change.
		if i := slices.Index(w.Floating, l); i != len(w.Floating)-1 {
			w.Floating = append(slices.Delete(w.Floating, i, i+1), l)
			changed = true
		}
		// The layer's most recently focused block, else its first. Once
		// the layer has had a focus, the window's history is not walked:
		// a remembered block that left the layer (a swap) gives the
		// first block, not one that came in (observed). The focused
		// block counts only after that: one a move brought into the
		// layer with the focus does not replace what the layer
		// remembers until a focus request or a swap (observed).
		focus := l.Root.leaves(nil)[0]
		look := []string{w.last[l.ID]}
		for _, id := range look {
			if n := l.Root.find(id); n != nil {
				focus = n.Block
				break
			}
		}
		if s.setFocus(sess, w, focus) {
			changed = true
		}
	}
	if !changed {
		return o("revision", sess.Revision), nil
	}
	rev := s.bump(sess)
	if req.Focus {
		s.noteFocus(c, sess)
	}
	return o("revision", rev), nil
}

func (s *Server) mFloatBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string          `json:"session_id"`
		BlockID   *string         `json:"block_id"`
		Bounds    json.RawMessage `json:"bounds"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == nil || *req.BlockID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	}
	if perr := checkIDForm("block", *req.BlockID); perr != nil {
		return nil, perr
	}
	bounds, perr := readBounds(req.Bounds)
	if perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	b, w := findAnyBlock(sess, *req.BlockID)
	switch {
	case b == nil:
		return nil, blockNotFound(*req.BlockID)
	case w == nil:
		return nil, proto.Errorf("not_found", "block %s not found in any window", b.ID)
	}
	if l := w.layerOf(b.ID); l != nil {
		return nil, proto.Errorf("bad_request", "block %s is already in floating layer %s", b.ID, l.ID)
	}
	// The block leaves the tiled layout, which may be left empty; focus
	// stays where it was, and a zoom on the block ends (TREE-LAYER-002).
	detachLeaf(w, b.ID)
	w.unzoom(b.ID)
	l := &Layer{ID: proto.NewID("layer"), Bounds: bounds, Root: &Node{Block: b}}
	w.Floating = append(w.Floating, l)
	return o("layer_id", l.ID, "revision", s.bump(sess)), nil
}

func (s *Server) mDetachBlock(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID string  `json:"session_id"`
		BlockID   *string `json:"block_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == nil || *req.BlockID == "" {
		return nil, proto.Errorf("bad_request", "input: validating: block_id is required")
	}
	if perr := checkIDForm("block", *req.BlockID); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		return nil, perr
	}
	b, w := findAnyBlock(sess, *req.BlockID)
	if b == nil {
		return nil, proto.Errorf("not_found", "block not found: %s", *req.BlockID)
	}
	if w == nil {
		return o("revision", sess.Revision), nil // already detached
	}
	// The block keeps running, out of every view (TREE-DETACH-001).
	before := focusOf(sess)
	if removeBlock(w, b) {
		s.removeWindow(sess, w)
	}
	b.win = nil
	sess.Detached = append(sess.Detached, b)
	rev := s.bump(sess)
	s.noteMoved(c, sess, before)
	return o("revision", rev), nil
}
