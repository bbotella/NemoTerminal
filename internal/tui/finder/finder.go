// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package finder is the fuzzy finder behind the command palette and the
// other pickers (TUI-PALETTE-001, -002): a list of items, a query that
// filters and ranks them, and a selection. It draws itself as an overlay;
// the UI feeds it keys.
package finder

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/bbotella/NemoTerminal/internal/tui/draw"
	"github.com/bbotella/NemoTerminal/internal/tui/layout"
)

// Item is one entry.
type Item struct {
	Title    string // what the query is matched against first
	Detail   string // shown after the title, dimmed; matched too, ranked lower
	Keywords string // matched like Detail, not shown
	Hint     string // shown against the right edge: a key, a state
	Value    any    // the caller's
}

// Finder picks one of its items.
type Finder struct {
	Title string
	// Style is how it looks; DefaultStyle when left zero.
	Style   *Style
	items   []Item
	boost   []int
	query   []rune
	matches []match
	sel     int
	top     int
	rows    int // list rows in the last Draw, for paging
}

type match struct {
	i     int
	score int
	pos   []int // matched rune positions in the title, for highlighting
}

// New makes a finder over items. boost, when not nil, ranks items: higher
// first among equal matches, and orders the list before anything is typed
// (recently used entries, the current session).
func New(title string, items []Item, boost func(i int) int) *Finder {
	f := &Finder{Title: title, items: items, boost: make([]int, len(items)), rows: 10}
	if boost != nil {
		for i := range items {
			f.boost[i] = boost(i)
		}
	}
	f.refilter()
	return f
}

// Query is what was typed.
func (f *Finder) Query() string { return string(f.query) }

// SetQuery replaces what was typed.
func (f *Finder) SetQuery(q string) {
	f.query = []rune(q)
	f.refilter()
}

// Type adds text to the query; control characters are dropped.
func (f *Finder) Type(s string) {
	for _, r := range s {
		if !unicode.IsControl(r) && r != unicode.ReplacementChar {
			f.query = append(f.query, r)
		}
	}
	f.refilter()
}

// Backspace takes the last character off the query.
func (f *Finder) Backspace() {
	if len(f.query) > 0 {
		f.query = f.query[:len(f.query)-1]
		f.refilter()
	}
}

// DeleteWord takes the last word off the query.
func (f *Finder) DeleteWord() {
	q := strings.TrimRightFunc(string(f.query), unicode.IsSpace)
	if i := strings.LastIndexFunc(q, unicode.IsSpace); i >= 0 {
		q = q[:i+1]
	} else {
		q = ""
	}
	f.SetQuery(q)
}

// Move moves the selection by n entries, stopping at the ends.
func (f *Finder) Move(n int) {
	if len(f.matches) == 0 {
		return
	}
	f.sel = min(max(f.sel+n, 0), len(f.matches)-1)
}

// Page moves the selection by n screens.
func (f *Finder) Page(n int) { f.Move(n * max(f.rows, 1)) }

// Len is the number of entries that match.
func (f *Finder) Len() int { return len(f.matches) }

// Selected returns the selected item.
func (f *Finder) Selected() (Item, bool) {
	if f.sel < 0 || f.sel >= len(f.matches) {
		return Item{}, false
	}
	return f.items[f.matches[f.sel].i], true
}

// Titles returns the matching titles, best first (for tests).
func (f *Finder) Titles() []string {
	out := make([]string, len(f.matches))
	for k, m := range f.matches {
		out[k] = f.items[m.i].Title
	}
	return out
}

func (f *Finder) refilter() {
	q := []rune(strings.ToLower(strings.TrimSpace(string(f.query))))
	f.matches = f.matches[:0]
	for i, it := range f.items {
		if len(q) == 0 {
			f.matches = append(f.matches, match{i: i})
			continue
		}
		if s, pos, ok := Score(q, it.Title); ok {
			f.matches = append(f.matches, match{i: i, score: s*2 + 1, pos: pos})
		} else if s, _, ok := Score(q, it.Detail+" "+it.Keywords); ok {
			f.matches = append(f.matches, match{i: i, score: s})
		}
	}
	sort.SliceStable(f.matches, func(a, b int) bool {
		ma, mb := f.matches[a], f.matches[b]
		if ma.score != mb.score {
			return ma.score > mb.score
		}
		return f.boost[ma.i] > f.boost[mb.i]
	})
	f.sel, f.top = 0, 0
}

// Score matches query, lowered, against s as a subsequence, ignoring
// case. A higher score is a better match: letters in a row, at the start
// of words and early in s count more, letters skipped count against. pos
// is where in s, in runes, the letters matched.
func Score(query []rune, s string) (score int, pos []int, ok bool) {
	rs := []rune(s)
	// The best placement is found from each place the first letter can
	// go; titles are short, so this costs little.
	best := -1
	for start := 0; start < len(rs); start++ {
		if unicode.ToLower(rs[start]) != query[0] {
			continue
		}
		sc, p, ok := scoreFrom(query, rs, start)
		if ok && sc > best {
			best, pos = sc, p
		}
	}
	if best < 0 {
		return 0, nil, false
	}
	return best, pos, true
}

func scoreFrom(q, rs []rune, start int) (int, []int, bool) {
	pos := make([]int, 0, len(q))
	score, j, prev := 0, 0, -2
	for i := start; i < len(rs) && j < len(q); i++ {
		if unicode.ToLower(rs[i]) != q[j] {
			continue
		}
		score += 16
		switch {
		case i == prev+1:
			score += 15
		case prev >= 0:
			score -= min(i-prev-1, 10)
		}
		if i == 0 {
			score += 12
		} else if wordStart(rs, i) {
			score += 10
		}
		pos = append(pos, i)
		prev = i
		j++
	}
	if j < len(q) {
		return 0, nil, false
	}
	score -= min(start, 10) // a match that starts later ranks lower
	score -= len(rs) / 16   // and one in a long title
	return score, pos, true
}

func wordStart(rs []rune, i int) bool {
	p := rs[i-1]
	switch {
	case p == ' ' || p == '_' || p == '-' || p == '.' || p == '/' || p == ':':
		return true
	case unicode.IsLower(p) && unicode.IsUpper(rs[i]):
		return true
	}
	return false
}

// Style is how a finder looks.
type Style struct {
	Box, Border, Detail, Match, Selected, SelectedMatch uv.Style
	Borders                                             draw.Borders
}

// DefaultStyle is a finder's look with no configuration.
var DefaultStyle = Style{
	Border:        uv.Style{Fg: ansi.Green},
	Detail:        uv.Style{Fg: ansi.BrightBlack},
	Match:         uv.Style{Fg: ansi.Green, Attrs: uv.AttrBold},
	Selected:      uv.Style{Fg: ansi.Black, Bg: ansi.White},
	SelectedMatch: uv.Style{Fg: ansi.Black, Bg: ansi.White, Attrs: uv.AttrBold},
}

// Draw draws the finder as a box in the upper middle of screen.
func (f *Finder) Draw(buf *uv.Buffer, screen layout.Rect) {
	w := min(90, screen.W-4)
	h := min(len(f.items)+4, screen.H-4, 24)
	if w < 20 || h < 5 {
		return
	}
	box := layout.Rect{X: screen.X + (screen.W-w)/2, Y: screen.Y + max((screen.H-h)/4, 1), W: w, H: h}
	st := &DefaultStyle
	if f.Style != nil {
		st = f.Style
	}
	boxStyle, hitStyle, detailStyle, selStyle, selHitStyle := st.Box, st.Match, st.Detail, st.Selected, st.SelectedMatch
	draw.Box(buf, box, f.Title, boxStyle, st.Border, st.Borders)
	in := layout.Rect{X: box.X + 2, Y: box.Y + 1, W: box.W - 4, H: box.H - 2}
	// The query, with the count against the right edge.
	count := itoa(len(f.matches)) + "/" + itoa(len(f.items))
	x := in.X + draw.Text(buf, in.X, in.Y, in.W, "> ", hitStyle)
	qw := in.W - (x - in.X) - len(count) - 2
	q := string(f.query)
	for draw.TextWidth(q) > qw-1 && q != "" {
		_, n := utf8.DecodeRuneInString(q)
		q = q[n:]
	}
	x += draw.Text(buf, x, in.Y, qw, q, boxStyle)
	buf.SetCell(x, in.Y, &uv.Cell{Content: "▏", Width: 1, Style: hitStyle})
	draw.Text(buf, in.X+in.W-len(count), in.Y, len(count), count, detailStyle)
	// The entries.
	f.rows = in.H - 1
	if f.sel < f.top {
		f.top = f.sel
	}
	if f.sel >= f.top+f.rows {
		f.top = f.sel - f.rows + 1
	}
	for k := 0; k < f.rows && f.top+k < len(f.matches); k++ {
		m := f.matches[f.top+k]
		it := f.items[m.i]
		y := in.Y + 1 + k
		base, hit, det := boxStyle, hitStyle, detailStyle
		if f.top+k == f.sel {
			base, hit, det = selStyle, selHitStyle, selStyle
			draw.Fill(buf, layout.Rect{X: box.X + 1, Y: y, W: box.W - 2, H: 1}, selStyle)
		}
		hw := 0
		if it.Hint != "" {
			hw = min(draw.TextWidth(it.Hint), in.W/3)
			draw.Text(buf, in.X+in.W-hw, y, hw, it.Hint, det)
			hw++
		}
		room := in.W - hw
		used := f.title(buf, in.X, y, room, it.Title, m.pos, base, hit)
		if it.Detail != "" && used+3 < room {
			draw.Text(buf, in.X+used+2, y, room-used-2, it.Detail, det)
		}
	}
}

// title draws an entry's title, its matched letters highlighted.
func (f *Finder) title(buf *uv.Buffer, x, y, w int, s string, pos []int, base, hit uv.Style) int {
	used, k := 0, 0
	for i, r := range []rune(s) {
		st := base
		if k < len(pos) && pos[k] == i {
			st, k = hit, k+1
		}
		n := draw.Text(buf, x+used, y, w-used, string(r), st)
		if n == 0 && draw.TextWidth(string(r)) > 0 {
			break // no room
		}
		used += n
	}
	return used
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// SetHint changes a row indicator without changing the filter or the
// selection. The index is in the original item list.
func (f *Finder) SetHint(i int, hint string) {
	if i >= 0 && i < len(f.items) {
		f.items[i].Hint = hint
	}
}
