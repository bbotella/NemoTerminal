package cvt

// The nemo authors (2026): reflowRef and rewrapRef are the reflow as it was
// before it learned to stop early (see wrap.go). They lay out the whole
// scrollback and serve only as the reference the bounded reflow is checked
// against (wrap_ref_test.go).

import uv "github.com/charmbracelet/ultraviolet"

// refRow is one row during the reference reflow.
type refRow struct {
	line uv.Line
	wrap Wrap
}

// isBlankRefRow reports whether the row has nothing in it.
func isBlankRefRow(r refRow) bool {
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

func (s *Screen) reflowRef(width, height int, phantom bool) bool {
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
	var rows []refRow
	if keep {
		rows = make([]refRow, 0, sb.Len()+oldH)
		for i := 0; i < sb.Len(); i++ {
			rows = append(rows, refRow{sb.Line(i), sb.Wrap(i)})
		}
	}
	first := len(rows)
	for y := 0; y < oldH; y++ {
		rows = append(rows, refRow{s.buf.Lines[y][:min(max(s.used[y], 0), oldW)], s.wrap[y]})
	}
	// Growing taller with the cursor above the bottom row adds blank rows.
	if height > oldH && s.cur.Y < oldH-1 {
		for range height - oldH {
			rows = append(rows, refRow{nil, NoWrap})
		}
		oldH = height
	}
	curRow, curCol := first+s.cur.Y, s.cur.X
	out := rows
	if width != oldW {
		if phantom {
			curCol++
		}
		out, curRow, curCol, phantom = rewrapRef(rows, oldW, width, curRow, curCol)
	}

	// Blank lines below the cursor give way before content scrolls off.
	drop := max(0, len(out)-len(rows)) + max(0, oldH-height)
	for drop > 0 && len(out)-1 > curRow && isBlankRefRow(out[len(out)-1]) {
		out = out[:len(out)-1]
		drop--
	}

	top := max(0, len(out)-height)
	if keep {
		lines := make([]uv.Line, top)
		wraps := make([]Wrap, top)
		for i, r := range out[:top] {
			lines[i] = rowText(r.line, r.wrap, width)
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

func rewrapRef(rows []refRow, oldW, width, curRow, curCol int) (out []refRow, row, col int, phantom bool) {
	out = make([]refRow, 0, len(rows))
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
			if text := rowText(rows[i].line, rows[i].wrap, oldW); len(text) <= width {
				if cursorHere {
					row, col = len(out), min(curCol, width-1)
				}
				out = append(out, refRow{text, NoWrap})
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
			cells = append(cells, rowText(rows[k].line, rows[k].wrap, oldW)...)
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
				out = append(out, refRow{finish(cur), kind})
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
		out = append(out, refRow{finish(cur), NoWrap})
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
