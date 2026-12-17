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
//   - ED 1 erases the cursor line only up to the cursor, and DL never moves
//     the deleted lines into the scrollback.
//   - ED 2 erases the screen without moving it into the scrollback, ED 3
//     erases only the scrollback, and RIS erases the scrollback too.
//   - Entering the alternate screen leaves the cursor where it was.
//   - A printed space is told apart from an empty cell (nemo.go), which
//     also exposes state for nemo's capture formats.
//
// Changed files carry a notice that points here.

import (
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
	var rows []wrapRow
	if keep {
		rows = make([]wrapRow, 0, sb.Len()+oldH)
		for i := 0; i < sb.Len(); i++ {
			rows = append(rows, wrapRow{sb.Line(i), sb.Wrap(i)})
		}
	}
	first := len(rows)
	for y := 0; y < oldH; y++ {
		rows = append(rows, wrapRow{s.buf.Lines[y][:min(max(s.used[y], 0), oldW)], s.wrap[y]})
	}
	curRow, curCol := first+s.cur.Y, s.cur.X
	out := rows
	if width != oldW {
		if phantom {
			curCol++
		}
		out, curRow, curCol, phantom = rewrap(rows, oldW, width, curRow, curCol)
	}

	// Blank lines below the cursor give way before content scrolls off.
	drop := max(0, len(out)-len(rows)) + max(0, oldH-height)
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

// rewrap lays rows of width oldW out at width, keeping track of the cursor
// at (curRow, curCol). It returns the new rows, the cursor's new place and
// whether the cursor is left pending a wrap.
func rewrap(rows []wrapRow, oldW, width, curRow, curCol int) (out []wrapRow, row, col int, phantom bool) {
	out = make([]wrapRow, 0, len(rows))
	row, col = -1, 0
	var cells, arena uv.Line
	// newRow returns an empty row with room for width cells, carved out of
	// a shared allocation; finish caps it so that it cannot grow into the
	// next one.
	newRow := func() uv.Line {
		// A row holds at most width cells, or one wide character when the
		// screen is narrower than it.
		if need := width + 2; cap(arena)-len(arena) < need {
			arena = make(uv.Line, 0, max(need, 1<<16))
		}
		return arena[len(arena):len(arena):cap(arena)]
	}
	finish := func(r uv.Line) uv.Line {
		arena = arena[:len(arena)+len(r)]
		return r[:len(r):len(r)]
	}
	for i := 0; i < len(rows); {
		j := i
		for j < len(rows)-1 && rows[j].wrap != NoWrap {
			j++
		}
		cursorHere := curRow >= i && curRow <= j
		// A line that is one row and fits is kept as it is.
		if i == j && rows[i].wrap == NoWrap {
			if text := rowText(rows[i], oldW); len(text) <= width {
				if cursorHere {
					row, col = len(out), min(curCol, width-1)
				}
				out = append(out, wrapRow{text, NoWrap})
				i++
				continue
			}
		}

		cells = cells[:0]
		off := -1
		for k := i; k <= j; k++ {
			if k == curRow {
				off = len(cells) + curCol
			}
			cells = append(cells, rowText(rows[k], oldW)...)
		}

		start := len(out)
		cur := newRow()
		x := 0
		for idx := 0; idx < len(cells); {
			c := cells[idx]
			w := max(c.Width, 1)
			if c.Width == 0 && c.Content == "" {
				// A lone placeholder, left by a wide character cut in two.
				c, w = uv.EmptyCell, 1
			}
			if x > 0 && x+w > width {
				kind := SoftWrap
				if x < width {
					kind = SoftWrapSpacer
				}
				out = append(out, wrapRow{finish(cur), kind})
				cur, x = newRow(), 0
			}
			if off >= idx && off < idx+w {
				row, col = len(out), x
			}
			cur = append(cur, c)
			for k := 1; k < w; k++ {
				if idx+k < len(cells) && cells[idx+k].Width == 0 {
					cur = append(cur, cells[idx+k])
				} else {
					cur = append(cur, uv.Cell{})
				}
			}
			x += w
			idx += w
		}
		out = append(out, wrapRow{finish(cur), NoWrap})
		if off >= len(cells) {
			// The cursor is past the end of the text.
			row, col = len(out)-1, x+off-len(cells)
			if col >= width {
				phantom = col == width && off == len(cells)
				col = width - 1
			}
		}
		if cursorHere && row < start {
			row, col = len(out)-1, min(x, width-1)
		}
		i = j + 1
	}
	if row < 0 {
		row, col = max(len(out)-1, 0), 0
	}
	return out, row, col, phantom
}
