// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package draw composes the terminal UI's frames and sends them to the
// outer terminal (TUI-RENDER-001, -002). Each frame is composed whole into
// a scratch buffer, then copied into ultraviolet's render buffer, which
// marks only the cells that differ; its renderer sends just those, in the
// colours the outer terminal supports.
package draw

import (
	"io"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/tui/layout"
	"github.com/bbotella/NemoTerminal/internal/vt"
)

// Source is a pane's screen: a *pane.Pane.
type Source interface {
	View(all bool, f func(y int, row []vt.Cell)) vt.Cursor
}

// Tab is one window in the tab bar.
type Tab struct {
	Label    string
	Active   bool
	Activity bool // output since it was last shown
	Bell     bool
	Zoomed   bool
}

// Segment is a piece of the status bar or the sidebar.
type Segment struct {
	Text  string
	Style uv.Style
}

// SidebarItem is one line of the sidebar.
type SidebarItem struct {
	Text     string
	Indent   int  // 0 for a session, 1 for its windows
	Current  bool // the session or window shown
	Selected bool // where the sidebar's keys are
	Mark     string
}

// Overlay draws over everything else, as the finder does.
type Overlay interface {
	Draw(buf *uv.Buffer, screen layout.Rect)
}

// Scene is everything one frame shows.
type Scene struct {
	Layout layout.Layout
	// Panes by block ID; a pane with no source is drawn blank.
	Panes map[string]Source
	// Focused is the block whose cursor is shown.
	Focused string
	// LayerLabels by layer ID, for floating layer frames.
	LayerLabels  map[string]string
	Tabs         []Tab
	StatusLeft   []Segment
	StatusRight  []Segment
	Sidebar      []SidebarItem
	SidebarFocus bool
	// Message replaces everything when the layout is too small, and shows
	// in the middle of an empty window otherwise.
	Message  string
	Overlays []Overlay
}

// Options configure a Drawer.
type Options struct {
	// Env is the environment, for TERM and the colour profile.
	Env []string
	// Sync wraps each frame in synchronized-output markers (mode 2026);
	// set it once the outer terminal says it supports them.
	Sync  bool
	Theme Theme
	// Profile is the colours the outer terminal shows; Unknown (zero)
	// detects it from the output and Env.
	Profile colorprofile.Profile
}

// Drawer owns the outer terminal's screen.
type Drawer struct {
	r       *uv.TerminalRenderer
	buf     *uv.RenderBuffer
	scratch *uv.Buffer
	o       Options
	w, h    int
	panes   map[string]*grid
	started bool
	cursor  cursorState
	tabEnds []int // where each tab of the last frame ends, for TabAt
}

// TabAt returns the index of the tab drawn at column x of the tab bar in
// the last frame, or -1.
func (d *Drawer) TabAt(x int) int {
	start := 0
	for i, end := range d.tabEnds {
		if x >= start && x < end {
			return i
		}
		start = end
	}
	return -1
}

type cursorState struct {
	shown bool
	shape vt.CursorShape
	blink bool
	set   bool // a shape was sent
}

// grid is the last known screen of a pane, kept between frames so only
// the rows that changed are read from it.
type grid struct {
	src     Source
	rows    [][]vt.Cell
	cursor  vt.Cursor
	touched bool // seen this frame
}

// New makes a Drawer writing to out, of size w×h.
func New(out io.Writer, w, h int, o Options) *Drawer {
	if o.Theme == (Theme{}) {
		o.Theme = DefaultTheme()
	}
	d := &Drawer{r: uv.NewTerminalRenderer(out, o.Env), o: o, panes: map[string]*grid{}}
	d.r.SetFullscreen(true)
	if o.Profile != colorprofile.Unknown {
		d.r.SetColorProfile(o.Profile)
	}
	d.Resize(w, h)
	return d
}

// SetSync turns synchronized-output markers on or off.
func (d *Drawer) SetSync(v bool) { d.o.Sync = v }

// Start takes over the screen: the alternate screen, the cursor hidden.
func (d *Drawer) Start() error {
	d.started = true
	d.r.EnterAltScreen()
	d.r.WriteString(ansi.HideCursor)
	d.cursor = cursorState{}
	return d.r.Flush()
}

// Stop gives the screen back as it was, with the default cursor.
func (d *Drawer) Stop() error {
	if !d.started {
		return nil
	}
	d.started = false
	d.r.WriteString(ansi.ResetHyperlink() + ansi.ResetStyle + ansi.SetCursorStyle(0) + ansi.ShowCursor)
	d.r.ExitAltScreen()
	return d.r.Flush()
}

// Resize tells the drawer the outer terminal's new size; the next frame
// is drawn whole.
func (d *Drawer) Resize(w, h int) {
	d.w, d.h = max(w, 0), max(h, 0)
	d.r.Resize(d.w, d.h)
	d.buf = uv.NewRenderBuffer(d.w, d.h)
	d.scratch = uv.NewBuffer(d.w, d.h)
	d.r.Erase()
}

// SetTheme changes how the UI's parts look; the next frame is drawn whole.
func (d *Drawer) SetTheme(t Theme) {
	d.o.Theme = t
	d.Redraw()
}

// Redraw draws the next frame whole, as after the screen was disturbed.
func (d *Drawer) Redraw() {
	d.buf = uv.NewRenderBuffer(d.w, d.h)
	d.r.Erase()
}

// Frame composes s and sends what changed.
func (d *Drawer) Frame(s *Scene) error {
	d.compose(s)
	for y := 0; y < d.h; y++ {
		for x := 0; x < d.w; x++ {
			d.buf.SetCell(x, y, d.scratch.CellAt(x, y))
		}
	}
	if d.o.Sync {
		d.r.WriteString(ansi.SetModeSynchronizedOutput)
	}
	d.r.Render(d.buf)
	d.placeCursor(s)
	if d.o.Sync {
		d.r.WriteString(ansi.ResetModeSynchronizedOutput)
	}
	return d.r.Flush()
}

// placeCursor shows the focused pane's cursor, with its shape, or hides it.
func (d *Drawer) placeCursor(s *Scene) {
	show := false
	var cur vt.Cursor
	if g, ok := d.panes[s.Focused]; ok && len(s.Overlays) == 0 {
		if p, ok := s.Layout.Pane(s.Focused); ok && g.cursor.Visible {
			cur = g.cursor
			x, y := p.Rect.X+cur.X, p.Rect.Y+cur.Y
			if p.Visible.Contains(x, y) && cur.X < p.Rect.W && cur.Y < p.Rect.H {
				show = true
				d.r.MoveTo(x, y)
			}
		}
	}
	if show && (!d.cursor.set || cur.Shape != d.cursor.shape || cur.Blink != d.cursor.blink) {
		d.r.WriteString(ansi.SetCursorStyle(cursorCode(cur.Shape, cur.Blink)))
		d.cursor.shape, d.cursor.blink, d.cursor.set = cur.Shape, cur.Blink, true
	}
	if show != d.cursor.shown {
		if show {
			d.r.WriteString(ansi.ShowCursor)
		} else {
			d.r.WriteString(ansi.HideCursor)
		}
		d.cursor.shown = show
	}
}

// cursorCode is the DECSCUSR parameter for a shape.
func cursorCode(s vt.CursorShape, blink bool) int {
	n := 2 // steady block
	switch s {
	case vt.CursorUnderline:
		n = 4
	case vt.CursorBar:
		n = 6
	}
	if blink {
		n--
	}
	return n
}

// compose draws s into the scratch buffer, whole.
func (d *Drawer) compose(s *Scene) {
	t := &d.o.Theme
	blank := uv.EmptyCell
	d.scratch.Fill(&blank)
	l := &s.Layout
	if l.TooSmall {
		for _, g := range d.panes {
			g.touched = false
		}
		d.dropUnseen()
		msg := s.Message
		if msg == "" {
			msg = "make the terminal larger"
		}
		text(d.scratch, 0, d.h/2, d.w, msg, t.Message)
		return
	}
	for _, g := range d.panes {
		g.touched = false
	}
	d.tabBar(s)
	d.statusBar(s)
	d.sidebar(s)
	// The tiled layer, then each floating layer in its frame, back to
	// front.
	for layer := 0; layer <= len(l.Frames); layer++ {
		if layer > 0 {
			d.frame(s, l.Frames[layer-1])
		}
		for _, p := range l.Panes {
			if p.Layer == layer {
				d.pane(s, p)
			}
		}
		d.dividers(s, layer)
	}
	if len(l.Panes) == 0 && s.Message != "" {
		text(d.scratch, l.Window.X+max(0, (l.Window.W-textWidth(s.Message))/2), l.Window.Y+l.Window.H/2, l.Window.W, s.Message, t.Message)
	}
	d.dropUnseen()
	for _, o := range s.Overlays {
		o.Draw(d.scratch, layout.Rect{X: 0, Y: 0, W: d.w, H: d.h})
	}
}

func (d *Drawer) dropUnseen() {
	for id, g := range d.panes {
		if !g.touched {
			delete(d.panes, id)
		}
	}
}

// pane draws one pane's grid in its visible rectangle.
func (d *Drawer) pane(s *Scene, p layout.Pane) {
	src := s.Panes[p.BlockID]
	if src == nil {
		return
	}
	g := d.panes[p.BlockID]
	all := false
	if g == nil || g.src != src {
		g = &grid{src: src}
		d.panes[p.BlockID] = g
		all = true
	}
	if g.touched {
		return // shown twice (cannot happen in a valid view)
	}
	g.touched = true
	g.cursor = src.View(all, func(y int, row []vt.Cell) {
		for len(g.rows) <= y {
			g.rows = append(g.rows, nil)
		}
		g.rows[y] = append(g.rows[y][:0], row...)
	})
	vis := p.Visible
	for y := vis.Y; y < vis.Y+vis.H; y++ {
		gy := y - p.Rect.Y
		var row []vt.Cell
		if gy < len(g.rows) {
			row = g.rows[gy]
		}
		for x := vis.X; x < vis.X+vis.W; x++ {
			gx := x - p.Rect.X
			if gx >= len(row) {
				continue // blank, from the fill
			}
			c := row[gx]
			if c.Width == 0 {
				continue // covered by the wide character before it
			}
			if !cleanCell(c.Content) {
				c.Content = "\uFFFD"
			}
			if x+c.Width > vis.X+vis.W {
				c = uv.EmptyCell // a wide character cut by the edge
				c.Style = row[gx].Style
			}
			d.scratch.SetCell(x, y, &c)
		}
	}
}

// dividers draws the lines between the panes of one layer, joined where
// they meet, those around the focused pane marked.
func (d *Drawer) dividers(s *Scene, layer int) {
	l := &s.Layout
	clip := l.Window
	marks := map[[2]int]bool{}
	for _, dv := range l.Dividers {
		if dv.Layer != layer {
			continue
		}
		for i := 0; i < dv.Len; i++ {
			if dv.Vertical {
				marks[[2]int{dv.X, dv.Y + i}] = true
			} else {
				marks[[2]int{dv.X + i, dv.Y}] = true
			}
		}
	}
	if len(marks) == 0 {
		return
	}
	var focus layout.Rect
	if p, ok := l.Pane(s.Focused); ok && p.Layer == layer {
		focus = p.Rect
	}
	t := &d.o.Theme
	for at := range marks {
		x, y := at[0], at[1]
		if !clip.Contains(x, y) {
			continue
		}
		up, down := marks[[2]int{x, y - 1}], marks[[2]int{x, y + 1}]
		left, right := marks[[2]int{x - 1, y}], marks[[2]int{x + 1, y}]
		st := t.Border
		if !focus.Empty() && onRing(focus, x, y) {
			st = t.FocusBorder
		}
		d.scratch.SetCell(x, y, &uv.Cell{Content: junction(t.Borders.or(), up, down, left, right), Width: 1, Style: st})
	}
}

// onRing reports whether (x, y) is on the one-cell ring around r.
func onRing(r layout.Rect, x, y int) bool {
	out := layout.Rect{X: r.X - 1, Y: r.Y - 1, W: r.W + 2, H: r.H + 2}
	return out.Contains(x, y) && !r.Contains(x, y)
}

// junction picks the box-drawing character for a divider cell from which
// neighbours are dividers too.
func junction(b Borders, up, down, left, right bool) string {
	v, h := up || down, left || right
	switch {
	case up && down && left && right:
		return b.Cross
	case up && down && right:
		return b.TeeRight
	case up && down && left:
		return b.TeeLeft
	case left && right && down:
		return b.TeeDown
	case left && right && up:
		return b.TeeUp
	case v && !h:
		return b.V
	case h && !v:
		return b.H
	}
	return b.V
}

// frame draws a floating layer's border and label.
func (d *Drawer) frame(s *Scene, f layout.Frame) {
	t := &d.o.Theme
	st := t.Border
	if f.Focused {
		st = t.FocusBorder
	}
	r, clip := f.Rect, f.Visible
	set := func(x, y int, ch string) {
		if clip.Contains(x, y) {
			d.scratch.SetCell(x, y, &uv.Cell{Content: ch, Width: 1, Style: st})
		}
	}
	b := t.Borders.or()
	x1, y1 := r.X+r.W-1, r.Y+r.H-1
	for x := r.X + 1; x < x1; x++ {
		set(x, r.Y, b.H)
		set(x, y1, b.H)
	}
	for y := r.Y + 1; y < y1; y++ {
		set(r.X, y, b.V)
		set(x1, y, b.V)
	}
	set(r.X, r.Y, b.TopLeft)
	set(x1, r.Y, b.TopRight)
	set(r.X, y1, b.BottomLeft)
	set(x1, y1, b.BottomRight)
	if label := s.LayerLabels[f.LayerID]; label != "" && r.W > 6 {
		w := min(r.W-4, clip.X+clip.W-(r.X+2))
		if w > 2 && r.Y >= clip.Y {
			text(d.scratch, r.X+2, r.Y, w, " "+label+" ", st)
		}
	}
	// The layer's own area starts blank over whatever is below.
	inner := layout.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}.Intersect(clip)
	blank := uv.EmptyCell
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		for x := inner.X; x < inner.X+inner.W; x++ {
			d.scratch.SetCell(x, y, &blank)
		}
	}
}

// tabBar draws the windows as tabs.
func (d *Drawer) tabBar(s *Scene) {
	r := s.Layout.TabBar
	d.tabEnds = d.tabEnds[:0]
	if r.Empty() {
		return
	}
	t := &d.o.Theme
	fill(d.scratch, r, t.TabBar)
	x := r.X
	for i, tb := range s.Tabs {
		label := tb.Label
		if label == "" {
			label = itoa(i + 1)
		}
		if tb.Zoomed {
			label += " (zoomed)"
		}
		st := t.Tab
		switch {
		case tb.Active:
			st = t.TabActive
		case tb.Bell:
			st = t.TabBell
		case tb.Activity:
			st = t.TabActivity
		}
		mark := ""
		if tb.Bell && !tb.Active {
			mark = "!"
		} else if tb.Activity && !tb.Active {
			mark = "•"
		}
		x += text(d.scratch, x, r.Y, r.X+r.W-x, " "+label+mark+" ", st)
		d.tabEnds = append(d.tabEnds, x)
		if x >= r.X+r.W {
			break
		}
	}
}

// statusBar draws the left segments from the left and the right ones
// against the right edge; the left ones win when they meet.
func (d *Drawer) statusBar(s *Scene) {
	r := s.Layout.Status
	if r.Empty() {
		return
	}
	t := &d.o.Theme
	fill(d.scratch, r, t.Status)
	rw := 0
	for _, sg := range s.StatusRight {
		rw += textWidth(sg.Text)
	}
	x := r.X + max(0, r.W-rw)
	for _, sg := range s.StatusRight {
		x += text(d.scratch, x, r.Y, r.X+r.W-x, sg.Text, merge(t.Status, sg.Style))
	}
	x = r.X
	for _, sg := range s.StatusLeft {
		x += text(d.scratch, x, r.Y, r.X+r.W-x, sg.Text, merge(t.Status, sg.Style))
	}
}

// sidebar draws the session list with its edge line.
func (d *Drawer) sidebar(s *Scene) {
	r := s.Layout.Sidebar
	if r.Empty() {
		return
	}
	t := &d.o.Theme
	edge := r.X + r.W - 1
	inner := layout.Rect{X: r.X, Y: r.Y, W: r.W - 1, H: r.H}
	if r.X > 0 { // on the right: the edge is its first column
		edge, inner.X = r.X, r.X+1
	}
	fill(d.scratch, inner, t.Sidebar)
	est := t.Border
	if s.SidebarFocus {
		est = t.FocusBorder
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		d.scratch.SetCell(edge, y, &uv.Cell{Content: "│", Width: 1, Style: est})
	}
	for i, it := range s.Sidebar {
		if i >= inner.H {
			break
		}
		st := t.Sidebar
		if it.Current {
			st = t.SidebarCurrent
		}
		if it.Selected && s.SidebarFocus {
			st = t.SidebarSelected
			fill(d.scratch, layout.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		line := " " + spaces(it.Indent*2) + it.Text
		w := text(d.scratch, inner.X, inner.Y+i, inner.W, line, st)
		if it.Mark != "" && w < inner.W-1 {
			mw := textWidth(it.Mark)
			text(d.scratch, inner.X+inner.W-mw-1, inner.Y+i, mw, it.Mark, merge(st, t.Mark))
		}
	}
}

// text writes s at (x, y), styled, in at most w columns, and returns the
// columns it used; with a nil buf it only measures. It is where every string the UI draws is cleaned:
// labels and titles come from programs and plugins, so bytes that are not
// UTF-8 become U+FFFD and control characters (C0, DEL, C1) are dropped,
// and nothing in them can reach the outer terminal as a control.
func text(buf *uv.Buffer, x, y, w int, s string, st uv.Style) int {
	used := 0
	for len(s) > 0 && used < w {
		if r, n := utf8.DecodeRuneInString(s); r == utf8.RuneError && n <= 1 {
			s = s[max(n, 1):]
			if used+1 > w {
				break
			}
			if buf != nil {
				buf.SetCell(x+used, y, &uv.Cell{Content: "\uFFFD", Width: 1, Style: st})
			}
			used++
			continue
		} else if unicode.IsControl(r) {
			s = s[n:]
			continue
		}
		g, gw := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		s = s[len(g):]
		if gw == 0 || !utf8.ValidString(g) {
			continue
		}
		if used+gw > w {
			break
		}
		if buf != nil {
			buf.SetCell(x+used, y, &uv.Cell{Content: g, Width: gw, Style: st})
		}
		used += gw
	}
	return used
}

// cleanCell reports whether a pane cell's text is safe to send as it is:
// valid UTF-8 with no control character. The engines decode the program's
// output, so this holds but for engine bugs; checking costs little.
func cleanCell(s string) bool {
	for i := 0; i < len(s); i++ {
		if b := s[i]; b < 0x20 || b == 0x7f {
			return false
		} else if b >= 0x80 {
			if !utf8.ValidString(s) {
				return false
			}
			for _, r := range s {
				if unicode.IsControl(r) {
					return false
				}
			}
			return true
		}
	}
	return true
}

// textWidth is the columns text would use for s.
func textWidth(s string) int { return text(nil, 0, 0, 1<<30, s, uv.Style{}) }

func fill(buf *uv.Buffer, r layout.Rect, st uv.Style) {
	c := uv.Cell{Content: " ", Width: 1, Style: st}
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			buf.SetCell(x, y, &c)
		}
	}
}

// merge lays o over base: o's colours and attributes where it sets them.
func merge(base, o uv.Style) uv.Style {
	if o.Fg != nil {
		base.Fg = o.Fg
	}
	if o.Bg != nil {
		base.Bg = o.Bg
	}
	base.Attrs |= o.Attrs
	if o.Underline != 0 {
		base.Underline = o.Underline
	}
	return base
}

func spaces(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}
