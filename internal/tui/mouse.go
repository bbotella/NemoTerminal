// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/tui/layout"
)

// What a held button is doing.
type dragKind int

const (
	dragNone    dragKind = iota
	dragProgram          // reports go to the program in a pane
	dragDivider          // resizing a split
	dragLayer            // moving a floating layer by its title
	dragSelect           // selecting text in a pane (scroll mode)
)

type drag struct {
	kind   dragKind
	pane   string         // dragProgram: the pane
	div    layout.Divider // dragDivider
	last   float64        // dragDivider: the ratio last asked for
	layer  string         // dragLayer
	bounds []float64      // dragLayer: the layer's bounds when taken
	dx, dy int            // dragLayer: where the title was taken, from its corner
	lx, ly int            // dragLayer: the corner last asked for
	// dragSelect: the kind of selection, where the button went down and
	// where it is now (pane cells), and whether it moved.
	selKind string
	ax, ay  int
	hx, hy  int
	moved   bool
}

// doubleClick is how close in time two clicks on one cell must be to be a
// double click.
const doubleClick = 400 * time.Millisecond

type sideTarget struct{ session, window string }

// mouse acts on a mouse report (TUI-MOUSE-001, -002).
func (u *UI) mouse(m keyenc.Mouse) {
	if !u.cfg.Settings.Mouse {
		u.drag = drag{}
		return
	}
	// A fresh press ends a stale drag if a release was lost while the
	// terminal switched its reporting mode.
	if !m.Release && !m.Motion && !m.Wheel() {
		u.drag = drag{}
	}
	switch u.drag.kind {
	case dragProgram:
		u.toProgram(u.drag.pane, m, true)
		if m.Release {
			u.drag = drag{}
		}
		return
	case dragDivider:
		if m.Release {
			u.drag = drag{}
			return
		}
		p := m.X
		if !u.drag.div.Vertical {
			p = m.Y
		}
		if r := u.drag.div.Ratio(p); r != u.drag.last {
			u.drag.last = r
			d, sid := u.drag.div, u.o.SessionID
			u.request(func(ctx context.Context, e Env) error {
				return e.Call(ctx, "session.resize_pane", map[string]any{"session_id": sid, "direction": d.Direction,
					"before_block_id": d.Before, "after_block_id": d.After, "ratio": r}, nil)
			})
		}
		return
	case dragLayer:
		if m.Release {
			u.drag = drag{}
			return
		}
		u.moveLayer(m.X-u.drag.dx, m.Y-u.drag.dy)
		return
	case dragSelect:
		u.selectDrag(m)
		return
	}
	if m.Release || m.Motion {
		return
	}
	if p, ok := u.lay.At(m.X, m.Y); ok && !u.dividerAbove(m.X, m.Y, p.Layer) && !u.frameAbove(m.X, m.Y, p.Layer) {
		u.paneClick(p, m)
		return
	}
	if m.Button != 0 {
		return
	}
	click := u.clickCount(m)
	switch {
	case u.lay.TabBar.Contains(m.X, m.Y):
		u.tabClick(u.drawer.TabAt(m.X), click)
	case u.lay.Sidebar.Contains(m.X, m.Y):
		u.sidebarClick(m.Y - u.lay.Sidebar.Y)
	default:
		for i := len(u.lay.Dividers) - 1; i >= 0; i-- {
			if d := u.lay.Dividers[i]; d.On(m.X, m.Y) {
				u.drag = drag{kind: dragDivider, div: d, last: -1}
				return
			}
		}
		for i := len(u.lay.Frames) - 1; i >= 0; i-- {
			if f := u.lay.Frames[i]; f.Visible.Contains(m.X, m.Y) && m.Y == f.Rect.Y {
				u.takeLayer(f, m)
				return
			}
		}
	}
}

// paneClick: a report over a pane goes to its program when the program
// asked for reports, unless Shift is held; else it is the UI's.
func (u *UI) paneClick(p layout.Pane, m keyenc.Mouse) {
	pn := u.panes[p.BlockID]
	if pn == nil {
		return
	}
	mo := pn.Modes()
	if mo.Mouse != 0 && !m.Shift {
		if !m.Wheel() {
			u.pendingSel = drag{}
			u.leaveScroll()
		}
		u.focus(p.BlockID)
		u.toProgram(p.BlockID, m, false)
		if !m.Wheel() && mo.Mouse != 9 {
			u.drag = drag{kind: dragProgram, pane: p.BlockID}
		}
		return
	}
	if m.Wheel() {
		// A full-screen program that did not ask for the mouse reads the
		// wheel as arrow keys; on the main screen it scrolls the history.
		if !mo.AltScreen && (m.Button == 64 || m.Button == 65) {
			u.focus(p.BlockID)
			u.wheel(p.BlockID, m.Button == 64)
			return
		}
		if mo.AltScreen && (m.Button == 64 || m.Button == 65) {
			key := map[bool]string{true: "\x1b[A", false: "\x1b[B"}[m.Button == 64]
			if mo.CursorKeys {
				key = map[bool]string{true: "\x1bOA", false: "\x1bOB"}[m.Button == 64]
			}
			pn.Input([]byte(key + key + key))
		}
		return
	}
	if m.Button == 0 {
		clicks := u.clickCount(m)
		u.focus(p.BlockID)
		kind := map[int]string{1: "char", 2: "word"}[clicks]
		if kind == "" {
			kind = "line"
		}
		u.drag = drag{kind: dragSelect, pane: p.BlockID, selKind: kind,
			ax: m.X - p.Rect.X, ay: m.Y - p.Rect.Y, hx: m.X - p.Rect.X, hy: m.Y - p.Rect.Y}
		if clicks > 1 {
			// A double or triple click selects at once.
			u.drag.moved = true
			u.applySelection()
		}
	}
}

// wheel scrolls pane id's history three rows, entering scroll mode on the
// way up and leaving it at the bottom.
func (u *UI) wheel(id string, up bool) {
	if s := u.scroll; s != nil && s.pane == id {
		if s.eng == nil {
			return
		}
		if !up && s.atBottom() {
			u.leaveScroll()
			return
		}
		n := u.cfg.Settings.WheelLines
		if up {
			n = -n
		}
		s.scrollBy(n)
		u.dirty()
		return
	}
	if !up || id != u.focused() {
		return
	}
	u.enterScroll(func() {
		if s := u.scroll; s != nil {
			s.scrollBy(-u.cfg.Settings.WheelLines)
		}
	})
}

// selectDrag follows the button held down in a pane: moving it selects
// (entering scroll mode), releasing it copies what was selected.
func (u *UI) selectDrag(m keyenc.Mouse) {
	d := &u.drag
	r, ok := u.lay.Pane(d.pane)
	if !ok {
		u.drag = drag{}
		return
	}
	d.hx = min(max(m.X-r.Rect.X, 0), r.Rect.W-1)
	d.hy = m.Y - r.Rect.Y
	if m.Motion && (d.hx != d.ax || d.hy != d.ay) {
		d.moved = true
	}
	if d.moved {
		u.applySelection()
	}
	if !m.Release {
		return
	}
	moved, last := d.moved, *d
	u.drag = drag{}
	if !moved {
		// A plain click in scroll mode drops the selection and puts the
		// cursor there.
		if s := u.scroll; s != nil && s.eng != nil {
			s.sel = nil
			s.moveCursor(pos{s.top + d.hy, d.hx})
		}
		return
	}
	if s := u.scroll; s != nil && s.eng != nil {
		u.copySelection(true)
	} else if s != nil {
		// The history is still coming: select and copy once it is in.
		u.pendingSel = last
		s.copyOnLoad = true
	}
}

// applySelection makes the selection the drag describes, entering scroll
// mode first when the pane is live.
func (u *UI) applySelection() {
	if s := u.scroll; s != nil {
		if s.eng != nil {
			u.setSelection(u.drag)
		}
		return // the history comes; the selection follows once it is in
	}
	if u.drag.pane != u.focused() {
		return
	}
	u.enterScroll(func() {
		// Once loaded the view is at the bottom: the screen the drag
		// started on. The drag may have ended meanwhile.
		d := u.drag
		if d.kind != dragSelect {
			d = u.pendingSel
		}
		u.setSelection(d)
	})
}

// setSelection makes d's selection in scroll mode.
func (u *UI) setSelection(d drag) {
	s := u.scroll
	if s == nil || s.eng == nil || d.kind != dragSelect {
		return
	}
	// Dragging past the top or bottom edge scrolls.
	if d.hy < 0 {
		s.scrollBy(-1)
	} else if d.hy >= s.rows {
		s.scrollBy(1)
	}
	hy := min(max(d.hy, 0), s.rows-1)
	if s.sel == nil || s.sel.kind != d.selKind {
		s.sel = &selection{kind: d.selKind, anchor: pos{s.top + d.ay, d.ax}}
	}
	s.sel.head = pos{s.top + hy, d.hx}
	s.cur = s.sel.head
	s.dirty = true
	u.dirty()
}

// toProgram passes m to the program in pane id, placed in the pane, as
// the mode it asked for allows. held: a button taken in the pane is held,
// so the report may fall outside it.
func (u *UI) toProgram(id string, m keyenc.Mouse, held bool) {
	pn := u.panes[id]
	r, ok := u.lay.Pane(id)
	if pn == nil || !ok {
		return
	}
	mo := pn.Modes()
	switch {
	case mo.Mouse == 0:
		return
	case mo.Mouse == 9 && (m.Release || m.Motion || m.Wheel()):
		return // X10: presses only
	case m.Motion && mo.Mouse == 1000:
		return
	case m.Motion && mo.Mouse == 1002 && m.Button == 3:
		return
	}
	if !held && !r.Rect.Contains(m.X, m.Y) {
		return
	}
	m.X = min(max(m.X-r.Rect.X, 0), r.Rect.W-1)
	m.Y = min(max(m.Y-r.Rect.Y, 0), r.Rect.H-1)
	if mo.Mouse == 9 {
		m.Shift, m.Alt, m.Ctrl = false, false, false
	}
	if b := keyenc.EncodeMouse(m, mo.MouseSGR); b != nil {
		pn.Input(b)
	}
}

// dividerAbove reports whether a divider of a layer above layer is at
// (x, y); frameAbove whether the frame of a floating layer above it
// covers (x, y).
func (u *UI) dividerAbove(x, y, layer int) bool {
	for _, d := range u.lay.Dividers {
		if d.Layer > layer && d.On(x, y) {
			return true
		}
	}
	return false
}

func (u *UI) frameAbove(x, y, layer int) bool {
	for _, f := range u.lay.Frames {
		if f.Layer > layer && f.Visible.Contains(x, y) {
			return true
		}
	}
	return false
}

// clickCount counts clicks on one cell in quick succession: 1, 2, ….
func (u *UI) clickCount(m keyenc.Mouse) int {
	now := time.Now()
	if m.X == u.lastClick.x && m.Y == u.lastClick.y && now.Sub(u.lastClick.at) < doubleClick {
		u.lastClick.n++
	} else {
		u.lastClick.n = 1
	}
	u.lastClick.x, u.lastClick.y, u.lastClick.at = m.X, m.Y, now
	return u.lastClick.n
}

func (u *UI) tabClick(i, clicks int) {
	v := u.st.View
	if v == nil || i < 0 || i >= len(v.Windows) {
		return
	}
	w, sid := v.Windows[i].WindowID, u.o.SessionID
	if w != v.ActiveWindowID {
		u.call(func(ctx context.Context, e Env) error {
			return e.Call(ctx, "session.focus_window", map[string]any{"session_id": sid, "window_id": w}, nil)
		})
	}
	if clicks == 2 {
		if a, ok := Find(u.acts, "ui.rename_tab"); ok {
			u.runAction(a, nil)
		}
	}
}

func (u *UI) sidebarClick(row int) {
	if row < 0 || row >= len(u.sideTargets) {
		return
	}
	t := u.sideTargets[row]
	v := u.st.View
	switch {
	case v == nil:
	case t.session != v.SessionID:
		u.switchSession(t.session)
	case t.window != "" && t.window != v.ActiveWindowID:
		sid, w := u.o.SessionID, t.window
		u.call(func(ctx context.Context, e Env) error {
			return e.Call(ctx, "session.focus_window", map[string]any{"session_id": sid, "window_id": w}, nil)
		})
	}
}

func (u *UI) focus(id string) {
	if id == u.focused() {
		return
	}
	sid := u.o.SessionID
	u.call(func(ctx context.Context, e Env) error {
		return e.Call(ctx, "session.focus_block", map[string]any{"session_id": sid, "block_id": id}, nil)
	})
}

// takeLayer starts moving a floating layer, focusing it.
func (u *UI) takeLayer(f layout.Frame, m keyenc.Mouse) {
	v := u.st.View
	if v == nil {
		return
	}
	w, _ := v.Window(v.ActiveWindowID)
	for _, l := range w.Layers {
		if l.LayerID == f.LayerID && len(l.Bounds) == 4 {
			u.drag = drag{kind: dragLayer, layer: l.LayerID, bounds: append([]float64(nil), l.Bounds...),
				dx: m.X - f.Rect.X, dy: m.Y - f.Rect.Y, lx: f.Rect.X, ly: f.Rect.Y}
			if id := l.Layout.FirstLeaf(); id != "" {
				u.focus(id)
			}
			return
		}
	}
}

// moveLayer moves the layer being dragged so that its corner is at (x, y),
// kept inside the window.
func (u *UI) moveLayer(x, y int) {
	win := u.lay.Window
	if win.W <= 0 || win.H <= 0 || (x == u.drag.lx && y == u.drag.ly) {
		return
	}
	u.drag.lx, u.drag.ly = x, y
	b := u.drag.bounds
	fx := min(max(float64(x-win.X)/float64(win.W), 0), 1-b[2])
	fy := min(max(float64(y-win.Y)/float64(win.H), 0), 1-b[3])
	bounds := []float64{fx, fy, b[2], b[3]}
	sid, id := u.o.SessionID, u.drag.layer
	u.request(func(ctx context.Context, e Env) error {
		return e.Call(ctx, "session.resize_layer", map[string]any{"session_id": sid, "layer_id": id, "bounds": bounds}, nil)
	})
}

// call runs f off the loop.
func (u *UI) call(f func(context.Context, Env) error) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if err := f(ctx, u.env()); err != nil {
			u.post(noticeMsg(err.Error()))
		}
	}()
}

// request runs a drag's f off the loop, after the requests before it; one that
// has not started yet is dropped for the newer, so a drag sends only as
// fast as the server answers.
func (u *UI) request(f func(context.Context, Env) error) {
	select {
	case <-u.requests:
	default:
	}
	u.requests <- f
}

func (u *UI) runRequests() {
	for f := range u.requests {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		if err := f(ctx, u.env()); err != nil {
			u.post(noticeMsg(err.Error()))
		}
		cancel()
	}
}
