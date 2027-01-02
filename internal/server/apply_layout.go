// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ApplyLayoutMethod lays out a window's tiled layer anew in one step
// (TUI-TPL-003): nemo's own, like the other nemo.* methods.
const ApplyLayoutMethod = "nemo.window.apply_layout"

func init() { nemoMethods[ApplyLayoutMethod] = (*Server).mApplyLayout }

// applyNode is a node of the new layout: a block the window has, by ID; a
// new block; or a split.
type applyNode struct {
	BlockID string `json:"block_id"`
	Block   *struct {
		Flavor  string          `json:"flavor"`
		Options json.RawMessage `json:"options"`
		Label   string          `json:"label"`
	} `json:"block"`
	Split *struct {
		Direction string     `json:"direction"`
		Ratio     *float64   `json:"ratio"`
		Before    *applyNode `json:"before"`
		After     *applyNode `json:"after"`
	} `json:"split"`
}

// problem says what is wrong with the node's shape, naming its place.
func (n *applyNode) problem(where string) string {
	if n == nil {
		return where + "is empty"
	}
	kinds := 0
	for _, set := range []bool{n.BlockID != "", n.Block != nil, n.Split != nil} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return where + "must hold exactly one of block_id, block or split"
	}
	switch {
	case n.Block != nil && n.Block.Flavor == "":
		return where + "block: flavor is required"
	case n.Split != nil:
		if d := n.Split.Direction; d != "horizontal" && d != "vertical" {
			return fmt.Sprintf("%ssplit direction %q is neither horizontal nor vertical", where, d)
		}
		if !ratioOK(n.Split.Ratio) {
			return where + "split ratio must be greater than 0 and less than 1"
		}
		if p := n.Split.Before.problem(where + "split before: "); p != "" {
			return p
		}
		return n.Split.After.problem(where + "split after: ")
	}
	return ""
}

// walk calls f on each leaf, in order.
func (n *applyNode) walk(f func(*applyNode)) {
	if n.Split != nil {
		n.Split.Before.walk(f)
		n.Split.After.walk(f)
		return
	}
	f(n)
}

// mApplyLayout replaces a window's tiled layout. Blocks it names keep
// their programs and move; new ones start; blocks of the tiled layer it
// leaves out must be listed in close_blocks, which closes them, so a pane
// added since the caller looked is refused, not closed unseen. Floating
// layers stay as they are. Other clients see one session_view_changed.
// Every split of the new layout gets a new split ID.
func (s *Server) mApplyLayout(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		SessionID   string     `json:"session_id"`
		WindowID    string     `json:"window_id"`
		Layout      *applyNode `json:"layout"`
		CloseBlocks []string   `json:"close_blocks"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.Layout == nil {
		return nil, proto.Errorf("bad_request", "input: validating: layout is required")
	}
	if p := req.Layout.problem("layout: "); p != "" {
		return nil, proto.Errorf("bad_request", "input: validating: %s", p)
	}
	s.mu.Lock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	w := findWindow(sess, req.WindowID)
	if req.WindowID == "" {
		w = sess.activeWindow()
	}
	if w == nil {
		s.mu.Unlock()
		return nil, proto.Errorf("not_found", "window %s not found", req.WindowID)
	}
	have := map[string]*Block{}
	for _, b := range w.Root.leaves(nil) {
		have[b.ID] = b
	}
	used := map[string]bool{}
	newCount := 0
	var bad *proto.Error
	req.Layout.walk(func(n *applyNode) {
		switch {
		case bad != nil:
		case n.BlockID == "":
			newCount++
		case have[n.BlockID] == nil:
			bad = proto.Errorf("bad_request", "block %s is not in the window's tiled layout", n.BlockID)
		case used[n.BlockID]:
			bad = proto.Errorf("bad_request", "block %s is placed twice", n.BlockID)
		default:
			used[n.BlockID] = true
		}
	})
	if bad != nil {
		s.mu.Unlock()
		return nil, bad
	}
	closing := map[string]bool{}
	for _, id := range req.CloseBlocks {
		switch {
		case have[id] == nil:
			bad = proto.Errorf("bad_request", "close_blocks: block %s is not in the window's tiled layout", id)
		case used[id]:
			bad = proto.Errorf("bad_request", "close_blocks: block %s is also placed", id)
		}
		if bad != nil {
			s.mu.Unlock()
			return nil, bad
		}
		closing[id] = true
	}
	var others []*Block
	for _, b := range w.Root.leaves(nil) {
		if !used[b.ID] {
			if !closing[b.ID] {
				s.mu.Unlock()
				return nil, proto.Errorf("bad_request", "the layout leaves out block %s: place it, or list it in close_blocks to close it", b.ID)
			}
			others = append(others, b)
		}
	}
	floating := 0
	for _, l := range w.Floating {
		floating += len(l.Root.leaves(nil))
	}
	if n, max := len(used)+newCount+floating, s.paneLimit(); n > max { // TREE-CAP-003
		s.mu.Unlock()
		return nil, errPaneCap(w.ID, n, max)
	}
	var created []*Block
	var build func(n *applyNode) (*Node, *proto.Error)
	build = func(n *applyNode) (*Node, *proto.Error) {
		switch {
		case n.BlockID != "":
			return &Node{Block: have[n.BlockID]}, nil
		case n.Block != nil:
			b, perr := s.newLayoutBlock(c, sess, n.Block.Flavor, n.Block.Options, n.Block.Label)
			if perr != nil {
				return nil, perr
			}
			created = append(created, b)
			return &Node{Block: b}, nil
		}
		before, perr := build(n.Split.Before)
		if perr != nil {
			return nil, perr
		}
		after, perr := build(n.Split.After)
		if perr != nil {
			return nil, perr
		}
		sn := &Node{SplitID: proto.NewID("split"), Direction: n.Split.Direction, Ratio: splitRatio(n.Split.Ratio), Before: before, After: after}
		before.parent, after.parent = sn, sn
		return sn, nil
	}
	delta := max(0, newCount-len(others))
	if err := s.reserveBlocks(delta); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	root, perr := build(req.Layout)
	s.reservedBlocks -= delta
	if perr != nil {
		for _, b := range created {
			b.end()
		}
		s.mu.Unlock()
		return nil, perr
	}
	w.Root = root
	for _, b := range created {
		b.win = w
	}
	gone := map[string]bool{}
	for _, b := range others {
		gone[b.ID] = true
	}
	if gone[w.Focused] || w.Focused == "" {
		w.Focused = root.leaves(nil)[0].ID
	}
	if gone[w.Zoomed] {
		w.Zoomed = ""
	}
	if gone[w.FloatZoomed] {
		w.FloatZoomed = ""
	}
	s.announceBlocks(sess, c, created)
	rev := s.bump(sess)
	for _, b := range others {
		s.emit(sess, "block_closed", b.eventFields("request"))
		b.end()
	}
	s.mu.Unlock()
	waitReaped(termsOf(others))
	return o("window_id", w.ID, "block_ids", blockIDs(created), "revision", rev), nil
}
