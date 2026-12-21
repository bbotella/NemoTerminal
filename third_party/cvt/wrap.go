package cvt

// This file was added by the nemo authors (2026). nemo vendors cvt v1.0.1
// as a package of its own module (so that `go install` needs no replace
// directive) with this patch:
//
//   - Every line of a screen and of the scrollback carries a [Wrap] state. A
//     line is soft-wrapped only when a printed character moves the cursor on
//     from its pending-wrap position past the last column (or when a wide
//     character does not fit there). The state moves with the line and is
//     cleared when the line is erased to its end or replaced.
//   - Resizing the main screen reflows it with its scrollback (reflow below).
//     Growing it taller brings rows back from the scrollback only when the
//     cursor is on the bottom row; otherwise blank rows are added below.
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
//   - SO and SI are handled (they were registered with the C1 controls and
//     never reached), GR starts as G2, and the emulator records which
//     character sets a program designated (Charsets in nemo.go).
//   - A printed space is told apart from an empty cell (nemo.go), which
//     also exposes state for nemo's capture formats.
//   - The emulator keeps a cell size in pixels (SetCellSize in nemo.go), and
//     the in-band size report (mode 2048) gives the text area in pixels
//     from it instead of zeros.
//   - The scrollback stores its lines packed (packed.go): a line's text as
//     one string, with cell widths and style runs only when a cell needs
//     them, instead of a uv.Cell (over a hundred bytes, most of them
//     pointers) per column. A packed line never changes, so
//     Scrollback.Snapshot shares the lines without copying them, and nemo
//     renders a snapshot without holding the emulator's lock, unpacking
//     one line at a time. Line, Lines and CellAt return copies. Besides
//     its line limit, the scrollback has a limit on the memory its lines
//     take (SetMaxBytes), past which the oldest lines go. The reflow reads
//     lines packed and packs the rows it lays out as it goes; a line that
//     fits keeps its packed form. The memory limit counts each style and
//     hyperlink the lines share once, while any kept line holds it.
//   - The parser's buffer for a sequence's payload (OSC, DCS, APC, ...)
//     starts at 4 KiB and grows as a payload needs it, up to the same
//     4 MiB as before, instead of taking 4 MiB for every emulator up front
//     (emulator.go, growData).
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

// wrapRow is one row during a reflow, packed (nemo patch, packed.go).
type wrapRow struct {
	p    packedRow
	wrap Wrap
}

// rowText returns the cells of a row that belong to its text when the
// screen is width columns wide: a soft-wrapped row is the whole width (a
// spacer column excluded), any other row ends at its last non-blank cell.
func rowText(line uv.Line, wrap Wrap, width int) uv.Line {
	switch wrap {
	case SoftWrap, SoftWrapSpacer:
		n := width
		if wrap == SoftWrapSpacer {
			n--
		}
		if len(line) > n {
			return line[:n]
		}
		for len(line) < n {
			line = append(line[:len(line):len(line)], uv.EmptyCell)
		}
		return line
	}
	n := len(line)
	for n > 0 && isBlank(&line[n-1]) {
		n--
	}
	return line[:n]
}

// reflow resizes the screen to width×height and lays its lines and the
// scrollback's out again at the new width: rows joined by soft wraps form one
// line of text, which is wrapped anew. The cursor stays on the same
// character. Growing taller brings lines back from the scrollback when the
// cursor is on the bottom row, and adds blank rows below otherwise;
// shrinking, or rows added by narrower wrapping, first drop blank lines
// below the cursor and then move lines from the top into the scrollback.
// phantom is the pending-wrap state of the cursor; the new one is returned.
//
// Only the rows that are kept are laid out: lines are wrapped from the
// newest back, and the older ones are left alone once the screen and a full
// scrollback are filled (rewrap), so the cost follows what is kept rather
// than the size of the scrollback divided by the new width. Rows are read
// packed, one at a time, and the rows laid out are packed as they are made;
// a line that fits as it is keeps its packed form.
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
	l := &layout{oldW: oldW, width: width, wraps: s.wrap, pk: &packer{}}
	if sb != nil {
		l.pk = &sb.pk
	}
	if keep {
		l.sb, l.first = sb, sb.Len()
	}
	l.screen = make([]uv.Line, oldH, max(oldH, height))
	for y := range l.screen {
		l.screen[y] = s.buf.Lines[y][:min(max(s.used[y], 0), oldW)]
	}
	// Growing taller brings rows back from the scrollback only when the
	// cursor is on the bottom row. Elsewhere the screen gains blank rows at
	// the bottom, and the cursor keeps its row, before the width is laid
	// out again (as the reference does; spec/behavior/resize-height.txtar).
	if height > oldH && s.cur.Y < oldH-1 {
		l.wraps = append(make([]Wrap, 0, height), s.wrap[:oldH]...)
		for range height - oldH {
			l.screen = append(l.screen, nil)
			l.wraps = append(l.wraps, NoWrap)
		}
		oldH = height
	}
	n := l.first + oldH
	curRow, curCol := l.first+s.cur.Y, s.cur.X
	var out []wrapRow
	if width != oldW {
		if phantom {
			curCol++
		}
		limit := 0
		if keep {
			limit = sb.maxLines + height
		}
		out, curRow, curCol, phantom = l.rewrap(n, curRow, curCol, limit)
	} else {
		out = make([]wrapRow, n)
		for i := range out {
			out[i] = l.row(i)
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
	var cells uv.Line
	if keep {
		rows := make([]packedRow, top)
		wraps := make([]Wrap, top)
		for i, r := range out[:top] {
			rows[i] = l.stored(r)
			wraps[i] = r.wrap
		}
		sb.setRows(rows, wraps)
	} else if sb != nil {
		// Only the screen's lines were laid out: hand those that leave it
		// to the sink.
		for _, r := range out[:top] {
			cells = r.p.appendTo(cells[:0])
			sb.pushRow(cells, len(cells), r.wrap)
		}
	}

	buf := uv.NewRenderBuffer(width, height)
	used := make([]int, height)
	wrap := make([]Wrap, height)
	for y, r := range out[top:] {
		cells = r.p.appendTo(cells[:0])
		n := copy(buf.Lines[y], cells)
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

// isBlankRow reports whether the row has nothing in it.
func isBlankRow(r wrapRow) bool {
	return r.wrap == NoWrap && r.p.isBlankText()
}

// rewrap lays the n rows of l out at the new width, keeping track of the
// cursor at (curRow, curCol). It returns the new rows, the cursor's new
// place and whether the cursor is left pending a wrap.
//
// Lines are laid out from the newest back. With limit > 0, rewrap stops
// once limit rows exist besides the rows below the cursor (which reflow may
// drop as blank, and no others): the rows of older lines, and the first rows
// of the line where it stops, are left out without being kept. A line that
// is cut is counted first, which takes no memory, so that only its last rows
// are laid out.
func (l *layout) rewrap(n, curRow, curCol, limit int) (out []wrapRow, row, col int, phantom bool) {
	width := l.width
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
		if r, ok := l.fits(i, j); ok {
			// A line that is one row and fits is kept as it is.
			l.grp = append(l.grp, r)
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

// layout wraps lines of text at a new width for rewrap. Its rows are the
// scrollback's lines (when they are kept), then the screen's.
type layout struct {
	// sb holds rows 0 to first-1.
	sb    *Scrollback
	first int
	// screen holds the screen's rows, cut at their used bounds, and wraps
	// their wrap states.
	screen      []uv.Line
	wraps       []Wrap
	oldW, width int
	pk          *packer
	// grp receives the rows of the line laid out.
	grp []wrapRow
	// cur is the row being laid out, and src a scrollback row being read;
	// their memory is reused.
	cur, src uv.Line
	// The row the cells are read from: row k, whose first cell is at
	// offset base in the line, holds size cells (padding included), of
	// which text is stored.
	k, base, size int
	text          uv.Line
}

// wrapAt returns the wrap state of row i.
func (l *layout) wrapAt(i int) Wrap {
	if i < l.first {
		return l.sb.Wrap(i)
	}
	return l.wraps[i-l.first]
}

// cells returns the cells of row i. A scrollback row is unpacked into
// memory that the next call reuses.
func (l *layout) cells(i int) uv.Line {
	if i < l.first {
		l.src = l.sb.row(i).appendTo(l.src[:0])
		return l.src
	}
	return l.screen[i-l.first]
}

// row returns row i, packed as it is.
func (l *layout) row(i int) wrapRow {
	if i < l.first {
		return wrapRow{*l.sb.row(i), l.sb.Wrap(i)}
	}
	return wrapRow{l.pk.pack(l.screen[i-l.first]), l.wraps[i-l.first]}
}

// stored returns row r as the scrollback keeps it at the new width: the
// cells rowText gives. Most rows are that already, and are not unpacked.
func (l *layout) stored(r wrapRow) packedRow {
	switch r.wrap {
	case SoftWrap:
		if r.p.len() == l.width {
			return r.p
		}
	case SoftWrapSpacer:
		if r.p.len() == l.width-1 {
			return r.p
		}
	default:
		if !r.p.lastBlank() {
			return r.p
		}
	}
	l.src = r.p.appendTo(l.src[:0])
	return l.pk.pack(rowText(l.src, r.wrap, l.width))
}

// lineStart returns the first row of the line that ends on row j.
func (l *layout) lineStart(j int) int {
	i := j
	for i > 0 && l.wrapAt(i-1) != NoWrap {
		i--
	}
	return i
}

// fits returns the line made of rows i..j when it is one row that fits in
// the new width, without its trailing blank cells.
func (l *layout) fits(i, j int) (wrapRow, bool) {
	if i != j || l.wrapAt(i) != NoWrap {
		return wrapRow{}, false
	}
	if i < l.first {
		// The scrollback keeps such a row without its trailing blanks.
		if r := l.sb.row(i); !r.lastBlank() {
			return wrapRow{*r, NoWrap}, r.len() <= l.width
		}
	}
	text := rowText(l.cells(i), NoWrap, l.oldW)
	if len(text) > l.width {
		return wrapRow{}, false
	}
	return wrapRow{l.pk.pack(text), NoWrap}, true
}

// textOf returns the cells of row i that belong to its text, as rowText
// does but without the blank cells that pad a short soft-wrapped row, and
// the number of cells with them. The cells of a scrollback row are valid
// until the next call.
func (l *layout) textOf(i int) (uv.Line, int) {
	w := l.wrapAt(i)
	line := l.cells(i)
	if w == NoWrap {
		t := rowText(line, NoWrap, l.oldW)
		return t, len(t)
	}
	n := l.oldW
	if w == SoftWrapSpacer {
		n--
	}
	if len(line) > n {
		line = line[:n]
	}
	return line, n
}

// textLen returns the number of cells textOf counts for row i, without
// unpacking it when it can.
func (l *layout) textLen(i int) int {
	switch l.wrapAt(i) {
	case SoftWrap:
		return l.oldW
	case SoftWrapSpacer:
		return l.oldW - 1
	}
	if i < l.first {
		if r := l.sb.row(i); !r.lastBlank() {
			return r.len()
		}
	}
	_, n := l.textOf(i)
	return n
}

// offset returns where row k starts in the line that starts on row i.
func (l *layout) offset(i, k int) int {
	off := 0
	for ; i < k; i++ {
		off += l.textLen(i)
	}
	return off
}

// seek makes cell read the line that starts on row i.
func (l *layout) seek(i int) {
	l.k, l.base = i, 0
	l.text, l.size = l.textOf(i)
}

// cell returns the cell at offset idx of the line. Offsets must not go
// down between calls after a seek, and the cell is valid only until the
// next call.
func (l *layout) cell(idx int) *uv.Cell {
	for idx >= l.base+l.size {
		l.base += l.size
		l.k++
		l.text, l.size = l.textOf(l.k)
	}
	if o := idx - l.base; o < len(l.text) {
		return &l.text[o]
	}
	return &padCell
}

// lay wraps the line made of rows i..j at the new width. Its rows from row
// from on are packed and appended to l.grp; the ones before are only
// counted, so a count costs no memory. off is the cursor's offset in the
// line's cells, or -1. lay returns the number of rows, the cursor's row
// (counted from the first, -1 without a cursor) and column, and whether the
// cursor is left pending a wrap.
func (l *layout) lay(i, j, off, from int) (rows, crow, ccol int, phantom bool) {
	width := l.width
	total := l.offset(i, j+1)
	l.seek(i)
	crow = -1
	r, x := 0, 0
	cur := l.cur[:0]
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
				l.grp = append(l.grp, wrapRow{l.pk.pack(cur), kind})
				cur = cur[:0]
			}
			r, x = r+1, 0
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
		l.grp = append(l.grp, wrapRow{l.pk.pack(cur), NoWrap})
	}
	l.cur = cur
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
