// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package ghostty

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

func splitR(dir string, ratio float64, before, after string) string {
	return fmt.Sprintf(`{"split":{"direction":%q,"ratio":%g,"before":%s,"after":%s}}`, dir, ratio, before, after)
}

// ghosttyModel lays out a session tree the way Ghostty shows it: every split
// starts even, and resize_split moves the divider of the surface's nearest
// split of that orientation (as seen in the live check).
type ghosttyModel struct {
	root         *Node
	ratio        map[*Node]float64
	parent       map[*Node]*Node
	leafOf       map[string]*Node
	cols, rows   int
	cellW, cellH int
	resizes      int
	termToBlock  func(string) string
}

func newModel(root *Node, cols, rows int) *ghosttyModel {
	m := &ghosttyModel{root: root, ratio: map[*Node]float64{}, parent: map[*Node]*Node{}, leafOf: map[string]*Node{},
		cols: cols, rows: rows, cellW: 8, cellH: 16}
	var walk func(n, p *Node)
	walk = func(n, p *Node) {
		m.parent[n] = p
		if n.Split == nil {
			m.leafOf[n.BlockID] = n
			return
		}
		m.ratio[n] = 0.5
		walk(n.Split.Before, n)
		walk(n.Split.After, n)
	}
	walk(root, nil)
	return m
}

// sizes lays the tree out in cells, flooring each side.
func (m *ghosttyModel) sizes() map[string]Size {
	out := map[string]Size{}
	var lay func(n *Node, w, h int)
	lay = func(n *Node, w, h int) {
		if n.Split == nil {
			out[n.BlockID] = Size{Cols: w, Rows: h, CellW: m.cellW, CellH: m.cellH}
			return
		}
		if n.Split.Direction == "vertical" {
			bh := int(math.Floor(m.ratio[n] * float64(h)))
			lay(n.Split.Before, w, bh)
			lay(n.Split.After, w, h-bh)
			return
		}
		bw := int(math.Floor(m.ratio[n] * float64(w)))
		lay(n.Split.Before, bw, h)
		lay(n.Split.After, w-bw, h)
	}
	lay(m.root, m.cols, m.rows)
	return out
}

func (m *ghosttyModel) resize(term string, dir Direction, amount int) {
	m.resizes++
	horiz := dir == Left || dir == Right
	sign := 1.0
	if dir == Left || dir == Up {
		sign = -1
	}
	for n := m.parent[m.leafOf[m.termToBlock(term)]]; n != nil; n = m.parent[n] {
		if (n.Split.Direction != "vertical") != horiz {
			continue
		}
		// The split's extent in pixels: its share of the window along the axis.
		ext := float64(m.cols * m.cellW)
		if !horiz {
			ext = float64(m.rows * m.cellH)
		}
		for c, p := n, m.parent[n]; p != nil; c, p = p, m.parent[p] {
			if (p.Split.Direction != "vertical") == horiz {
				if p.Split.Before == c {
					ext *= m.ratio[p]
				} else {
					ext *= 1 - m.ratio[p]
				}
			}
		}
		m.ratio[n] = math.Min(0.95, math.Max(0.05, m.ratio[n]+sign*float64(amount)/ext))
		return
	}
}

// covers: GHOSTTY-RATIO-001
func TestRatiosMirrored(t *testing.T) {
	view := oneWindow(splitR("horizontal", 0.3, leaf("a"), splitR("vertical", 0.7, leaf("b"), leaf("c"))))
	v, err := ParseView([]byte(view))
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(v.Windows[0].tiled(), 200, 60)
	f := &Fake{}
	b := newBridge(f)
	m.termToBlock = func(term string) string {
		for _, blk := range []string{"a", "b", "c"} {
			if tm, _ := b.Terminal(blk); tm == term {
				return blk
			}
		}
		return ""
	}
	f.OnResize = m.resize
	b.Size = func(_ context.Context, blk string) (Size, error) { return m.sizes()[blk], nil }
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	sz := m.sizes()
	if d := sz["a"].Cols - 60; d < -1 || d > 1 {
		t.Errorf("a has %d columns, want about 60 (ratio 0.3 of 200)", sz["a"].Cols)
	}
	if d := sz["b"].Rows - 42; d < -1 || d > 1 {
		t.Errorf("b has %d rows, want about 42 (ratio 0.7 of 60)", sz["b"].Rows)
	}
	if m.resizes == 0 || m.resizes > 4 {
		t.Errorf("%d resizes", m.resizes)
	}
}

// covers: GHOSTTY-RATIO-001
func TestEvenRatiosNeedNoResize(t *testing.T) {
	view := oneWindow(split("horizontal", leaf("a"), leaf("b")))
	v, _ := ParseView([]byte(view))
	m := newModel(v.Windows[0].tiled(), 200, 60)
	f := &Fake{}
	b := newBridge(f)
	f.OnResize = func(string, Direction, int) { t.Error("an even split was resized") }
	b.Size = func(_ context.Context, blk string) (Size, error) { return m.sizes()[blk], nil }
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
}

// covers: GHOSTTY-RATIO-001
func TestReach(t *testing.T) {
	v, _ := ParseView([]byte(oneWindow(splitR("horizontal", 0.3,
		splitR("horizontal", 0.5, leaf("a"), leaf("b")),
		splitR("vertical", 0.5, splitR("horizontal", 0.5, leaf("c"), leaf("d")), leaf("e"))))))
	root := v.Windows[0].tiled()
	if got := reach(root.Split.Before, true); got != "" {
		t.Errorf("before side reaches with %q, want none", got)
	}
	if got := reach(root.Split.After, true); got != "e" {
		t.Errorf("after side reaches with %q, want e", got)
	}
}

// TestRatiosSettleOncePerDepth checks that the dividers of one depth move
// from one reading: four panes in two stacked pairs, all off, need at most
// three settled readings (start, then one per depth), not one per divider.
//
// covers: GHOSTTY-RATIO-001
func TestRatiosSettleOncePerDepth(t *testing.T) {
	view := oneWindow(splitR("horizontal", 0.3,
		splitR("vertical", 0.7, leaf("a"), leaf("b")),
		splitR("vertical", 0.2, leaf("c"), leaf("d"))))
	v, err := ParseView([]byte(view))
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(v.Windows[0].tiled(), 200, 60)
	f := &Fake{}
	b := newBridge(f)
	m.termToBlock = func(term string) string {
		for _, blk := range []string{"a", "b", "c", "d"} {
			if tm, _ := b.Terminal(blk); tm == term {
				return blk
			}
		}
		return ""
	}
	f.OnResize = m.resize
	reads := 0
	b.Size = func(_ context.Context, blk string) (Size, error) { reads++; return m.sizes()[blk], nil }
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	sz := m.sizes()
	for blk, want := range map[string]int{"a": 42, "c": 12} {
		if d := sz[blk].Rows - want; d < -1 || d > 1 {
			t.Errorf("%s has %d rows, want about %d", blk, sz[blk].Rows, want)
		}
	}
	if d := sz["a"].Cols - 60; d < -1 || d > 1 {
		t.Errorf("a has %d columns, want about 60", sz["a"].Cols)
	}
	// Each settled reading reads the four panes twice.
	if settles := reads / 8; settles > 3 {
		t.Errorf("%d settled readings for a tree of depth 2", settles)
	}
}

// TestRatiosBudget checks that sizes that never settle stop the pass after
// its budget, quietly, instead of holding up the mirror.
//
// covers: GHOSTTY-RATIO-001
func TestRatiosBudget(t *testing.T) {
	old := ratioBudget
	ratioBudget = 300 * time.Millisecond
	defer func() { ratioBudget = old }()
	v, err := ParseView([]byte(oneWindow(splitR("horizontal", 0.3, leaf("a"), leaf("b")))))
	if err != nil {
		t.Fatal(err)
	}
	b := newBridge(&Fake{})
	n := 0
	b.Size = func(context.Context, string) (Size, error) {
		n++
		return Size{Cols: 10 + n, Rows: 10, CellW: 8, CellH: 16}, nil
	}
	start := time.Now()
	if err := b.Sync(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the pass took %v", d)
	}
}
