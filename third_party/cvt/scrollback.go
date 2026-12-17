package cvt

// Modified by the nemo authors (2026): see the patch notes in wrap.go.

import (
	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// DefaultScrollbackBytes is the default limit on the memory the scrollback's
// lines take (nemo patch): see [Scrollback.SetMaxBytes].
const DefaultScrollbackBytes = 64 << 20

// Scrollback represents a scrollback buffer that stores lines scrolled off the screen.
//
// It is a ring buffer: once full, each new line replaces the oldest one, so
// adding a line costs the same however many lines are kept. Lines are kept
// packed (nemo patch, packed.go) and never change once added.
type Scrollback struct {
	// rows holds the n lines from head on, wrapping around; len(rows) is
	// the room allocated, at most maxLines.
	rows []packedRow
	// wraps holds, at the same index as rows, how each line continues
	// onto the next one (nemo patch: soft-wrap tracking).
	wraps    []Wrap
	head, n  int
	maxLines int
	// bytes is the memory the lines take (packedRow.size); oldest lines
	// are dropped to keep it within maxBytes (nemo patch).
	// bytes is what the kept lines take: each row's own size, plus
	// penBytes, the pens they hold, each counted once (nemo patch).
	bytes, maxBytes int
	penBytes        int
	sink            func(uv.Line)
	pk              packer
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	return &Scrollback{maxLines: maxLines, maxBytes: DefaultScrollbackBytes}
}

// Push adds a line to the scrollback buffer.
// If the buffer is full, the oldest line is removed.
//
// The line is copied, so the caller may reuse it.
func (s *Scrollback) Push(line uv.Line) {
	s.pushRow(line, len(line), NoWrap)
}

// pushRow is Push for a line that is known to be blank from column used on,
// which saves looking at the blank cells to trim them.
//
// wrap records how the line continues onto the next one. A soft-wrapped line
// keeps its trailing blank cells, which are part of the text it continues.
func (s *Scrollback) pushRow(line uv.Line, used int, wrap Wrap) {
	if s == nil || s.maxLines <= 0 {
		return
	}

	// Trim trailing empty cells. This helps with wrapping and window
	// resizing.
	n := min(used, len(line))
	if wrap != NoWrap {
		n = len(line)
	}
	for wrap == NoWrap && n > 0 && isBlank(&line[n-1]) {
		n--
	}

	if s.sink != nil {
		s.sink(line[:n])
		return
	}
	s.add(s.pk.pack(line[:n]), wrap)
}

// add appends a packed line, dropping the oldest ones as the limits
// require.
func (s *Scrollback) add(r packedRow, wrap Wrap) {
	size := r.size()
	for s.n > 0 && (s.n >= s.maxLines || s.bytes+size+newPenBytes(&r) > s.maxBytes) {
		s.dropOldest()
	}
	s.hold(&r)
	if s.n == len(s.rows) {
		s.grow()
	}
	i := s.index(s.n)
	s.rows[i], s.wraps[i] = r, wrap
	s.n++
	s.bytes += size
}

// hold counts r's pens as held by one more row; a pen no row held before
// adds what it takes to the byte count (TERM-VT-001: the limit covers the
// styles and links rows share, each once).
func (s *Scrollback) hold(r *packedRow) {
	if r.x == nil {
		return
	}
	for _, p := range r.x.pens {
		if p.refs++; p.refs == 1 {
			b := p.bytes()
			s.penBytes += b
			s.bytes += b
		}
	}
}

// release undoes hold for a row leaving the buffer.
func (s *Scrollback) release(r *packedRow) {
	if r.x == nil {
		return
	}
	for _, p := range r.x.pens {
		if p.refs--; p.refs == 0 {
			b := p.bytes()
			s.penBytes -= b
			s.bytes -= b
		}
	}
}

// newPenBytes is what r's pens that no kept row holds yet would add.
func newPenBytes(r *packedRow) int {
	n := 0
	if r.x != nil {
		for _, p := range r.x.pens {
			if p.refs == 0 {
				n += p.bytes()
			}
		}
	}
	return n
}

// dropOldest removes the oldest line.
func (s *Scrollback) dropOldest() {
	s.bytes -= s.rows[s.head].size()
	s.release(&s.rows[s.head])
	s.rows[s.head] = packedRow{}
	s.head++
	if s.head == len(s.rows) {
		s.head = 0
	}
	s.n--
}

// grow makes room for more lines, up to maxLines, putting them in order.
func (s *Scrollback) grow() {
	size := min(max(2*len(s.rows), 1024), s.maxLines)
	s.realloc(size)
}

// realloc moves the lines, oldest first, into new room for size lines.
func (s *Scrollback) realloc(size int) {
	rows := make([]packedRow, size)
	wraps := make([]Wrap, size)
	s.copyOut(rows, wraps)
	s.rows, s.wraps, s.head = rows, wraps, 0
}

// copyOut copies the lines, oldest first, and their wrap states into rows
// and wraps, which have room for them.
func (s *Scrollback) copyOut(rows []packedRow, wraps []Wrap) {
	end := s.head + s.n
	if end <= len(s.rows) {
		copy(rows, s.rows[s.head:end])
		copy(wraps, s.wraps[s.head:end])
		return
	}
	k := copy(rows, s.rows[s.head:])
	copy(rows[k:], s.rows[:end-len(s.rows)])
	copy(wraps, s.wraps[s.head:])
	copy(wraps[k:], s.wraps[:end-len(s.wraps)])
}

// index returns the position in rows of line i, counted from the oldest.
func (s *Scrollback) index(i int) int {
	i += s.head
	if i >= len(s.rows) {
		i -= len(s.rows)
	}
	return i
}

// row returns line i, counted from the oldest, which must exist.
func (s *Scrollback) row(i int) *packedRow {
	return &s.rows[s.index(i)]
}

// SetSink makes Push hand each line to fn instead of keeping a copy of it,
// for a caller that stores scrolled-off lines its own way. fn gets the line
// without its trailing blank cells (a soft-wrapped line keeps them; its wrap
// state is not passed on), and may only read it during the call: the
// cells are the screen's. A nil fn keeps lines in the buffer again.
//
// fn runs while the emulator is writing, so it must not call back into the
// emulator. With a [SafeEmulator], set it through
// [SafeEmulator.SetScrollbackSink] instead.
func (s *Scrollback) SetSink(fn func(uv.Line)) {
	if s != nil {
		s.sink = fn
	}
}

// isBlank reports whether c is a zero cell or equal to [uv.EmptyCell]. It is
// the same as checking c.IsZero() || c.Equal(&uv.EmptyCell), without
// comparing colors.
func isBlank(c *uv.Cell) bool {
	switch c.Width {
	case 1:
		if len(c.Content) != 1 || c.Content[0] != ' ' {
			return false
		}
	case 0:
		if len(c.Content) != 0 {
			return false
		}
	default:
		return false
	}
	return c.Style.Fg == nil && c.Style.Bg == nil && c.Style.UnderlineColor == nil &&
		c.Style.Attrs == 0 && c.Style.Underline == uv.UnderlineNone &&
		len(c.Link.URL) == 0 && len(c.Link.Params) == 0
}

// PushN adds n lines from the buffer starting at line y to the scrollback.
func (s *Scrollback) PushN(buf *uv.RenderBuffer, y, n int) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			s.Push(line)
		}
	}
}

// Len returns the number of lines in the scrollback buffer.
func (s *Scrollback) Len() int {
	if s == nil {
		return 0
	}
	return s.n
}

// MaxLines returns the maximum number of lines the scrollback buffer can hold.
func (s *Scrollback) MaxLines() int {
	if s == nil {
		return 0
	}
	return s.maxLines
}

// SetMaxLines sets the maximum number of lines in the scrollback buffer.
// If the current number of lines exceeds the new maximum, oldest lines are removed.
func (s *Scrollback) SetMaxLines(maxLines int) {
	if s == nil || maxLines <= 0 {
		return
	}
	s.maxLines = maxLines
	s.trim()
}

// Bytes returns the memory the lines take, as the byte limit counts it
// (nemo patch).
func (s *Scrollback) Bytes() int {
	if s == nil {
		return 0
	}
	return s.bytes
}

// MaxBytes returns the limit on the memory the lines take (nemo patch).
func (s *Scrollback) MaxBytes() int {
	if s == nil {
		return 0
	}
	return s.maxBytes
}

// SetMaxBytes limits the memory the lines take, their text, cell widths and
// styles together with a header for each (nemo patch). Past it the oldest
// lines are removed, as when there are more than MaxLines. The default is
// DefaultScrollbackBytes. A limit of 0 or less is ignored.
func (s *Scrollback) SetMaxBytes(maxBytes int) {
	if s == nil || maxBytes <= 0 {
		return
	}
	s.maxBytes = maxBytes
	s.trim()
}

// trim drops the oldest lines past the limits, and lets go of room beyond
// maxLines.
func (s *Scrollback) trim() {
	for s.n > s.maxLines || (s.n > 0 && s.bytes > s.maxBytes) {
		s.dropOldest()
	}
	if len(s.rows) > s.maxLines {
		s.realloc(s.n)
	}
}

// setLines replaces the contents with lines, oldest first, and their wrap
// states, keeping only the newest that fit the limits.
func (s *Scrollback) setLines(lines []uv.Line, wraps []Wrap) {
	if len(lines) > s.maxLines {
		drop := len(lines) - s.maxLines
		lines, wraps = lines[drop:], wraps[drop:]
	}
	rows := make([]packedRow, len(lines))
	for i, l := range lines {
		rows[i] = s.pk.pack(l)
	}
	s.setRows(rows, append([]Wrap(nil), wraps...))
}

// setRows replaces the contents with rows, oldest first, and their wrap
// states, keeping only the newest that fit the limits. The buffer takes
// both slices over.
func (s *Scrollback) setRows(rows []packedRow, wraps []Wrap) {
	if len(rows) > s.maxLines {
		drop := len(rows) - s.maxLines
		rows, wraps = rows[drop:], wraps[drop:]
	}
	// The new rows take their pens before the old ones let theirs go, so
	// a pen both hold is never counted out and in again.
	for i := range rows {
		s.hold(&rows[i])
	}
	for i := 0; i < s.n; i++ {
		s.release(&s.rows[s.index(i)])
	}
	s.rows, s.wraps, s.head, s.n = rows, wraps, 0, len(rows)
	s.bytes = s.penBytes
	for i := range rows {
		s.bytes += rows[i].size()
	}
	s.trim()
}

// ScrollbackSnapshot is the scrollback's lines at some point (nemo patch). It
// shares their packed form with the scrollback, which never changes a line
// once added, so it may be read while the emulator goes on, without its
// lock. Each line is unpacked when it is read.
type ScrollbackSnapshot struct {
	rows  []packedRow
	wraps []Wrap
}

// Snapshot returns the lines, oldest first, and their wrap states (nemo
// patch). It copies a header for each line, not the lines' contents.
func (s *Scrollback) Snapshot() *ScrollbackSnapshot {
	if s == nil {
		return &ScrollbackSnapshot{}
	}
	snap := &ScrollbackSnapshot{rows: make([]packedRow, s.n), wraps: make([]Wrap, s.n)}
	s.copyOut(snap.rows, snap.wraps)
	return snap
}

// Len returns the number of lines.
func (v *ScrollbackSnapshot) Len() int { return len(v.rows) }

// Wrap returns how line i continues onto the next one.
func (v *ScrollbackSnapshot) Wrap(i int) Wrap { return v.wraps[i] }

// LineLen returns the number of cells of line i.
func (v *ScrollbackSnapshot) LineLen(i int) int { return v.rows[i].len() }

// Text returns the text of line i when every cell of it holds one byte and
// is one column wide (ok); styled reports whether some cell has a style or
// a hyperlink, which the text does not hold. The text has one byte per
// cell: a NUL for an empty cell (a space that is not text), a space for a
// printed space (IsText), and the content of any other cell. It lets a
// reader skip unpacking the cells of most lines.
func (v *ScrollbackSnapshot) Text(i int) (text string, styled, ok bool) {
	r := &v.rows[i]
	switch {
	case r.x == nil:
		return r.text, false, true
	case r.x.cells == nil && r.x.meta == nil:
		return r.text, true, true
	}
	return "", false, false
}

// AppendLine appends the cells of line i to dst and returns it.
func (v *ScrollbackSnapshot) AppendLine(dst uv.Line, i int) uv.Line {
	return v.rows[i].appendTo(dst)
}

// Line returns the cells of line i, which the caller owns.
func (v *ScrollbackSnapshot) Line(i int) uv.Line {
	return v.rows[i].appendTo(make(uv.Line, 0, v.rows[i].len()))
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
//
// The line is unpacked into new memory, which the caller owns (nemo patch).
func (s *Scrollback) Line(index int) uv.Line {
	if s == nil || index < 0 || index >= s.n {
		return nil
	}
	r := s.row(index)
	return r.appendTo(make(uv.Line, 0, r.len()))
}

// Wrap returns how the line at the given index continues onto the next one:
// [NoWrap] for an out-of-bounds index. Index 0 is the oldest line.
func (s *Scrollback) Wrap(index int) Wrap {
	if s == nil || index < 0 || index >= s.n {
		return NoWrap
	}
	return s.wraps[s.index(index)]
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
//
// Every line is unpacked into new memory, which the caller owns (nemo
// patch): for a long scrollback, read the lines one at a time instead.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil {
		return nil
	}
	lines := make([]uv.Line, s.n)
	for i := range lines {
		lines[i] = s.Line(i)
	}
	return lines
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	// The room stays allocated; the lines are let go.
	for i := 0; i < s.n; i++ {
		s.release(&s.rows[s.index(i)])
	}
	clear(s.rows)
	s.head, s.n, s.bytes, s.penBytes = 0, 0, 0, 0
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
//
// The cell is a copy (nemo patch).
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	if s == nil || y < 0 || y >= s.n {
		return nil
	}
	r := s.row(y)
	if x < 0 || x >= r.len() {
		return nil
	}
	c := r.cellAt(x)
	return &c
}
