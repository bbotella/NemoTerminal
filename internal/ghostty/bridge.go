// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// View is the part of a session view (TREE-M-VIEW-001) the bridge uses.
type View struct {
	SessionID      string       `json:"session_id"`
	ActiveWindowID string       `json:"active_window_id"`
	Windows        []ViewWindow `json:"windows"`
}

type ViewWindow struct {
	WindowID string      `json:"window_id"`
	Focused  string      `json:"focused_block_id"`
	Layers   []ViewLayer `json:"layers"`
}

type ViewLayer struct {
	Kind   string `json:"kind"`
	Layout *Node  `json:"layout"`
}

// Node is a layout node: a leaf with a block, or a split.
type Node struct {
	BlockID string `json:"block_id,omitempty"`
	Split   *struct {
		Direction string  `json:"direction"` // horizontal: side by side; vertical: stacked
		Ratio     float64 `json:"ratio"`
		Before    *Node   `json:"before"`
		After     *Node   `json:"after"`
	} `json:"split,omitempty"`
}

func (n *Node) firstLeaf() string {
	for n != nil && n.Split != nil {
		n = n.Split.Before
	}
	if n == nil {
		return ""
	}
	return n.BlockID
}

func (n *Node) lastLeaf() string {
	for n != nil && n.Split != nil {
		n = n.Split.After
	}
	if n == nil {
		return ""
	}
	return n.BlockID
}

func (w ViewWindow) tiled() *Node {
	for _, l := range w.Layers {
		if l.Kind == "tiled" || l.Kind == "" {
			return l.Layout
		}
	}
	return nil
}

// ParseView decodes a session view.
func ParseView(raw []byte) (View, error) {
	var v View
	err := json.Unmarshal(raw, &v)
	return v, err
}

// shape describes a split tree without its ratios: two trees with the same
// shape show the same blocks in the same arrangement.
func (n *Node) shape(b *strings.Builder) {
	switch {
	case n == nil:
		b.WriteString("-")
	case n.Split == nil:
		b.WriteString(n.BlockID)
	default:
		b.WriteString("(" + n.Split.Direction + " ")
		n.Split.Before.shape(b)
		b.WriteString(" ")
		n.Split.After.shape(b)
		b.WriteString(")")
	}
}

func (n *Node) leaves(out []string) []string {
	switch {
	case n == nil:
	case n.Split == nil:
		out = append(out, n.BlockID)
	default:
		out = n.Split.After.leaves(n.Split.Before.leaves(out))
	}
	return out
}

// Bridge mirrors one session into one Ghostty window (GHOSTTY-MIRROR-001).
// It remembers what it created and, before changing anything, checks it
// against what Ghostty still has (GHOSTTY-CLOSE-001).
type Bridge struct {
	G Ghostty
	// Attach returns what the surface for a block runs (nemo attach).
	Attach func(blockID string) Surface

	window  string            // Ghostty window ID ("" when there is none)
	tabs    map[string]string // session window ID -> Ghostty tab ID
	terms   map[string]string // block ID -> Ghostty terminal ID
	shapes  map[string]string // session window ID -> shape last mirrored
	active  string            // session window last made the selected tab
	focused string            // block whose surface the bridge last focused
}

// Terminal returns the Ghostty terminal showing a block.
func (b *Bridge) Terminal(blockID string) (string, bool) {
	t, ok := b.terms[blockID]
	return t, ok
}

// Tab returns the Ghostty tab showing a session window.
func (b *Bridge) Tab(windowID string) (string, bool) {
	t, ok := b.tabs[windowID]
	return t, ok
}

// Sync brings Ghostty in line with a view (GHOSTTY-MIRROR-001/002). Only
// session windows whose split tree changed since the last Sync are touched:
// a new one becomes a tab, a changed one grows by splits, or is rebuilt as a
// new tab when splitting cannot reproduce its tree. A surface, tab or window
// the user closed in Ghostty is forgotten and shown again the next time its
// session window's tree changes (GHOSTTY-CLOSE-001).
func (b *Bridge) Sync(ctx context.Context, v View) error {
	if b.tabs == nil {
		b.tabs, b.terms, b.shapes = map[string]string{}, map[string]string{}, map[string]string{}
	}
	roots := map[string]*Node{}
	shapes := map[string]string{}
	blocks := map[string]bool{}
	work := false
	for _, w := range v.Windows {
		root := w.tiled()
		if root == nil {
			continue
		}
		var sb strings.Builder
		root.shape(&sb)
		roots[w.WindowID], shapes[w.WindowID] = root, sb.String()
		for _, id := range root.leaves(nil) {
			blocks[id] = true
		}
		if b.shapes[w.WindowID] != shapes[w.WindowID] {
			work = true
		}
	}
	// Forget what the server no longer has. Ghostty closes those surfaces
	// itself when their attach ends.
	for id := range b.terms {
		if !blocks[id] {
			delete(b.terms, id)
		}
	}
	for id := range b.shapes {
		if roots[id] == nil {
			delete(b.shapes, id)
			delete(b.tabs, id)
		}
	}
	if _, ok := b.tabs[v.ActiveWindowID]; ok && v.ActiveWindowID != b.active {
		work = true
	}
	for _, w := range v.Windows {
		if w.WindowID == v.ActiveWindowID && w.Focused != "" && w.Focused != b.focused {
			if _, shown := b.terms[w.Focused]; shown {
				work = true // focus to mirror
			}
		}
	}
	if !work {
		return nil
	}
	// Forget what the user closed in Ghostty.
	if b.window != "" {
		st, err := b.G.List(ctx)
		if err != nil {
			return fmt.Errorf("listing Ghostty windows: %w", err)
		}
		b.prune(st)
	}
	for _, w := range v.Windows {
		root := roots[w.WindowID]
		if root == nil || b.shapes[w.WindowID] == shapes[w.WindowID] {
			continue
		}
		if err := b.syncWindow(ctx, w.WindowID, root); err != nil {
			// Retry this window at the next Sync, after a new listing.
			delete(b.shapes, w.WindowID)
			return err
		}
		b.shapes[w.WindowID] = shapes[w.WindowID]
		b.focused = "" // new surfaces take Ghostty's focus
	}
	if tab, ok := b.tabs[v.ActiveWindowID]; ok && v.ActiveWindowID != b.active {
		if err := b.G.SelectTab(ctx, b.window, tab); err != nil {
			return err
		}
		b.active = v.ActiveWindowID
		b.focused = ""
	}
	// Focus the surface of the active window's focused block (GHOSTTY-FOCUS-001).
	for _, w := range v.Windows {
		if w.WindowID != v.ActiveWindowID || w.Focused == "" || w.Focused == b.focused {
			continue
		}
		if r := roots[w.WindowID]; r != nil && len(r.leaves(nil)) == 1 {
			b.focused = w.Focused // a lone surface has the focus already
			continue
		}
		if term, ok := b.terms[w.Focused]; ok {
			if err := b.G.Focus(ctx, term); err != nil {
				return err
			}
			b.focused = w.Focused
		}
	}
	return nil
}

// prune drops the window, tabs and terminals Ghostty no longer has.
func (b *Bridge) prune(st State) {
	if !st.Windows[b.window] {
		b.window = ""
	}
	for id, tab := range b.tabs {
		if w, ok := st.Tabs[tab]; !ok || w != b.window {
			delete(b.tabs, id)
			if b.active == id {
				b.active = ""
			}
		}
	}
	for id, term := range b.terms {
		if _, ok := st.Terms[term]; !ok {
			delete(b.terms, id)
		}
	}
}

// syncWindow mirrors one session window whose tree changed.
func (b *Bridge) syncWindow(ctx context.Context, id string, root *Node) error {
	tab, ok := b.tabs[id]
	if !ok {
		return b.newTab(ctx, id, root)
	}
	if b.knownIn(root) > 0 && b.growable(root) {
		return b.grow(ctx, root)
	}
	// Splits cannot reproduce the tree: open the tab again, then close the
	// old one (closing it first could close the window with it).
	for _, blk := range root.leaves(nil) {
		delete(b.terms, blk)
	}
	if err := b.newTab(ctx, id, root); err != nil {
		return err
	}
	return b.G.CloseTab(ctx, b.window, tab)
}

// newTab opens a tab (and the window, when there is none) for a session
// window and builds its tree.
func (b *Bridge) newTab(ctx context.Context, id string, root *Node) error {
	first := root.firstLeaf()
	var tab, term string
	var err error
	if b.window == "" {
		var win string
		win, tab, term, err = b.G.NewWindow(ctx, b.Attach(first))
		if err == nil {
			b.window = win
		}
	} else {
		tab, term, err = b.G.NewTab(ctx, b.window, b.Attach(first))
	}
	if err != nil {
		return fmt.Errorf("opening a tab for %s: %w", id, err)
	}
	b.tabs[id] = tab
	b.terms[first] = term
	b.active = "" // the new tab took the selection
	return b.build(ctx, root, term)
}

func direction(split string, before bool) Direction {
	switch {
	case split == "vertical" && before:
		return Up
	case split == "vertical":
		return Down
	case before:
		return Left
	}
	return Right
}

// build lays out a subtree whose region is currently the terminal term,
// which already shows the subtree's first leaf.
func (b *Bridge) build(ctx context.Context, n *Node, term string) error {
	if n == nil || n.Split == nil {
		return nil
	}
	first := n.Split.After.firstLeaf()
	t2, err := b.G.Split(ctx, term, direction(n.Split.Direction, false), b.Attach(first))
	if err != nil {
		return fmt.Errorf("splitting for %s: %w", first, err)
	}
	b.terms[first] = t2
	if err := b.build(ctx, n.Split.Before, term); err != nil {
		return err
	}
	return b.build(ctx, n.Split.After, t2)
}

// knownIn counts the blocks of a subtree that have a terminal.
func (b *Bridge) knownIn(n *Node) int {
	k := 0
	for _, blk := range n.leaves(nil) {
		if _, ok := b.terms[blk]; ok {
			k++
		}
	}
	return k
}

// growable reports whether splitting terminals turns what Ghostty shows of
// a tree (its known blocks) into the whole tree. That holds when every
// subtree with no terminal is the sibling of a single known block: Ghostty
// splits one terminal, never a group of them.
func (b *Bridge) growable(n *Node) bool {
	if n == nil || n.Split == nil {
		return true
	}
	s := n.Split
	kb, ka := b.knownIn(s.Before), b.knownIn(s.After)
	switch {
	case kb == 0:
		return s.After != nil && s.After.Split == nil
	case ka == 0:
		return s.Before != nil && s.Before.Split == nil
	}
	return b.growable(s.Before) && b.growable(s.After)
}

// grow adds the blocks that have no terminal yet to a tree that growable
// accepted, splitting the single block each new subtree sits next to.
func (b *Bridge) grow(ctx context.Context, n *Node) error {
	if n == nil || n.Split == nil {
		return nil
	}
	s := n.Split
	kb, ka := b.knownIn(s.Before), b.knownIn(s.After)
	switch {
	case kb > 0 && ka == 0:
		first := s.After.firstLeaf()
		t, err := b.G.Split(ctx, b.terms[s.Before.BlockID], direction(s.Direction, false), b.Attach(first))
		if err != nil {
			return fmt.Errorf("splitting for %s: %w", first, err)
		}
		b.terms[first] = t
		return b.build(ctx, s.After, t)
	case ka > 0 && kb == 0:
		first := s.Before.firstLeaf()
		t, err := b.G.Split(ctx, b.terms[s.After.BlockID], direction(s.Direction, true), b.Attach(first))
		if err != nil {
			return fmt.Errorf("splitting for %s: %w", first, err)
		}
		b.terms[first] = t
		return b.build(ctx, s.Before, t)
	}
	if err := b.grow(ctx, s.Before); err != nil {
		return err
	}
	return b.grow(ctx, s.After)
}
