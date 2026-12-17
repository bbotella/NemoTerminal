// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"encoding/json"
	"fmt"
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

// Bridge mirrors one session into one Ghostty window (GHOSTTY-MIRROR-001).
type Bridge struct {
	G Ghostty
	// Attach returns what the surface for a block runs (nemo attach).
	Attach func(blockID string) Surface

	window string            // Ghostty window ID
	tabs   map[string]string // Rex window ID -> Ghostty tab ID
	terms  map[string]string // block ID -> Ghostty terminal ID
	active string            // last Rex window made the selected tab
}

// Terminal returns the Ghostty terminal showing a block.
func (b *Bridge) Terminal(blockID string) (string, bool) {
	t, ok := b.terms[blockID]
	return t, ok
}

// Sync brings Ghostty in line with a view: new windows become tabs and new
// blocks become splits (GHOSTTY-MIRROR-001/002). Closed blocks need nothing:
// their attach ends and Ghostty closes the surface (GHOSTTY-CLOSE-001).
func (b *Bridge) Sync(ctx context.Context, v View) error {
	if b.tabs == nil {
		b.tabs, b.terms = map[string]string{}, map[string]string{}
	}
	for _, w := range v.Windows {
		root := w.tiled()
		if root == nil {
			continue
		}
		if _, ok := b.tabs[w.WindowID]; !ok {
			first := root.firstLeaf()
			var tab, term string
			var err error
			if b.window == "" {
				b.window, tab, term, err = b.G.NewWindow(ctx, b.Attach(first))
			} else {
				tab, term, err = b.G.NewTab(ctx, b.window, b.Attach(first))
			}
			if err != nil {
				return fmt.Errorf("opening a tab for %s: %w", w.WindowID, err)
			}
			b.tabs[w.WindowID] = tab
			b.terms[first] = term
			if err := b.build(ctx, root, term); err != nil {
				return err
			}
			continue
		}
		if err := b.grow(ctx, root); err != nil {
			return err
		}
	}
	if tab, ok := b.tabs[v.ActiveWindowID]; ok && v.ActiveWindowID != b.active {
		b.active = v.ActiveWindowID
		if err := b.G.SelectTab(ctx, b.window, tab); err != nil {
			return err
		}
	}
	return nil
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

// grow adds the blocks of a known tab that have no terminal yet, splitting
// the neighbour they were split from.
func (b *Bridge) grow(ctx context.Context, n *Node) error {
	if n == nil || n.Split == nil {
		return nil
	}
	s := n.Split
	_, beforeKnown := b.terms[s.Before.firstLeaf()]
	_, afterKnown := b.terms[s.After.firstLeaf()]
	switch {
	case beforeKnown && !afterKnown:
		anchor := b.terms[s.Before.lastLeaf()]
		if anchor == "" {
			anchor = b.terms[s.Before.firstLeaf()]
		}
		first := s.After.firstLeaf()
		t, err := b.G.Split(ctx, anchor, direction(s.Direction, false), b.Attach(first))
		if err != nil {
			return err
		}
		b.terms[first] = t
		if err := b.build(ctx, s.After, t); err != nil {
			return err
		}
	case afterKnown && !beforeKnown:
		first := s.Before.firstLeaf()
		t, err := b.G.Split(ctx, b.terms[s.After.firstLeaf()], direction(s.Direction, true), b.Attach(first))
		if err != nil {
			return err
		}
		b.terms[first] = t
		if err := b.build(ctx, s.Before, t); err != nil {
			return err
		}
	}
	if err := b.grow(ctx, s.Before); err != nil {
		return err
	}
	return b.grow(ctx, s.After)
}
