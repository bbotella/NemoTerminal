// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"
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
	Split   *Split `json:"split,omitempty"`
}

// Split divides a node in two.
type Split struct {
	Direction string  `json:"direction"` // horizontal: side by side; vertical: stacked
	Ratio     float64 `json:"ratio"`
	Before    *Node   `json:"before"`
	After     *Node   `json:"after"`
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

// Size is a block's size as the server has it (terminal method "size"):
// cells, and a cell's width and height in pixels.
type Size struct {
	Cols  int `json:"columns"`
	Rows  int `json:"rows"`
	CellW int `json:"cell_width_px"`
	CellH int `json:"cell_height_px"`
}

// Bridge mirrors one session into one Ghostty window (GHOSTTY-MIRROR-001).
// It remembers what it created and, before changing anything, checks it
// against what Ghostty still has (GHOSTTY-CLOSE-001).
type Bridge struct {
	G Ghostty
	// Attach returns what the surface for a block runs (nemo attach).
	Attach func(blockID string) Surface
	// Size reports a block's size. With it, the bridge moves Ghostty's
	// dividers to the session's split ratios (GHOSTTY-RATIO-001); without
	// it, Ghostty's even splits stay.
	Size func(ctx context.Context, blockID string) (Size, error)

	window  string            // Ghostty window ID ("" when there is none)
	tabs    map[string]string // session window ID -> Ghostty tab ID
	terms   map[string]string // block ID -> Ghostty terminal ID
	shapes  map[string]string // session window ID -> shape last mirrored
	trees   map[string]*Node  // session window ID -> tree last mirrored
	owner   map[string]string // block ID -> session window whose tab holds its terminal
	win     string            // session window syncWindow is working on
	left    map[string]bool   // session windows whose tab shows a block that moved away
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
		b.trees, b.owner = map[string]*Node{}, map[string]string{}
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
	// Forget what the server no longer has. The tab of a session window that
	// left the view is closed below, since its blocks may live on in another
	// session (GHOSTTY-CLOSE-002).
	gone := map[string]bool{}
	for id := range b.shapes {
		if roots[id] == nil {
			delete(b.shapes, id)
			delete(b.trees, id)
			if _, ok := b.tabs[id]; ok {
				gone[id] = true
				work = true
			}
		}
	}
	// The surface of a block that closed stays open in Ghostty 1.4 after its
	// attach ends, so the bridge closes it (GHOSTTY-CLOSE-003); those in a
	// tab that closes anyway are left to it.
	var ended []string
	for id, term := range b.terms {
		if !blocks[id] {
			delete(b.terms, id)
			if !gone[b.owner[id]] {
				ended = append(ended, term)
				work = true
			}
			delete(b.owner, id)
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
		var open []string
		for _, term := range ended {
			if _, ok := st.Terms[term]; ok {
				open = append(open, term)
			}
		}
		if err := b.closeEnded(ctx, open); err != nil {
			return err
		}
	}
	for id := range gone {
		tab, ok := b.tabs[id]
		delete(b.tabs, id)
		if b.active == id {
			b.active = ""
		}
		for blk, w := range b.owner {
			if w == id {
				delete(b.owner, blk)
				delete(b.terms, blk) // its surface closes with the tab
			}
		}
		if ok && b.window != "" {
			// The tab may be closing by itself already (its blocks
			// ended); failing to close it changes nothing.
			_ = b.G.CloseTab(ctx, b.window, tab)
			if len(b.tabs) == 0 {
				b.window = "" // Ghostty closes a window with its last tab
			}
		}
	}
	// Note, before any tab changes, which tabs show a block that now lives
	// in another window: syncing that window takes the block over.
	b.left = map[string]bool{}
	for id, old := range b.trees {
		for _, blk := range old.leaves(nil) {
			_, ok := b.terms[blk]
			if ok && b.owner[blk] == id && blocks[blk] && !roots[id].has(blk) {
				b.left[id] = true
			}
		}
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
		b.shapes[w.WindowID], b.trees[w.WindowID] = shapes[w.WindowID], root
		for _, blk := range root.leaves(nil) {
			b.owner[blk] = w.WindowID
		}
		if err := b.applyRatios(ctx, root); err != nil {
			return err
		}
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

// closeEnded closes the given surfaces once their attach has ended. An
// attach ends just after its block, so a surface still running is tried
// again a few times; one still running after that is left open rather than
// risk Ghostty asking the user to confirm (GHOSTTY-CLOSE-003).
func (b *Bridge) closeEnded(ctx context.Context, terms []string) error {
	for try := 0; len(terms) > 0 && try < closeTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(closeWait):
			}
		}
		var left []string
		for _, term := range terms {
			res, err := b.G.CloseEnded(ctx, term)
			if err != nil {
				return fmt.Errorf("closing Ghostty terminal %s: %w", term, err)
			}
			if res == "running" {
				left = append(left, term)
			}
		}
		terms = left
	}
	return nil
}

// How often and how long apart closeEnded tries a surface still running.
var closeTries, closeWait = 10, 100 * time.Millisecond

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
	b.win = id
	tab, ok := b.tabs[id]
	if !ok {
		return b.newTab(ctx, id, root)
	}
	if b.knownIn(root) > 0 && !b.left[id] && b.kept(b.trees[id], root) && b.growable(root) {
		return b.grow(ctx, root)
	}
	// Splits cannot reproduce the tree: open the tab again, then close the
	// old one (closing it first could close the window with it). The old
	// tab's terminals close with it.
	for _, blk := range append(root.leaves(nil), b.trees[id].leaves(nil)...) {
		if b.owner[blk] == id {
			delete(b.terms, blk)
		}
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

// shown reports whether a block has a terminal in the tab of the session
// window being synced.
func (b *Bridge) shown(blk string) bool {
	_, ok := b.terms[blk]
	return ok && b.owner[blk] == b.win
}

// knownIn counts the blocks of a subtree that have a terminal in the tab
// being synced. A block that came from another window has none there yet.
func (b *Bridge) knownIn(n *Node) int {
	k := 0
	for _, blk := range n.leaves(nil) {
		if b.shown(blk) {
			k++
		}
	}
	return k
}

// kept reports whether the tab shows its blocks the way the new tree
// arranges them (GHOSTTY-MIRROR-003): the shown blocks keep their order and
// nesting. A block moved or swapped within the window fails this, and the
// tab is rebuilt; so is a tab showing a block that left for another window
// (Bridge.left).
func (b *Bridge) kept(old, root *Node) bool {
	var o, n strings.Builder
	old.only(b.shown).shape(&o)
	root.only(b.shown).shape(&n)
	return o.String() == n.String()
}

func (n *Node) has(blk string) bool {
	for _, l := range n.leaves(nil) {
		if l == blk {
			return true
		}
	}
	return false
}

// only returns the tree with just the blocks keep accepts, closing up the
// splits left with one side, as Ghostty does when a surface goes away.
func (n *Node) only(keep func(string) bool) *Node {
	switch {
	case n == nil:
		return nil
	case n.Split == nil:
		if keep(n.BlockID) {
			return n
		}
		return nil
	}
	before, after := n.Split.Before.only(keep), n.Split.After.only(keep)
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

// applyRatios moves Ghostty's dividers in a tab the bridge just built or
// grew so that each split gives its before side the session's ratio
// (GHOSTTY-RATIO-001). Ghostty's tree has the session tree's shape, since
// the bridge builds it top-down. Splits are handled top-down: a split's
// sides are measured through the server, and when the before side is off
// by more than one cell, resize_split runs on a surface whose nearest split
// of that orientation is this one. A split whose two sides are both splits
// of its own orientation has no such surface and keeps Ghostty's ratio.
func (b *Bridge) applyRatios(ctx context.Context, root *Node) error {
	if b.Size == nil || root == nil || root.Split == nil {
		return nil
	}
	for _, blk := range root.leaves(nil) {
		if _, ok := b.terms[blk]; !ok {
			return nil // part of the tree is not shown
		}
	}
	// The whole pass has a budget: past it, the rest waits for the next
	// change rather than holding up the mirror (GHOSTTY-RATIO-001).
	ctx, cancel := context.WithTimeout(ctx, ratioBudget)
	defer cancel()
	sizes, err := b.settle(ctx, root)
	if err != nil || sizes == nil {
		return budgetSpent(ctx, err)
	}
	// One depth at a time: the splits of one depth lie in separate
	// subtrees, so their dividers move independently, from one reading,
	// and the sizes settle once per depth rather than once per divider.
	for level := []*Node{root}; len(level) > 0; {
		var next []*Node
		moved := false
		for _, n := range level {
			if n.Split == nil {
				continue
			}
			next = append(next, n.Split.Before, n.Split.After)
			ok, err := b.moveDivider(ctx, n.Split, sizes)
			if err != nil {
				return budgetSpent(ctx, err)
			}
			moved = moved || ok
		}
		if moved {
			if sizes, err = b.settle(ctx, root); err != nil || sizes == nil {
				return budgetSpent(ctx, err)
			}
		}
		level = next
	}
	return nil
}

// moveDivider moves s's divider toward s.Ratio, judged from sizes, when it
// is more than a cell off. It reports whether it asked Ghostty to move it.
func (b *Bridge) moveDivider(ctx context.Context, s *Split, sizes map[string]Size) (bool, error) {
	horiz := s.Direction != "vertical"
	eb, ea := extent(s.Before, horiz, sizes), extent(s.After, horiz, sizes)
	delta := int(math.Round(s.Ratio*float64(eb+ea))) - eb
	if delta >= -1 && delta <= 1 {
		return false, nil
	}
	leaf := reach(s.Before, horiz)
	if leaf == "" {
		leaf = reach(s.After, horiz)
	}
	if leaf == "" {
		return false, nil
	}
	cell, dir := sizes[leaf].CellW, Right
	if !horiz {
		cell, dir = sizes[leaf].CellH, Down
	}
	if cell <= 0 {
		return false, nil
	}
	amount := delta
	if delta < 0 {
		amount = -delta
		dir = map[Direction]Direction{Right: Left, Down: Up}[dir]
	}
	if err := b.G.ResizeSplit(ctx, b.terms[leaf], dir, amount*cell); err != nil {
		return false, fmt.Errorf("resizing a split: %w", err)
	}
	return true, nil
}

// budgetSpent turns the ratio pass running out of its budget into a quiet
// stop; other errors pass through.
func budgetSpent(ctx context.Context, err error) error {
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return nil
	}
	return err
}

// ratioBudget bounds one ratio pass (GHOSTTY-RATIO-001).
var ratioBudget = 3 * time.Second

// settle reads the sizes of a tree's blocks until two readings agree, as
// attaches report a new size shortly after their surface changes. It
// returns nil sizes when they do not settle.
func (b *Bridge) settle(ctx context.Context, root *Node) (map[string]Size, error) {
	var last map[string]Size
	for try := 0; try < settleTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(settleWait):
			}
		}
		now := map[string]Size{}
		ready := true
		for _, blk := range root.leaves(nil) {
			sz, err := b.Size(ctx, blk)
			if err != nil {
				// Best effort: a block can close while the view is
				// mirrored; its ratios wait for the next change.
				return nil, nil
			}
			if sz.Cols <= 0 || sz.Rows <= 0 {
				ready = false
			}
			now[blk] = sz
		}
		if ready && maps.Equal(now, last) {
			return now, nil
		}
		last = now
	}
	return nil, nil
}

// How often and how long apart settle reads sizes.
var settleTries, settleWait = 20, 100 * time.Millisecond

// extent is a subtree's size in cells across (horiz) or down.
func extent(n *Node, horiz bool, sizes map[string]Size) int {
	if n.Split == nil {
		if horiz {
			return sizes[n.BlockID].Cols
		}
		return sizes[n.BlockID].Rows
	}
	eb, ea := extent(n.Split.Before, horiz, sizes), extent(n.Split.After, horiz, sizes)
	if (n.Split.Direction != "vertical") == horiz {
		return eb + ea
	}
	return max(eb, ea)
}

// reach returns a leaf of n whose path up to n crosses no split of the
// given orientation, so that resize_split on it moves the divider just
// above n; "" when there is none.
func reach(n *Node, horiz bool) string {
	if n.Split == nil {
		return n.BlockID
	}
	if (n.Split.Direction != "vertical") == horiz {
		return ""
	}
	if l := reach(n.Split.Before, horiz); l != "" {
		return l
	}
	return reach(n.Split.After, horiz)
}
