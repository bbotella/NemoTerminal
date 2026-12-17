package cvt

// Modified by the nemo authors (2026): see the patch notes in wrap.go.

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// Scrollback represents a scrollback buffer that stores lines scrolled off the screen.
//
// It is a ring buffer: once full, each new line replaces the oldest one in
// place, so adding a line costs the same however many lines are kept.
type Scrollback struct {
	// lines holds the lines, oldest at head once the buffer is full. Until
	// then head is 0 and new lines are appended.
	lines []uv.Line
	// wraps holds, at the same index as lines, how each line continues
	// onto the next one (nemo patch: soft-wrap tracking).
	wraps    []Wrap
	head     int
	maxLines int
	sink     func(uv.Line)
	// fresh counts the replacements of the oldest line still to be made
	// with a new copy rather than in place, because a [Scrollback.Snapshot]
	// may still read the lines they replace (nemo patch).
	fresh int
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	return &Scrollback{
		lines:    make([]uv.Line, 0, min(maxLines, 1000)), // Pre-allocate reasonable capacity
		maxLines: maxLines,
	}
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

	if len(s.lines) < s.maxLines {
		s.lines = append(s.lines, slices.Clone(line[:n]))
		s.wraps = append(s.wraps, wrap)
		return
	}

	// Replace the oldest line, reusing its memory when it is large enough
	// and no snapshot shares it.
	old := s.lines[s.head]
	if s.fresh > 0 {
		s.fresh--
		old = slices.Clone(line[:n])
	} else if cap(old) >= n {
		old = old[:n]
		copy(old, line[:n])
		// Drop what the rest of the old line referenced.
		clear(old[n:cap(old)])
	} else {
		old = slices.Clone(line[:n])
	}
	s.lines[s.head] = old
	s.wraps[s.head] = wrap
	s.head++
	if s.head == len(s.lines) {
		s.head = 0
	}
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
	return len(s.lines)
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
	s.setLines(s.Lines(), s.orderedWraps())
}

// orderedWraps returns the wrap state of every line, oldest first.
func (s *Scrollback) orderedWraps() []Wrap {
	if s.head == 0 {
		return s.wraps
	}
	wraps := make([]Wrap, 0, len(s.wraps))
	wraps = append(wraps, s.wraps[s.head:]...)
	return append(wraps, s.wraps[:s.head]...)
}

// setLines replaces the contents with lines, oldest first, and their wrap
// states, keeping only the newest maxLines. The buffer takes the lines over.
func (s *Scrollback) setLines(lines []uv.Line, wraps []Wrap) {
	if len(lines) > s.maxLines {
		// Remove oldest lines
		drop := len(lines) - s.maxLines
		lines, wraps = lines[drop:], wraps[drop:]
	}
	// Copy the lines in order into a new buffer, which also lets go of the
	// lines that were removed.
	s.lines = append(make([]uv.Line, 0, max(len(lines), min(s.maxLines, 1000))), lines...)
	s.wraps = append(make([]Wrap, 0, cap(s.lines)), wraps...)
	s.head = 0
	if s.fresh > 0 {
		// The lines may have moved: none is written over in place until
		// each has been replaced once.
		s.fresh = len(s.lines)
	}
}

// Snapshot returns the lines, oldest first, and their wrap states (nemo
// patch). The lines are not copied, but the buffer no longer writes over
// their cells, so the caller may read them after letting go of the lock
// that guards the emulator, while it goes on.
func (s *Scrollback) Snapshot() ([]uv.Line, []Wrap) {
	if s == nil {
		return nil, nil
	}
	lines := s.Lines()
	if s.head == 0 {
		lines = slices.Clone(lines)
	}
	wraps := slices.Clone(s.orderedWraps())
	// The next len(lines) replacements cover every slot once.
	s.fresh = len(s.lines)
	return lines, wraps
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
//
// The line belongs to the scrollback buffer and may be overwritten once
// another line is added.
func (s *Scrollback) Line(index int) uv.Line {
	if s == nil || index < 0 || index >= len(s.lines) {
		return nil
	}
	index += s.head
	if index >= len(s.lines) {
		index -= len(s.lines)
	}
	return s.lines[index]
}

// Wrap returns how the line at the given index continues onto the next one:
// [NoWrap] for an out-of-bounds index. Index 0 is the oldest line.
func (s *Scrollback) Wrap(index int) Wrap {
	if s == nil || index < 0 || index >= len(s.lines) {
		return NoWrap
	}
	index += s.head
	if index >= len(s.lines) {
		index -= len(s.lines)
	}
	return s.wraps[index]
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
//
// The lines belong to the scrollback buffer and may be overwritten once
// another line is added.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil {
		return nil
	}
	if s.head == 0 {
		return s.lines
	}
	lines := make([]uv.Line, 0, len(s.lines))
	lines = append(lines, s.lines[s.head:]...)
	return append(lines, s.lines[:s.head]...)
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	clear(s.lines)
	s.lines = s.lines[:0]
	s.wraps = s.wraps[:0]
	s.head = 0
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	line := s.Line(y)
	if line == nil || x < 0 || x >= len(line) {
		return nil
	}
	return &line[x]
}
