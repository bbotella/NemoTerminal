// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"slices"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// Creator and flavor names of terminal blocks. They are protocol identifiers
// that clients send and match on, so they keep the reference names
// (constitution §4.3).
const (
	TerminalCreator     = "com.superlogical.terminal"
	TerminalShellFlavor = "com.superlogical.terminal.shell"
)

// Session is one session (spec 006 model). All fields are guarded by
// Server.mu.
type Session struct {
	ID      string
	Label   string
	Windows []*Window
	// Detached holds blocks that belong to the session but to no window,
	// in creation order (TREE-DETACHED-001).
	Detached []*Block
	Active   string // active window ID
	Revision int64
	clients  map[*conn]bool
	created  time.Time
	// layout is shared with the server, including its bounded visit order.
	layout *layoutState
}

// paneVisit remembers where a block was when it was visited.
type paneVisit struct {
	session, window, block string
}

const maxPaneVisits = 64

// noteActive updates the return order shared across sessions. A visit
// follows a block through an active swap, but a background swap leaves its
// last visit untouched. Called with s.mu held (TREE-M-CLOSE-001).
func (s *Server) noteActive(sess *Session) {
	w := sess.activeWindow()
	if w == nil || w.Focused == "" {
		return
	}
	v := paneVisit{sess.ID, w.ID, w.Focused}
	h := s.layout.visits
	if len(h) > 0 && h[0] == v {
		return
	}
	h = slices.DeleteFunc(h, func(old paneVisit) bool { return old.block == v.block })
	if len(h) < maxPaneVisits {
		h = append(h, paneVisit{})
	}
	copy(h[1:], h)
	h[0] = v
	s.layout.visits = h
}

// nextActive returns the window of the newest visit that still has
// a window in this session. With none, use the vacated position.
func (s *Server) nextActive(sess *Session, idx int) string {
	for _, v := range s.layout.visits {
		if v.session == sess.ID && findWindow(sess, v.window) != nil {
			return v.window
		}
	}
	if len(sess.Windows) == 0 {
		return ""
	}
	return sess.Windows[min(max(idx, 0), len(sess.Windows)-1)].ID
}

// Window is one window (a tab): a tiled layer, which stays when it is
// empty, and floating layers over it (TREE-LAYER-001).
type Window struct {
	ID       string
	Label    string
	LayerID  string // the tiled layer's
	Root     *Node  // the tiled layout
	Floating []*Layer
	Focused  string // block ID
	// Zoomed is the tiled layer's zoomed block and FloatZoomed a zoomed
	// floating block, "" when there is none; the two are kept apart
	// (TREE-LAYER-006, fixZoom).
	Zoomed      string
	FloatZoomed string
	sess        *Session
	// layers holds the layers that had focus, newest first (the tiled
	// one by its LayerID), and last each one's block that had it last,
	// for focus that leaves a hidden layer (TREE-LAYER-004).
	layers []string
	last   map[string]string
	seen   string
}

// Layer is a floating layer: its own layout, drawn within Bounds over the
// tiled layer (TREE-LAYER-001). A window's floating layers are kept back
// to front.
type Layer struct {
	ID        string
	Bounds    rect
	Minimized bool
	Root      *Node
}

// find returns the leaf of block id in any layer of w.
func (w *Window) find(id string) *Node {
	if n := w.Root.find(id); n != nil {
		return n
	}
	for _, l := range w.Floating {
		if n := l.Root.find(id); n != nil {
			return n
		}
	}
	return nil
}

// findSplit returns split id's node in any layer of w.
func (w *Window) findSplit(id string) *Node {
	if n := w.Root.findSplit(id); n != nil {
		return n
	}
	for _, l := range w.Floating {
		if n := l.Root.findSplit(id); n != nil {
			return n
		}
	}
	return nil
}

// rootOf returns the layout, tiled or floating, that holds block id.
func (w *Window) rootOf(id string) *Node {
	if l := w.layerOf(id); l != nil {
		return l.Root
	}
	return w.Root
}

// layerOf returns the floating layer that holds block id, or nil when the
// block is tiled or not in w.
func (w *Window) layerOf(id string) *Layer {
	for _, l := range w.Floating {
		if l.Root.find(id) != nil {
			return l
		}
	}
	return nil
}

// layer returns w's floating layer id.
func (w *Window) layer(id string) *Layer {
	for _, l := range w.Floating {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// empty reports whether w has no block in any layer.
func (w *Window) empty() bool { return w.Root == nil && len(w.Floating) == 0 }

// shown reports whether block id is in w and not in a minimized layer.
func (w *Window) shown(id string) bool {
	if w.Root.find(id) != nil {
		return true
	}
	l := w.layerOf(id)
	return l != nil && !l.Minimized
}

// shownBlocks lists the blocks of w that are not in minimized layers, in
// layout order.
func (w *Window) shownBlocks() []*Block {
	out := w.Root.leaves(nil)
	for _, l := range w.Floating {
		if !l.Minimized {
			out = l.Root.leaves(out)
		}
	}
	return out
}

// rememberLayer records a selection without visiting that pane. A layer
// can have a preferred pane even when its window is in the background.
func (w *Window) rememberLayer() {
	if w.Focused != w.seen {
		w.seen = w.Focused
		if lid := w.layerIDOf(w.Focused); lid != "" {
			w.layers = slices.DeleteFunc(w.layers, func(id string) bool { return id == lid })
			w.layers = append([]string{lid}, w.layers...)
			if w.last == nil {
				w.last = map[string]string{}
			}
			w.last[lid] = w.Focused
			if len(w.layers) > 64 {
				for _, gone := range w.layers[64:] {
					delete(w.last, gone)
				}
				w.layers = w.layers[:64]
			}
		}
	}
}

// recentVisits is shared by pane and tab return. A pane brings its visit
// with it when moved. Callers consider only panes still in this window.
// Neither this order nor the per-client reverse history is persisted.
func (w *Window) recentVisits() []paneVisit {
	if w.sess == nil || w.sess.layout == nil {
		return nil
	}
	return w.sess.layout.visits
}

// refocus moves focus off a block that closed: to the newest focused block
// left, whose layer is shown again if it was minimized, else to beside, the
// fallback in pane order (paneBeside for a pane, besideLayer for a layer),
// else as refocusShown does (TREE-LAYER-004, observed).
func (w *Window) refocus(beside *Block) {
	for _, visit := range w.recentVisits() {
		id := visit.block
		if id != w.Focused && w.find(id) != nil {
			w.Focused = id
			if l := w.layerOf(id); l != nil {
				l.Minimized = false
			}
			return
		}
	}
	w.refocusBeside(beside)
}

func (w *Window) refocusBeside(beside *Block) {
	if beside != nil && beside.ID != w.Focused && w.find(beside.ID) != nil {
		w.Focused = beside.ID
		w.showFocused()
		return
	}
	w.refocusShown()
}

// refocusShown moves focus off a block whose layer was minimized or closed,
// or that moved away with nothing shown beside it: to the shown layer that
// had focus most recently, on the block that had focus there last, else on
// its first block; else to the first tiled block, else the first block of
// the front-most shown layer. When nothing is shown, the newest focused
// block left, else the first block of the front-most layer, gets focus and
// its layer is shown again; an empty window focuses none (TREE-LAYER-004,
// observed).
func (w *Window) refocusShown() { w.refocusShownNear(nil) }

// refocusShownNear is refocusShown for a block whose layer was minimized:
// with no tiled block to go to, the shown block beside it in pane order
// (taken while its layer was hidden) comes before the front-most layer's
// first block (observed).
func (w *Window) refocusShownNear(beside *Block) {
	for _, lid := range w.layers {
		var root *Node
		if lid == w.LayerID {
			root = w.Root
		} else if l := w.layer(lid); l != nil && !l.Minimized {
			root = l.Root
		}
		bs := root.leaves(nil)
		if len(bs) == 0 || w.layerIDOf(w.Focused) == lid && w.find(w.Focused) != nil {
			continue
		}
		w.Focused = bs[0].ID
		if id := w.last[lid]; id != "" && root.find(id) != nil {
			w.Focused = id
		}
		return
	}
	// A tiled zoom shows only its block, else the tiled block that had
	// focus last, which a restart keeps (observed).
	if w.Root.find(w.Zoomed) != nil {
		w.Focused = w.Zoomed
		return
	}
	if id := w.last[w.LayerID]; id != "" && w.Root.find(id) != nil {
		w.Focused = id
		return
	}
	if bs := w.Root.leaves(nil); len(bs) > 0 {
		w.Focused = bs[0].ID
		return
	}
	if beside != nil && w.shown(beside.ID) {
		w.Focused = beside.ID
		return
	}
	for i := len(w.Floating) - 1; i >= 0; i-- {
		if l := w.Floating[i]; !l.Minimized {
			w.Focused = l.Root.leaves(nil)[0].ID
			return
		}
	}
	// Focus that so shows a hidden layer again does not make the block
	// that layer's remembered one (observed).
	w.Focused = ""
	for _, visit := range w.recentVisits() {
		id := visit.block
		if l := w.layerOf(id); l != nil {
			w.Focused, l.Minimized, w.seen = id, false, id
			return
		}
	}
	if n := len(w.Floating); n > 0 {
		l := w.Floating[n-1]
		w.Focused, l.Minimized = l.Root.leaves(nil)[0].ID, false
		w.seen = w.Focused
	}
}

// layerIDOf is the ID of the layer that holds block id, or "".
func (w *Window) layerIDOf(id string) string {
	if w.Root.find(id) != nil {
		return w.LayerID
	}
	if l := w.layerOf(id); l != nil {
		return l.ID
	}
	return ""
}

// showFocused shows the minimized layer that holds w's focused block: the
// focused block is always visible (TREE-LAYER-004).
func (w *Window) showFocused() {
	if l := w.layerOf(w.Focused); l != nil && l.Minimized {
		l.Minimized = false
	}
}

// besideLayer supplies the fallback after removing a floating layer at i.
// Tiled panes or a previously selected visible layer use refocusShown.
// Otherwise prefer the pane just before this layer, else the next. If all
// remaining layers are hidden, choose the most recent layer, falling back
// to the first pane in layout order when none has a selection.
func (w *Window) besideLayer(i int) *Block {
	if w.Root != nil || len(w.Floating) == 0 {
		return nil
	}
	// A visited layer can outlive the pane that brought focus to it.
	// In that case prefer its first pane over an adjacent unvisited layer.
	for _, id := range w.layers {
		if l := w.layer(id); l != nil && !l.Minimized {
			return nil
		}
	}
	for j := i - 1; j >= 0; j-- {
		if l := w.Floating[j]; !l.Minimized {
			bs := l.Root.leaves(nil)
			return bs[len(bs)-1]
		}
	}
	for _, l := range w.Floating[i:] {
		if !l.Minimized {
			return l.Root.leaves(nil)[0]
		}
	}
	for _, id := range w.layers {
		if l := w.layer(id); l != nil {
			if n := l.Root.find(w.last[id]); n != nil {
				return n.Block
			}
			return l.Root.leaves(nil)[0]
		}
	}
	return w.Floating[0].Root.leaves(nil)[0]
}

// paneBeside returns the shown block nearest before id in pane order (the
// tiled layer, then the floating layers from the back), else the nearest
// after it, repeating the choice with hidden panes if necessary (observed).
func (w *Window) paneBeside(id string) *Block {
	return w.neighbor(id, true)
}

// Moving a pane away uses the full tiled order, even during a tiled zoom.
func (w *Window) neighbor(id string, respectZoom bool) *Block {
	bs := w.Root.leaves(nil)
	// Under a tiled zoom, the zoomed block is the only tiled one shown to a
	// floating block (observed).
	if z := w.Root.find(w.Zoomed); respectZoom && z != nil && w.Root.find(id) == nil {
		bs = []*Block{z.Block}
	}
	for _, l := range w.Floating {
		bs = l.Root.leaves(bs)
	}
	i := slices.IndexFunc(bs, func(b *Block) bool { return b.ID == id })
	if i < 0 {
		return nil
	}
	for j := i - 1; j >= 0; j-- {
		if w.shown(bs[j].ID) {
			return bs[j]
		}
	}
	for j := i + 1; j < len(bs); j++ {
		if w.shown(bs[j].ID) {
			return bs[j]
		}
	}
	// With no visible alternative the nearest pane is shown again.
	if i > 0 {
		return bs[i-1]
	}
	if i+1 < len(bs) {
		return bs[i+1]
	}
	return nil
}

// Node is a layout node: either a leaf holding Block, or a split.
type Node struct {
	Block *Block

	SplitID   string
	Direction string // "horizontal" (side by side) or "vertical" (stacked)
	Ratio     float64
	Before    *Node
	After     *Node

	parent *Node
}

// Block is one pane. Phase 0 only has terminal blocks.
type Block struct {
	external *externalBlock
	audio    *audioBlock
	remote   *remoteBlock
	ID       string
	Label    string
	Creator  string
	Flavor   string
	win      *Window
	term     *termBlock
	fs       *fsBlock         // an fs block has no terminal (fs.go)
	tun      *tunnelBlock     // a tunnel can display a traffic monitor (tunnel.go)
	ob       *onboardingBlock // nor an onboarding block (onboarding.go)
	// lastOwner is the ID of the client that owned it most recently
	// (FWD-INFO-001).
	lastOwner string
	created   time.Time
	owner     *conn // the client that owns it (TREE-OWNER-001, TREE-OWNER-005)
	// queue are the clients waiting to own it, the next one last
	// (TREE-OWNER-005).
	queue []*conn
	// desired are the sizes clients asked for, the latest first
	// (TERM-RESIZE-005). Guarded by the server's mu.
	desired []desiredSize
	// lostFrom is the lost client that owned it, while nobody else has
	// changed its ownership (SRV-CLIENT-005).
	lostFrom *conn
	// lostWait are lost owners whose block another client took
	// meanwhile; each joins the head of the line when it is taken back
	// (TREE-OWNER-007).
	lostWait []*conn
	// ephemeral blocks are left out of snapshots (TREE-DETACHED-003).
	// Only the creating request can set it; a label cannot.
	ephemeral bool
}

func newWindow(sess *Session, label string, root *Node) *Window {
	w := &Window{ID: proto.NewID("window"), LayerID: proto.NewID("layer"), Root: root, sess: sess}
	w.Label = label
	if w.Label == "" {
		w.Label = defaultWindowLabel(w.ID)
	}
	return w
}

// defaultWindowLabel implements TREE-LABEL-001: "Window " + the last 8 hex
// characters of the window's UUID.
func defaultWindowLabel(id string) string {
	if len(id) < 8 {
		return "Window"
	}
	return "Window " + id[len(id)-8:]
}

// leaves returns the blocks of a layout in order (before before after).
func (n *Node) leaves(out []*Block) []*Block {
	if n == nil {
		return out
	}
	if n.Block != nil {
		return append(out, n.Block)
	}
	out = n.Before.leaves(out)
	return n.After.leaves(out)
}

// find returns the leaf node holding block id.
func (n *Node) find(id string) *Node {
	if n == nil {
		return nil
	}
	if n.Block != nil {
		if n.Block.ID == id {
			return n
		}
		return nil
	}
	if f := n.Before.find(id); f != nil {
		return f
	}
	return n.After.find(id)
}

// findSplit returns the split node with id.
func (n *Node) findSplit(id string) *Node {
	if n == nil || n.Block != nil {
		return nil
	}
	if n.SplitID == id {
		return n
	}
	if f := n.Before.findSplit(id); f != nil {
		return f
	}
	return n.After.findSplit(id)
}

// blocks returns every block of the window in layout order: the tiled
// layout, then each floating layer from back to front.
func (w *Window) blocks() []*Block {
	out := w.Root.leaves(nil)
	for _, l := range w.Floating {
		out = l.Root.leaves(out)
	}
	return out
}

// rect is [x, y, w, h] in fractions of the layer.
type rect [4]float64

// LayoutNode is the wire form of a layout node.
type LayoutNode struct {
	Rect    rect       `json:"rect"`
	BlockID string     `json:"block_id,omitempty"`
	Split   *SplitNode `json:"split,omitempty"`
}

// SplitNode is the wire form of a split.
type SplitNode struct {
	SplitID   string     `json:"split_id"`
	Direction string     `json:"direction"`
	Ratio     float64    `json:"ratio"`
	Before    LayoutNode `json:"before"`
	After     LayoutNode `json:"after"`
}

// layoutJSON renders a node with its rect (TREE-RECT-001).
func layoutJSON(n *Node, r rect) LayoutNode {
	if n.Block != nil {
		return LayoutNode{Rect: r, BlockID: n.Block.ID}
	}
	var before, after rect
	if n.Direction == "horizontal" {
		bw := r[2] * n.Ratio
		before = rect{r[0], r[1], bw, r[3]}
		after = rect{r[0] + bw, r[1], r[2] * (1 - n.Ratio), r[3]}
	} else {
		bh := r[3] * n.Ratio
		before = rect{r[0], r[1], r[2], bh}
		after = rect{r[0], r[1] + bh, r[2], r[3] * (1 - n.Ratio)}
	}
	return LayoutNode{Rect: r, Split: &SplitNode{
		SplitID:   n.SplitID,
		Direction: n.Direction,
		Ratio:     n.Ratio,
		Before:    layoutJSON(n.Before, before),
		After:     layoutJSON(n.After, after),
	}}
}

// BlockInfo is the block object of a view (TREE-M-VIEW-001); placement fields
// are added by list_blocks and describe_block (TREE-M-BLOCKS-001).
type BlockInfo struct {
	BlockID     string `json:"block_id"`
	Label       string `json:"label"`
	CreatorName string `json:"creator_name"`
	Flavor      string `json:"flavor"`
	HostID      string `json:"host_id"`
	Placement   string `json:"placement,omitempty"`
	WindowID    string `json:"window_id,omitempty"`
	LayerID     string `json:"layer_id,omitempty"`
	Host        string `json:"host,omitempty"`
	blockUI
	Owner string `json:"owner,omitempty"` // the owning client (TREE-OWNER-003)
}

func (s *Server) blockJSON(b *Block, c *conn) BlockInfo {
	i := BlockInfo{BlockID: b.ID, Label: b.Label, CreatorName: b.Creator, Flavor: b.Flavor, HostID: s.hostID}
	if c != nil && c.revision > 31 {
		i.blockUI = flavorUI(b.Creator, b.Flavor)
		if b.external != nil {
			i.blockUI = b.external.flavor.blockUI
		}
		if b.hasTerminalUI() && b.term.ui != nil && len(i.UI) == 0 {
			i.UI = []string{"terminal"}
		}
	}
	if b.remote != nil {
		i.Host = b.remote.group.key.host
		i.HostID = b.remote.group.hostID
		if c != nil && c.revision > 31 {
			i.blockUI = b.remote.ui
		}
	}
	if b.owner != nil {
		i.Owner = b.owner.id
	}
	return i
}

func (s *Server) placedBlockJSON(b *Block, c *conn) BlockInfo {
	i := s.blockJSON(b, c)
	if b.win == nil {
		i.Placement = "detached" // TREE-DETACHED-001
		return i
	}
	i.Placement = "placed"
	i.WindowID = b.win.ID
	if c != nil && c.revision > 31 {
		i.LayerID = b.win.layerIDOf(b.ID)
	}
	return i
}

// allBlocks lists the session's blocks: window by window, then the detached
// ones.
func (sess *Session) allBlocks() []*Block {
	var out []*Block
	for _, w := range sess.Windows {
		out = append(out, w.blocks()...)
	}
	return append(out, sess.Detached...)
}

// View is the wire form of a session view.
type View struct {
	Revision       int64        `json:"revision"`
	SessionID      string       `json:"session_id"`
	Label          string       `json:"label"`
	ActiveWindowID string       `json:"active_window_id,omitempty"` // left out when the session has no window (TREE-EMPTY-001)
	Windows        []WindowView `json:"windows,omitempty"`
}

// WindowView is one window of a View.
type WindowView struct {
	WindowID           string      `json:"window_id"`
	Label              string      `json:"label"`
	FocusedBlockID     string      `json:"focused_block_id"`
	ZoomedBlockID      string      `json:"zoomed_block_id,omitempty"`
	TiledZoomedBlockID string      `json:"tiled_zoomed_block_id,omitempty"`
	Layers             []LayerView `json:"layers"`
}

// LayerView is one layer of a window.
type LayerView struct {
	LayerID string      `json:"layer_id"`
	Kind    string      `json:"kind"`
	Bounds  rect        `json:"bounds"`
	State   string      `json:"state,omitempty"`
	Layout  *LayoutNode `json:"layout"` // null for an empty tiled layer
	Blocks  []BlockInfo `json:"blocks"`
}

// viewJSON renders a session's view (TREE-M-VIEW-001).
func (s *Server) viewJSON(sess *Session, c *conn) View {
	v := View{Revision: sess.Revision, SessionID: sess.ID, Label: sess.Label, ActiveWindowID: sess.Active, Windows: []WindowView{}}
	for _, w := range sess.Windows {
		layer := func(id, kind string, bounds rect, root *Node) LayerView {
			blocks := []BlockInfo{}
			for _, b := range root.leaves(nil) {
				blocks = append(blocks, s.blockJSON(b, c))
			}
			lv := LayerView{LayerID: id, Kind: kind, Bounds: bounds, Blocks: blocks}
			if root != nil {
				l := layoutJSON(root, bounds)
				lv.Layout = &l
			}
			return lv
		}
		// zoomed_block_id is the zoom of the focused block's layer,
		// tiled_zoomed_block_id the tiled layer's (TREE-LAYER-006).
		wv := WindowView{WindowID: w.ID, Label: w.Label, FocusedBlockID: w.Focused, ZoomedBlockID: w.FloatZoomed,
			TiledZoomedBlockID: w.Zoomed, Layers: []LayerView{layer(w.LayerID, "tiled", rect{0, 0, 1, 1}, w.Root)}}
		if w.Root.find(w.Focused) != nil {
			wv.ZoomedBlockID = w.Zoomed
		}
		for _, l := range w.Floating {
			lv := layer(l.ID, "floating", l.Bounds, l.Root)
			if l.Minimized {
				lv.State = "minimized"
			}
			wv.Layers = append(wv.Layers, lv)
		}
		v.Windows = append(v.Windows, wv)
	}
	return v
}

// end ends what runs in a block that is going away: its program, or its
// tunnel.
func (b *Block) end() {
	b.audio.stop(true)
	if b.external != nil {
		b.external.end()
	}
	if b.remote != nil {
		b.remote.end()
		return
	}
	if b.term != nil {
		b.term.srv.agent.terminalGone(b.ID)
	}
	b.term.kill()
	if b.tun != nil {
		b.tun.close()
	}
}

// zoomOf reports whether id is a zoomed block of w.
func (w *Window) zoomOf(id string) bool {
	return id != "" && (w.Zoomed == id || w.FloatZoomed == id)
}

// unzoom ends id's zoom, if it has one.
func (w *Window) unzoom(id string) {
	if w.Zoomed == id {
		w.Zoomed = ""
	}
	if w.FloatZoomed == id {
		w.FloatZoomed = ""
	}
}

// endZoomsFor ends w's zooms for focus that a block brought in from another
// window: a block that came into a floating layer ends only the floating
// zoom, the tiled one lasting as it does for any floating focus
// (TREE-LAYER-006, observed).
func (w *Window) endZoomsFor(id string) {
	w.FloatZoomed = ""
	if w.Root.find(id) != nil {
		w.Zoomed = ""
	}
}

// fixZoom keeps the zooms in step with the layout and the focus, as observed
// (TREE-LAYER-006): the tiled zoom is a block of the tiled layer and lasts
// while focus is on it or on a floating block; the floating zoom is a block
// of a floating layer and lasts while it has focus. A block that moves
// between the tiled and a floating layer so loses its zoom. It reports
// whether anything changed.
func (w *Window) fixZoom() bool {
	changed := false
	if w.Zoomed != "" && (w.Root.find(w.Zoomed) == nil || w.Focused != w.Zoomed && w.Root.find(w.Focused) != nil) {
		w.Zoomed = ""
		changed = true
	}
	if w.FloatZoomed != "" && (w.FloatZoomed != w.Focused || w.Root.find(w.FloatZoomed) != nil || w.find(w.FloatZoomed) == nil) {
		w.FloatZoomed = ""
		changed = true
	}
	return changed
}
