// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"encoding/json"
	"slices"
	"strings"
)

// View is a session view, as session.view returns it (TREE-M-VIEW-001).
type View struct {
	SessionID      string       `json:"session_id"`
	Label          string       `json:"label,omitempty"`
	Revision       int64        `json:"revision"`
	ActiveWindowID string       `json:"active_window_id"`
	Windows        []ViewWindow `json:"windows"`
}

// ViewWindow is one window of a view.
type ViewWindow struct {
	WindowID           string      `json:"window_id"`
	Label              string      `json:"label,omitempty"`
	Focused            string      `json:"focused_block_id"`
	ZoomedBlockID      string      `json:"zoomed_block_id,omitempty"`
	TiledZoomedBlockID string      `json:"tiled_zoomed_block_id,omitempty"`
	Layers             []ViewLayer `json:"layers"`
}

// ViewLayer is one layer of a window: the tiled one, or a floating one.
type ViewLayer struct {
	LayerID string      `json:"layer_id,omitempty"`
	Kind    string      `json:"kind"`
	State   string      `json:"state,omitempty"`
	Bounds  []float64   `json:"bounds,omitempty"` // x, y, width, height, as fractions of the window
	Layout  *Node       `json:"layout"`
	Blocks  []ViewBlock `json:"blocks,omitempty"`
}

// ViewBlock describes a block shown in a layer.
type ViewBlock struct {
	UI          []string `json:"ui,omitempty"`
	BlockID     string   `json:"block_id"`
	Flavor      string   `json:"flavor,omitempty"`
	Label       string   `json:"label,omitempty"`
	HostID      string   `json:"host_id,omitempty"`
	Owner       string   `json:"owner,omitempty"`
	CreatorName string   `json:"creator_name,omitempty"`
}

// Node is a layout node: a leaf with a block, or a split.
type Node struct {
	BlockID string    `json:"block_id,omitempty"`
	Rect    []float64 `json:"rect,omitempty"` // x, y, width, height, as fractions of the layer
	Split   *Split    `json:"split,omitempty"`
}

// Split divides a node in two.
type Split struct {
	SplitID   string  `json:"split_id,omitempty"`
	Direction string  `json:"direction"` // horizontal: side by side; vertical: stacked
	Ratio     float64 `json:"ratio"`
	Before    *Node   `json:"before"`
	After     *Node   `json:"after"`
}

// ParseView decodes a session view.
func ParseView(raw []byte) (View, error) {
	var v View
	err := json.Unmarshal(raw, &v)
	return v, err
}

// Window returns the window with id, if the view has it.
func (v View) Window(id string) (ViewWindow, bool) {
	for _, w := range v.Windows {
		if w.WindowID == id {
			return w, true
		}
	}
	return ViewWindow{}, false
}

// Tiled returns the window's tiled layout, or nil.
func (w ViewWindow) Tiled() *Node {
	for _, l := range w.Layers {
		if l.Kind == "tiled" || l.Kind == "" {
			return l.Layout
		}
	}
	return nil
}

// FirstLeaf returns the block of the first leaf, or "".
func (n *Node) FirstLeaf() string {
	for n != nil && n.Split != nil {
		n = n.Split.Before
	}
	if n == nil {
		return ""
	}
	return n.BlockID
}

// LastLeaf returns the block of the last leaf, or "".
func (n *Node) LastLeaf() string {
	for n != nil && n.Split != nil {
		n = n.Split.After
	}
	if n == nil {
		return ""
	}
	return n.BlockID
}

// Leaves appends the tree's blocks, in order, to out.
func (n *Node) Leaves(out []string) []string {
	switch {
	case n == nil:
	case n.Split == nil:
		out = append(out, n.BlockID)
	default:
		out = n.Split.After.Leaves(n.Split.Before.Leaves(out))
	}
	return out
}

// Has reports whether blk is one of the tree's leaves.
func (n *Node) Has(blk string) bool {
	for _, l := range n.Leaves(nil) {
		if l == blk {
			return true
		}
	}
	return false
}

// Shape describes a split tree without its ratios: two trees with the
// same shape show the same blocks in the same arrangement.
func (n *Node) Shape(b *strings.Builder) {
	switch {
	case n == nil:
		b.WriteString("-")
	case n.Split == nil:
		b.WriteString(n.BlockID)
	default:
		b.WriteString("(" + n.Split.Direction + " ")
		n.Split.Before.Shape(b)
		b.WriteString(" ")
		n.Split.After.Shape(b)
		b.WriteString(")")
	}
}

// Only returns the tree with just the blocks keep accepts, closing up the
// splits left with one side.
func (n *Node) Only(keep func(string) bool) *Node {
	switch {
	case n == nil:
		return nil
	case n.Split == nil:
		if keep(n.BlockID) {
			return n
		}
		return nil
	}
	before, after := n.Split.Before.Only(keep), n.Split.After.Only(keep)
	switch {
	case before == nil:
		return after
	case after == nil:
		return before
	}
	c := *n.Split
	c.Before, c.After = before, after
	return &Node{Split: &c}
}

// Creator identifies the action namespace for this block. Older
// descriptions may only carry the qualified flavor.
func (b ViewBlock) Creator() string {
	if b.CreatorName != "" {
		return b.CreatorName
	}
	if i := strings.LastIndexByte(b.Flavor, '.'); i > 0 {
		return b.Flavor[:i]
	}
	return ""
}

// TerminalUI follows the block's advertised capabilities. Older servers
// omit UI metadata for shell blocks.
func (b ViewBlock) TerminalUI() bool {
	if b.UI == nil {
		return b.Flavor == "" || b.Flavor == ShellFlavor
	}
	return slices.Contains(b.UI, "terminal")
}
