package cvt

// This file was added by the nemo authors (2026). nemo vendors cvt v1.0.1
// with this patch:
//
//   - Every line of a screen and of the scrollback carries a [Wrap] state. A
//     line is soft-wrapped only when a printed character moves the cursor on
//     from its pending-wrap position past the last column (or when a wide
//     character does not fit there). The state moves with the line and is
//     cleared when the line is erased to its end or replaced.
//   - Resizing the main screen reflows it with its scrollback (reflow below).
//     The reflow lays lines out from the newest back and stops once the
//     screen and a full scrollback are filled, so that a resize costs about
//     what it keeps, however long the scrollback and however narrow the new
//     width; a line cut there is counted first and only its kept rows are
//     built. The result is the same as laying out every line
//     (reflow_ref_test.go keeps that version as the reference).
//   - ED 1 erases the cursor line only up to the cursor, and DL never moves
//     the deleted lines into the scrollback.
//   - ED 2 erases the screen without moving it into the scrollback, ED 3
//     erases only the scrollback, and RIS erases the scrollback too.
//   - Entering the alternate screen leaves the cursor where it was.
//   - A printed space is told apart from an empty cell (nemo.go), which
//     also exposes state for nemo's capture formats.
//   - Scrollback.Snapshot hands out the scrollback's lines without copying
//     their cells: until every line has been replaced once, the ring buffer
//     stores new lines in fresh memory instead of writing over the oldest
//     line in place, so nemo can render a snapshot without holding the
//     emulator's lock.
//
// Changed files carry a notice that points here.

import (
	"math"
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// Wrap says how a line continues onto the line below it.
type Wrap uint8

const (
	// NoWrap means the line ends where its content ends.
	NoWrap Wrap = iota
	// SoftWrap means the cursor wrapped from the last column of the line
	// onto the next line: the two are one line of text.
	SoftWrap
	// SoftWrapSpacer is SoftWrap for a wide character that did not fit in
	// the last column: that column is not part of the text.
	SoftWrapSpacer
)

// setWrap sets the wrap state of line y, if it exists.
func (s *Screen) setWrap(y int, w Wrap) {
	if y >= 0 && y < len(s.wrap) {
		s.wrap[y] = w
	}
}

// LineWrap returns how line y continues onto the next one.
func (s *Screen) LineWrap(y int) Wrap {
	if y < 0 || y >= len(s.wrap) {
		return NoWrap
	}
	return s.wrap[y]
}

// clearWrap clears the wrap state of the lines in [top, bottom).
func (s *Screen) clearWrap(top, bottom int) {
	top, bottom = max(top, 0), min(bottom, len(s.wrap))
	if top < bottom {
		clear(s.wrap[top:bottom])
	}
}

// shiftWrap moves the wrap states of the lines in [top, bottom) down by n
// lines (up when n is negative), as lines are inserted or deleted there. The
// lines that come in are blank. When the lines moved only in part (a scroll
// region narrower than the screen), the states are cleared instead.
func (s *Screen) shiftWrap(top, bottom, n int, whole bool) {
	top, bottom = max(top, 0), min(bottom, len(s.wrap))
	if top >= bottom {
		return
	}
	w := s.wrap[top:bottom]
	if !whole || n >= len(w) || -n >= len(w) {
		clear(w)
		return
	}
	if n > 0 {
		copy(w[n:], w)
		clear(w[:n])
	} else if n < 0 {
		copy(w, w[-n:])
		clear(w[len(w)+n:])
	}
}

// LineWrap returns how line y of the current screen continues onto the next
// one.
func (e *Emulator) LineWrap(y int) Wrap {
	return e.scr.LineWrap(y)
}

// wrapRow is one row during a reflow.
type wrapRow struct {
	line uv.Line
	wrap Wrap
}

// rowText returns the cells of row r that belong to its text when the screen
// is width columns wide: a soft-wrapped row is the whole width (a spacer
// column excluded), any other row ends at its last non-blank cell.
func rowText(r wrapRow, width int) uv.Line {
	switch r.wrap {
	case SoftWrap, SoftWrapSpacer:
		n := width
		if r.wrap == SoftWrapSpacer {
			n--
		}
		line := r.line
		if len(line) > n {
			return line[:n]
		}
		for len(line) < n {
			line = append(line[:len(line):len(line)], uv.EmptyCell)
		}
		return line
	}
	n := len(r.line)
	for n > 0 && isBlank(&r.line[n-1]) {
		n--
	}
	return r.line[:n]
}

// isBlankRow reports whether the row has nothing in it.
func isBlankRow(r wrapRow) bool {
	if r.wrap != NoWrap {
		return false
	}
	for i := range r.line {
		if !isBlank(&r.line[i]) {
			return false
		}
	}
	return true
}

// reflow resizes the screen to width×height and lays its lines and the
// scrollback's out again at the new width: rows joined by soft wraps form one
// line of text, which is wrapped anew. The cursor stays on the same
// character. Growing taller brings lines back from the scrollback;
// shrinking, or rows added by narrower wrapping, first drop blank lines
// below the cursor and then move lines from the top into the scrollback.
// phantom is the pending-wrap state of the cursor; the new one is returned.
//
// Only the rows that are kept are laid out: lines are wrapped from the
// newest back, and the older ones are left alone once the screen and a full
// scrollback are filled (rewrap), so the cost follows what is kept rather
// than the size of the scrollback divided by the new width.
func (s *Screen) reflow(width, height int, phantom bool) bool {
	oldW, oldH := s.buf.Width(), s.buf.Height()
	if width <= 0 || height <= 0 || oldW <= 0 || oldH <= 0 {
		s.Resize(width, height)
		return false
	}
	if width == oldW && height == oldH {
		return phantom
	}

	sb := s.scrollback
	keep := sb != nil && sb.sink == nil && sb.maxLines > 0
	first := 0
	if keep {
		first = sb.Len()
	}
	n := first + oldH
	at := func(i int) wrapRow {
		if i < first {
			return wrapRow{sb.Line(i), sb.Wrap(i)}
		}
		y := i - first
		return wrapRow{s.buf.Lines[y][:min(max(s.used[y], 0), oldW)], s.wrap[y]}
	}
	curRow, curCol := first+s.cur.Y, s.cur.X
	var out []wrapRow
	if width != oldW {
		if phantom {
			curCol++
		}
		limit := 0
		if keep {
			limit = sb.maxLines + height
		}
		out, curRow, curCol, phantom = rewrap(n, at, oldW, width, curRow, curCol, limit)
	} else {
		out = make([]wrapRow, n)
		for i := range out {
			out[i] = at(i)
		}
	}

	// Blank lines below the cursor give way before content scrolls off: as
	// many as the rows the height lost plus those narrower wrapping added.
	// When rewrap stopped early, len(out) is at least maxLines+height plus
	// the rows below the cursor, while n is at most maxLines+oldH, so the
	// count below already covers every blank row there: the rows rewrap
	// left out could only add to it.
	drop := max(0, len(out)-n) + max(0, oldH-height)
	for drop > 0 && len(out)-1 > curRow && isBlankRow(out[len(out)-1]) {
		out = out[:len(out)-1]
		drop--
	}

	top := max(0, len(out)-height)
	if keep {
		lines := make([]uv.Line, top)
		wraps := make([]Wrap, top)
		for i, r := range out[:top] {
			lines[i] = rowText(r, width)
			if r.wrap == NoWrap {
				// Kept lines are stored without trailing blanks.
				lines[i] = lines[i][:len(lines[i]):len(lines[i])]
			}
			wraps[i] = r.wrap
		}
		sb.setLines(lines, wraps)
	} else if sb != nil {
		// Only the screen's lines were laid out: hand those that leave it
		// to the sink.
		for _, r := range out[:top] {
			sb.pushRow(r.line, len(r.line), r.wrap)
		}
	}

	buf := uv.NewRenderBuffer(width, height)
	used := make([]int, height)
	wrap := make([]Wrap, height)
	for y, r := range out[top:] {
		n := copy(buf.Lines[y], r.line)
		used[y] = n
		wrap[y] = r.wrap
	}
	s.buf, s.used, s.wrap = buf, used, wrap
	s.touchLines(0, height)
	s.scroll = s.buf.Bounds()

	y := curRow - top
	if y < 0 || y >= height {
		phantom = false
	}
	y = min(max(y, 0), height-1)
	x := min(max(curCol, 0), width-1)
	s.setCursor(x, y, false)
	s.saved.X = min(s.saved.X, width-1)
	s.saved.Y = min(s.saved.Y, height-1)
	return phantom
}

// rewrap lays the n rows that at returns, oldW wide, out at width, keeping
// track of the cursor at (curRow, curCol). It returns the new rows, the
// cursor's new place and whether the cursor is left pending a wrap.
//
// Lines are laid out from the newest back. With limit > 0, rewrap stops
// once limit rows exist besides the rows below the cursor (which reflow may
// drop as blank, and no others): the rows of older lines, and the first rows
// of the line where it stops, are left out without being kept. A line that
// is cut is counted first, which takes no memory, so that only its last rows
// are laid out.
func rewrap(n int, at func(int) wrapRow, oldW, width, curRow, curCol, limit int) (out []wrapRow, row, col int, phantom bool) {
	l := &layout{at: at, oldW: oldW, width: width}
	// rev holds the rows laid out, the newest first.
	var rev []wrapRow
	found := false
	below := 0 // rows below the cursor's, once found
	for j := n - 1; j >= 0; {
		i := l.lineStart(j)
		here := curRow >= i && curRow <= j
		l.grp = l.grp[:0]
		crow, ccol := -1, 0
		from := 0
		if text, ok := l.fits(i, j); ok {
			// A line that is one row and fits is kept as it is.
			l.grp = append(l.grp, wrapRow{text, NoWrap})
			if here {
				crow, ccol = 0, min(curCol, width-1)
			}
		} else {
			off := -1
			if here {
				off = l.offset(i, curRow) + curCol
			}
			if limit > 0 && (found || here) {
				// Count the rows first, and lay out only those wanted.
				cnt, cr, _, _ := l.lay(i, j, off, math.MaxInt)
				b := below
				if !found {
					b = len(rev) + cnt - 1 - max(cr, 0)
				}
				if want := limit + b - len(rev); cnt > want {
					from = cnt - want
				}
			}
			var ph bool
			_, crow, ccol, ph = l.lay(i, j, off, from)
			if here {
				phantom = ph
				crow -= from
			}
		}
		if here {
			found = true
			below = len(rev) + len(l.grp) - 1 - crow
			col = ccol
		}
		for k := len(l.grp) - 1; k >= 0; k-- {
			rev = append(rev, l.grp[k])
		}
		if limit > 0 && found && len(rev) >= limit+below {
			break
		}
		j = i - 1
	}
	slices.Reverse(rev)
	out = rev
	if found {
		row = len(out) - 1 - below
	} else {
		row, col = max(len(out)-1, 0), 0
	}
	return out, row, col, phantom
}

// padCell is the blank cell that pads a soft-wrapped row to its width. It
// is only read.
var padCell = uv.EmptyCell

// layout wraps lines of text at a new width for rewrap.
type layout struct {
	at          func(int) wrapRow
	oldW, width int
	// grp receives the rows of the line laid out.
	grp   []wrapRow
	arena uv.Line
	// The row the cells are read from: row k, whose first cell is at
	// offset base in the line, holds size cells (padding included), of
	// which text is stored.
	k, base, size int
	text          uv.Line
}

// lineStart returns the first row of the line that ends on row j.
func (l *layout) lineStart(j int) int {
	i := j
	for i > 0 && l.at(i-1).wrap != NoWrap {
		i--
	}
	return i
}

// fits returns the text of the line made of rows i..j when it is one row
// that fits in the new width.
func (l *layout) fits(i, j int) (uv.Line, bool) {
	if i != j {
		return nil, false
	}
	r := l.at(i)
	if r.wrap != NoWrap {
		return nil, false
	}
	text := rowText(r, l.oldW)
	return text, len(text) <= l.width
}

// textOf returns the cells of row r that belong to its text, as rowText
// does but without the blank cells that pad a short soft-wrapped row, and
// the number of cells with them.
func textOf(r wrapRow, oldW int) (uv.Line, int) {
	if r.wrap == NoWrap {
		t := rowText(r, oldW)
		return t, len(t)
	}
	n := oldW
	if r.wrap == SoftWrapSpacer {
		n--
	}
	line := r.line
	if len(line) > n {
		line = line[:n]
	}
	return line, n
}

// offset returns where row k starts in the line that starts on row i.
func (l *layout) offset(i, k int) int {
	off := 0
	for ; i < k; i++ {
		_, n := textOf(l.at(i), l.oldW)
		off += n
	}
	return off
}

// seek makes cell read the line that starts on row i.
func (l *layout) seek(i int) {
	l.k, l.base = i, 0
	l.text, l.size = textOf(l.at(i), l.oldW)
}

// cell returns the cell at offset idx of the line. Offsets must not go
// down between calls after a seek.
func (l *layout) cell(idx int) *uv.Cell {
	for idx >= l.base+l.size {
		l.base += l.size
		l.k++
		l.text, l.size = textOf(l.at(l.k), l.oldW)
	}
	if o := idx - l.base; o < len(l.text) {
		return &l.text[o]
	}
	return &padCell
}

// newRow returns an empty row with room for width cells, carved out of a
// shared allocation; finish caps it so that it cannot grow into the next
// one.
func (l *layout) newRow() uv.Line {
	// A row holds at most width cells, or one wide character when the
	// screen is narrower than it.
	if need := l.width + 2; cap(l.arena)-len(l.arena) < need {
		l.arena = make(uv.Line, 0, max(need, 1<<16))
	}
	return l.arena[len(l.arena):len(l.arena):cap(l.arena)]
}

func (l *layout) finish(r uv.Line) uv.Line {
	l.arena = l.arena[:len(l.arena)+len(r)]
	return r[:len(r):len(r)]
}

// lay wraps the line made of rows i..j at the new width. Its rows from row
// from on are appended to l.grp; the ones before are only counted, so a
// count costs no memory. off is the cursor's offset in the line's cells, or
// -1. lay returns the number of rows, the cursor's row (counted from the
// first, -1 without a cursor) and column, and whether the cursor is left
// pending a wrap.
func (l *layout) lay(i, j, off, from int) (rows, crow, ccol int, phantom bool) {
	width := l.width
	total := l.offset(i, j+1)
	l.seek(i)
	crow = -1
	r, x := 0, 0
	var cur uv.Line
	if r >= from {
		cur = l.newRow()
	}
	for idx := 0; idx < total; {
		c := l.cell(idx)
		w := max(c.Width, 1)
		if c.Width == 0 && c.Content == "" {
			// A lone placeholder, left by a wide character cut in two.
			c, w = &padCell, 1
		}
		if x > 0 && x+w > width {
			if r >= from {
				kind := SoftWrap
				if x < width {
					kind = SoftWrapSpacer
				}
				l.grp = append(l.grp, wrapRow{l.finish(cur), kind})
			}
			r, x = r+1, 0
			if r >= from {
				cur = l.newRow()
			}
		}
		if off >= idx && off < idx+w {
			crow, ccol = r, x
		}
		if r >= from {
			cur = append(cur, *c)
			for k := 1; k < w; k++ {
				if idx+k < total {
					if d := l.cell(idx + k); d.Width == 0 {
						cur = append(cur, *d)
						continue
					}
				}
				cur = append(cur, uv.Cell{})
			}
		}
		x += w
		idx += w
	}
	if r >= from {
		l.grp = append(l.grp, wrapRow{l.finish(cur), NoWrap})
	}
	if off >= total {
		// The cursor is past the end of the text.
		crow, ccol = r, x+off-total
		if ccol >= width {
			phantom = ccol == width && off == total
			ccol = width - 1
		}
	}
	if off >= 0 && crow < 0 {
		crow, ccol = r, min(x, width-1)
	}
	return r + 1, crow, ccol, phantom
}
