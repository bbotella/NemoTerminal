// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package draw

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/tui/layout"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// fake is a pane whose rows the test sets.
type fake struct {
	rows  [][]vt.Cell
	dirty map[int]bool
	cur   vt.Cursor
}

func newFake(w, h int, lines ...string) *fake {
	f := &fake{dirty: map[int]bool{}}
	for y := 0; y < h; y++ {
		row := make([]vt.Cell, w)
		for x := range row {
			row[x] = uv.EmptyCell
		}
		f.rows = append(f.rows, row)
	}
	for y, s := range lines {
		f.set(0, y, s, uv.Style{})
	}
	return f
}

func (f *fake) set(x, y int, s string, st uv.Style) {
	for len(s) > 0 && x < len(f.rows[y]) {
		g, w := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		s = s[len(g):]
		f.rows[y][x] = vt.Cell{Content: g, Width: w, Style: st}
		for i := 1; i < w && x+i < len(f.rows[y]); i++ {
			f.rows[y][x+i] = vt.Cell{}
		}
		x += w
	}
	f.dirty[y] = true
}

func (f *fake) View(all bool, fn func(int, []vt.Cell)) vt.Cursor {
	for y, row := range f.rows {
		if all || f.dirty[y] {
			fn(y, row)
		}
	}
	f.dirty = map[int]bool{}
	return f.cur
}

// screen is an outer terminal: the drawer's output goes into a VT engine,
// which the test reads back. out counts the bytes of each frame.
type screen struct {
	term vt.Terminal
	out  bytes.Buffer
}

func (s *screen) Write(p []byte) (int, error) {
	s.out.Write(p)
	return s.term.Write(p)
}

func setup(t *testing.T, w, h int) (*Drawer, *screen) {
	t.Helper()
	sc := &screen{term: vt.New(vt.Options{Cols: w, Rows: h, Engine: "cvt"})}
	t.Cleanup(func() { sc.term.Close() })
	d := New(sc, w, h, Options{Env: []string{"TERM=xterm-256color"}, Profile: colorprofile.TrueColor})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	return d, sc
}

func (s *screen) lines() []string {
	var out []string
	vt.ViewOf(s.term).View(true, func(y int, row []vt.Cell) {
		var b strings.Builder
		for _, c := range row {
			if c.Width > 0 {
				b.WriteString(c.Content)
			}
		}
		out = append(out, b.String())
	})
	return out
}

func (s *screen) cell(x, y int) vt.Cell {
	var c vt.Cell
	vt.ViewOf(s.term).View(true, func(yy int, row []vt.Cell) {
		if yy == y {
			c = row[x]
		}
	})
	return c
}

func twoPanes() *clientcore.View {
	n := &clientcore.Node{Split: &clientcore.Split{Direction: "horizontal", Ratio: 0.5, Before: &clientcore.Node{BlockID: "a"}, After: &clientcore.Node{BlockID: "b"}}}
	return &clientcore.View{ActiveWindowID: "w", Windows: []clientcore.ViewWindow{{WindowID: "w", Focused: "b", Layers: []clientcore.ViewLayer{{Kind: "tiled", Layout: n}}}}}
}

// covers: TUI-RENDER-001 TUI-LAYOUT-001 TUI-LAYOUT-002 TUI-LAYOUT-004
func TestFrame(t *testing.T) {
	d, sc := setup(t, 41, 8)
	l := layout.Compute(twoPanes(), layout.Options{Width: 41, Height: 8})
	a, b := newFake(20, 6, "left", "two"), newFake(20, 6, "right")
	b.cur = vt.Cursor{X: 5, Y: 0, Visible: true, Shape: vt.CursorBar}
	s := &Scene{Layout: l, Panes: map[string]Source{"a": a, "b": b}, Focused: "b",
		Tabs:        []Tab{{Label: "main", Active: true}, {Label: "logs", Bell: true}},
		StatusLeft:  []Segment{{Text: "[work]"}},
		StatusRight: []Segment{{Text: "12:00"}}}
	if err := d.Frame(s); err != nil {
		t.Fatal(err)
	}
	got := sc.lines()
	for _, c := range []struct {
		y    int
		want string
	}{{0, " main  logs! "}, {1, "left                │right"}, {2, "two                 │"}, {7, "[work]"}} {
		if !strings.HasPrefix(got[c.y], c.want) {
			t.Errorf("row %d = %q, want it to start %q", c.y, got[c.y], c.want)
		}
	}
	if !strings.HasSuffix(strings.TrimRight(got[7], " "), "12:00") {
		t.Errorf("status bar %q", got[7])
	}
	// The divider beside the focused pane is marked.
	if c := sc.cell(20, 3); c.Content != "│" || c.Style.Fg != d.o.Theme.FocusBorder.Fg {
		t.Errorf("divider cell %+v", c)
	}
	// The focused pane's cursor, with its shape.
	cur := vt.ViewOf(sc.term).View(false, func(int, []vt.Cell) {})
	if !cur.Visible || cur.X != 21+5 || cur.Y != 1 || cur.Shape != vt.CursorBar {
		t.Errorf("outer cursor %+v", cur)
	}

	// Nothing changed: nothing is sent.
	sc.out.Reset()
	d.Frame(s)
	if sc.out.Len() != 0 {
		t.Errorf("an unchanged frame sent %q", sc.out.String())
	}

	// One cell changed: little is sent, and it shows.
	a.set(0, 1, "TWO", uv.Style{Fg: ansi.Red})
	sc.out.Reset()
	d.Frame(s)
	if n := sc.out.Len(); n == 0 || n > 40 {
		t.Errorf("a three-cell change sent %d bytes: %q", n, sc.out.String())
	}
	if c := sc.cell(0, 2); c.Content != "T" || c.Style.Fg != ansi.Red {
		t.Errorf("changed cell %+v", c)
	}
}

// covers: TUI-RENDER-002
func TestSyncMarkers(t *testing.T) {
	d, sc := setup(t, 30, 6)
	d.SetSync(true)
	l := layout.Compute(twoPanes(), layout.Options{Width: 30, Height: 6})
	a := newFake(14, 4, "x")
	sc.out.Reset()
	d.Frame(&Scene{Layout: l, Panes: map[string]Source{"a": a}})
	out := sc.out.String()
	if !strings.HasPrefix(out, ansi.SetModeSynchronizedOutput) || !strings.HasSuffix(out, ansi.ResetModeSynchronizedOutput) {
		t.Errorf("frame not wrapped: %q", out)
	}
}

// covers: TUI-LAYOUT-003
func TestFloatingFrame(t *testing.T) {
	v := twoPanes()
	v.Windows[0].Focused = "f"
	v.Windows[0].Layers = append(v.Windows[0].Layers, clientcore.ViewLayer{LayerID: "layer:1", Kind: "floating", Bounds: []float64{0.25, 0.25, 0.5, 0.5}, Layout: &clientcore.Node{BlockID: "f"}})
	d, sc := setup(t, 40, 18)
	l := layout.Compute(v, layout.Options{Width: 40, Height: 18, NoTabBar: true, NoStatusBar: true})
	under := newFake(19, 18)
	for y := 0; y < 18; y++ {
		under.set(0, y, strings.Repeat("#", 19), uv.Style{})
	}
	d.Frame(&Scene{Layout: l, Panes: map[string]Source{"a": under, "b": newFake(20, 18), "f": newFake(18, 7, "float")}, Focused: "f", LayerLabels: map[string]string{"layer:1": "notes"}})
	got := sc.lines()
	fr := l.Frames[0].Rect
	if top := got[fr.Y]; !strings.HasPrefix(top[fr.X:], "╭─ notes ─") {
		t.Errorf("frame top %q", top)
	}
	if !strings.HasPrefix(got[fr.Y+1][fr.X:], "│float") {
		t.Errorf("layer contents %q", got[fr.Y+1])
	}
	// Inside the layer, what is below does not show through.
	if row := []rune(got[fr.Y+2]); strings.Contains(string(row[fr.X+1:fr.X+fr.W-1]), "#") {
		t.Errorf("tiled pane shows through the layer: %q", got[fr.Y+2])
	}
}

// covers: TUI-RENDER-001
func TestWideCut(t *testing.T) {
	v := &clientcore.View{ActiveWindowID: "w", Windows: []clientcore.ViewWindow{{WindowID: "w", Layers: []clientcore.ViewLayer{{Kind: "tiled", Layout: &clientcore.Node{BlockID: "a"}}}}}}
	d, sc := setup(t, 21, 5)
	l := layout.Compute(v, layout.Options{Width: 21, Height: 5, NoTabBar: true, NoStatusBar: true})
	// The pane's engine is wider than its rectangle (a resize in flight):
	// a wide character across the edge is not drawn half.
	p := newFake(30, 5, strings.Repeat("a", 20)+"世")
	d.Frame(&Scene{Layout: l, Panes: map[string]Source{"a": p}})
	if c := sc.cell(20, 0); c.Content == "世" {
		t.Errorf("cut wide character drawn: %+v", c)
	}
	if got := sc.lines()[0]; !strings.HasPrefix(got, strings.Repeat("a", 20)) {
		t.Errorf("row %q", got)
	}
}

// covers: TUI-RENDER-003
func TestTooSmallMessage(t *testing.T) {
	d, sc := setup(t, 30, 4)
	d.Frame(&Scene{Layout: layout.Compute(twoPanes(), layout.Options{Width: 30, Height: 4})})
	if got := strings.Join(sc.lines(), "\n"); !strings.Contains(got, "make the terminal larger") {
		t.Errorf("screen %q", got)
	}
}

// covers: TUI-LAYOUT-005
func TestSidebar(t *testing.T) {
	d, sc := setup(t, 110, 8)
	l := layout.Compute(twoPanes(), layout.Options{Width: 110, Height: 8, Sidebar: true})
	d.Frame(&Scene{Layout: l, Panes: map[string]Source{}, SidebarFocus: true, Sidebar: []SidebarItem{
		{Text: "work", Current: true}, {Text: "editor", Indent: 1, Current: true, Mark: "!"}, {Text: "play", Selected: true},
	}})
	got := sc.lines()
	if !strings.HasPrefix(got[1], " work") || !strings.HasPrefix(got[2], "   editor") || !strings.HasPrefix(got[3], " play") {
		t.Errorf("sidebar rows %q", got[1:4])
	}
	if got[2][len("   editor"):][0] == '!' || !strings.Contains(got[2][:24], "!") {
		t.Errorf("mark not at the right edge: %q", got[2])
	}
	if c := sc.cell(23, 1); c.Content != "│" {
		t.Errorf("sidebar edge %+v", c)
	}
	if c := sc.cell(1, 3); c.Style.Bg != d.o.Theme.SidebarSelected.Bg {
		t.Errorf("selected row style %+v", c.Style)
	}
}

// covers: TUI-RENDER-002
func TestPacer(t *testing.T) {
	var p Pacer
	t0 := time.Unix(100, 0)
	if ok, _ := p.Request(t0); !ok {
		t.Fatal("first frame held back")
	}
	p.Drew(t0)
	if ok, wait := p.Request(t0.Add(5 * time.Millisecond)); ok || wait != 11*time.Millisecond {
		t.Errorf("frame 5ms after the last: %v %v", ok, wait)
	}
	if ok, _ := p.Request(t0.Add(16 * time.Millisecond)); !ok {
		t.Error("frame due after the interval held back")
	}
}

// Labels come from programs and plugins: nothing in them reaches the
// outer terminal as a control.
//
// covers: TUI-RENDER-001 TUI-LAYOUT-001
func TestLabelsCleaned(t *testing.T) {
	d, sc := setup(t, 110, 8)
	l := layout.Compute(twoPanes(), layout.Options{Width: 110, Height: 8, Sidebar: true})
	a := newFake(40, 6, "keep me")
	a.rows[1][0] = vt.Cell{Content: "\x9b", Width: 1}
	sc.out.Reset()
	d.Frame(&Scene{Layout: l, Panes: map[string]Source{"a": a},
		Tabs:        []Tab{{Label: "x\x9b2Jy", Active: true}, {Label: "t\x07\x1b[31mz"}},
		StatusLeft:  []Segment{{Text: "a\x9d0;pwn\x9cb"}},
		StatusRight: []Segment{{Text: "\xffend"}},
		Sidebar:     []SidebarItem{{Text: "s\x1b]52;c;eA==\x07", Mark: "\x9b"}},
	})
	out := sc.out.Bytes()
	for _, b := range []byte{0x9b, 0x9c, 0x9d, 0x07, 0xff} {
		if bytes.IndexByte(out, b) >= 0 {
			t.Errorf("byte %#x reached the outer terminal", b)
		}
	}
	if bytes.Contains(out, []byte("\x1b[31m")) || bytes.Contains(out, []byte("\x1b]52")) {
		t.Errorf("a label's escape sequence reached the outer terminal: %q", out)
	}
	got := strings.Join(sc.lines(), "\n")
	for _, want := range []string{"x\uFFFD2Jy", "t[31mz", "a\uFFFD0;pwn\uFFFDb", "\uFFFDend", "keep me"} {
		if !strings.Contains(got, want) {
			t.Errorf("screen lacks %q:\n%s", want, got)
		}
	}
}
