package cvt

// This file was added by the nemo authors (2026); see the patch notes in
// wrap.go. It stores the scrollback's lines compactly: a line kept as
// uv.Cells costs over a hundred bytes per character, almost all of it
// pointers the garbage collector has to scan.

import (
	"slices"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
)

// packedRow is one line of the scrollback in compact form. It never changes
// once made, so a snapshot or a reflow shares it without copying.
//
// text holds the cells' contents one after the other. A cell whose content
// is a single space is stored as a NUL byte when it is empty (nothing was
// printed there, or it was erased) and as a space when a program printed
// it, which is what tells the two apart in a uv.Cell (markText). In a plain
// row, x is nil: every cell holds one byte and is one column wide, with no
// style and no hyperlink, so the row is its text.
type packedRow struct {
	text string
	x    *rowExtra
}

// rowExtra is what a row that is not plain needs besides its text.
type rowExtra struct {
	// meta holds, for each cell, the length of its content in bytes
	// shifted left by two, plus its width (0 to 3). It is nil when every
	// cell holds one byte and is one column wide.
	meta []byte
	// runs lists where the cells' style or hyperlink changes, in column
	// order; the first starts at column 0. A row without a style or
	// hyperlink has none.
	runs []styleRun
	// pens are the runs' styles and hyperlinks. They are shared: between
	// runs of a row, and with other rows (packer.intern).
	pens []*pen
	// cells is a row that cannot be packed (a grapheme of over 63 bytes,
	// a width over 3, a run of more than 65535 cells, a content that is a
	// NUL, or a hyperlink with parameters and no URL on a space), kept as
	// it is. The other fields are then unused.
	cells []uv.Cell
}

// styleRun says that from column start on, cells have pens[pen], or no
// style and no hyperlink when pen is noPen.
type styleRun struct {
	start, pen uint16
}

const noPen = 0xffff

// pen is a style together with a hyperlink. For a printed space without
// a hyperlink, link is empty: the text says it was printed.
type pen struct {
	penKey
	// refs counts the scrollback rows holding the pen, which the
	// scrollback's byte count charges once while any does (see
	// Scrollback.hold). Only the scrollback, under the emulator's lock,
	// touches it.
	refs int32
}

// penKey is what makes pens equal, and the packer's interning key.
type penKey struct {
	style uv.Style
	link  uv.Link
}

// bytes is what a pen takes: itself and its link's text.
func (p *pen) bytes() int {
	return int(unsafe.Sizeof(pen{})) + len(p.link.URL) + len(p.link.Params)
}

const (
	// blankByte stands for an empty cell's space in a row's text.
	blankByte = 0
	// plainMeta is the meta of a cell that holds one byte and is one column
	// wide.
	plainMeta = 1<<2 | 1
	// maxPackedCells is the most cells a packed row may have, so that a
	// run's start fits in 16 bits.
	maxPackedCells = 0xffff
)

// byteStrings holds each one-byte string, so that unpacking a cell of one
// byte does not allocate or keep the row's text alive.
var byteStrings = func() (s [256]string) {
	for i := range s {
		s[i] = string([]byte{byte(i)})
	}
	return s
}()

// textLink is the hyperlink a printed space without a hyperlink carries.
var textLink = uv.Link{Params: textMark}

// len returns the number of cells in the row.
func (r *packedRow) len() int {
	switch {
	case r.x == nil:
		return len(r.text)
	case r.x.cells != nil:
		return len(r.x.cells)
	case r.x.meta != nil:
		return len(r.x.meta)
	}
	return len(r.text)
}

// size is what the row takes, apart from the pens it shares with others
// (counted once each by the scrollback, Scrollback.hold).
//
// size estimates the memory the row takes, its header included. It is what
// the scrollback's byte limit counts.
func (r *packedRow) size() int {
	n := int(unsafe.Sizeof(packedRow{})) + len(r.text)
	if x := r.x; x != nil {
		n += int(unsafe.Sizeof(rowExtra{})) + len(x.meta) + len(x.runs)*int(unsafe.Sizeof(styleRun{})) +
			len(x.pens)*int(unsafe.Sizeof(&pen{}))
		for i := range x.cells {
			c := &x.cells[i]
			n += int(unsafe.Sizeof(uv.Cell{})) + len(c.Content) + len(c.Link.URL) + len(c.Link.Params)
		}
	}
	return n
}

// appendTo appends the row's cells to dst and returns it.
func (r *packedRow) appendTo(dst uv.Line) uv.Line {
	x := r.x
	if x != nil && x.cells != nil {
		return append(dst, x.cells...)
	}
	// The cells are written in place, which saves copying each.
	start, n := len(dst), r.len()
	dst = slices.Grow(dst, n)[:start+n]
	out := dst[start:]
	if x == nil {
		for i := range out {
			setPlainCell(&out[i], r.text[i])
		}
		return dst
	}
	off, run := 0, 0
	var p *pen
	for col := range out {
		for run < len(x.runs) && int(x.runs[run].start) <= col {
			p = x.pen(run)
			run++
		}
		off = x.cell(&out[col], r.text, off, col, p)
	}
	return dst
}

// cellAt returns the cell in column col, which must be in the row.
func (r *packedRow) cellAt(col int) uv.Cell {
	x := r.x
	if x == nil {
		return plainCell(r.text[col])
	}
	if x.cells != nil {
		return x.cells[col]
	}
	off := col
	if x.meta != nil {
		off = 0
		for _, m := range x.meta[:col] {
			off += int(m >> 2)
		}
	}
	var p *pen
	for i := range x.runs {
		if int(x.runs[i].start) > col {
			break
		}
		p = x.pen(i)
	}
	var c uv.Cell
	x.cell(&c, r.text, off, col, p)
	return c
}

// pen returns the pen of run i, nil for no style and no hyperlink.
func (x *rowExtra) pen(i int) *pen {
	if k := x.runs[i].pen; k != noPen {
		return x.pens[k]
	}
	return nil
}

// cell sets c to cell col, whose content starts at offset off of text and
// whose pen is p, and returns the offset of the next cell's content.
func (x *rowExtra) cell(c *uv.Cell, text string, off, col int, p *pen) int {
	n, w := 1, 1
	if x.meta != nil {
		m := x.meta[col]
		n, w = int(m>>2), int(m&3)
	}
	if p != nil {
		c.Style = p.style
		c.Link = p.link
	} else {
		c.Style = uv.Style{}
		c.Link = uv.Link{}
	}
	c.Width = w
	if n == 1 {
		switch b := text[off]; b {
		case blankByte:
			c.Content = " "
		case ' ':
			c.Content = " "
			if c.Link.URL == "" {
				c.Link = textLink
			}
		default:
			c.Content = byteStrings[b]
		}
	} else {
		c.Content = text[off : off+n]
	}
	return off + n
}

// setPlainCell sets c to the cell of a plain row whose text holds b.
func setPlainCell(c *uv.Cell, b byte) {
	c.Style = uv.Style{}
	c.Width = 1
	switch b {
	case blankByte:
		c.Content, c.Link = " ", uv.Link{}
	case ' ':
		c.Content, c.Link = " ", textLink
	default:
		c.Content, c.Link = byteStrings[b], uv.Link{}
	}
}

// plainCell returns the cell of a plain row whose text holds b.
func plainCell(b byte) uv.Cell {
	switch b {
	case blankByte:
		return uv.EmptyCell
	case ' ':
		return uv.Cell{Content: " ", Width: 1, Link: textLink}
	}
	return uv.Cell{Content: byteStrings[b], Width: 1}
}

// lastBlank reports whether the row ends with a blank cell (isBlank).
func (r *packedRow) lastBlank() bool {
	n := r.len()
	if n == 0 {
		return false
	}
	if r.x == nil {
		return r.text[n-1] == blankByte
	}
	c := r.cellAt(n - 1)
	return isBlank(&c)
}

// isBlankText reports whether every cell of the row is blank (isBlank).
func (r *packedRow) isBlankText() bool {
	if r.x == nil {
		for i := 0; i < len(r.text); i++ {
			if r.text[i] != blankByte {
				return false
			}
		}
		return true
	}
	for i := r.len() - 1; i >= 0; i-- {
		if c := r.cellAt(i); !isBlank(&c) {
			return false
		}
	}
	return true
}

// maxPens is the number of pens a packer remembers before it starts over.
const maxPens = 4096

// packer packs rows. It keeps its scratch space between rows, and the pens
// it has made, so that rows with the same styles share them.
type packer struct {
	text  []byte
	meta  []byte
	runs  []styleRun
	pens  []*pen
	known map[penKey]*pen
	// last is the pens of the last row packed with any, which the next row
	// shares when it uses the same ones.
	last []*pen
}

// pack returns cells in packed form.
func (pk *packer) pack(cells []uv.Cell) packedRow {
	// Most rows are plain: try that first.
	text := pk.text[:0]
	i := 0
	for ; i < len(cells); i++ {
		c := &cells[i]
		if c.Width != 1 || len(c.Content) != 1 || c.Style.Fg != nil || c.Style.Bg != nil ||
			c.Style.UnderlineColor != nil || c.Style.Attrs != 0 || c.Style.Underline != uv.UnderlineNone ||
			c.Link.URL != "" {
			break
		}
		b := c.Content[0]
		switch {
		case b == blankByte:
		case b == ' ' && c.Link.Params == "":
			text = append(text, blankByte)
			continue
		case b == ' ' && c.Link.Params == textMark:
			text = append(text, ' ')
			continue
		case c.Link.Params == "":
			text = append(text, b)
			continue
		}
		break
	}
	pk.text = text
	if i == len(cells) {
		return packedRow{text: string(text)}
	}
	return pk.packExtra(cells)
}

// packExtra packs a row that is not plain.
func (pk *packer) packExtra(cells []uv.Cell) packedRow {
	if len(cells) > maxPackedCells {
		return rawRow(cells)
	}
	text, meta, runs, pens := pk.text[:0], pk.meta[:0], pk.runs[:0], pk.pens[:0]
	plain := true
	// The run so far has the style *curStyle and the hyperlink curLink,
	// and pen curIdx.
	curStyle, curLink := &zeroStyle, uv.Link{}
	curIdx := uint16(noPen)
	for i := range cells {
		c := &cells[i]
		n := len(c.Content)
		if uint(c.Width) > 3 {
			return rawRow(cells)
		}
		textSpace := false
		switch {
		case n != 1:
			if n > 63 {
				return rawRow(cells)
			}
			text = append(text, c.Content...)
		case c.Content[0] == blankByte:
			return rawRow(cells)
		case c.Content[0] != ' ':
			text = append(text, c.Content[0])
		case c.Link.URL != "":
			text = append(text, ' ')
		case c.Link.Params == "":
			text = append(text, blankByte)
		case c.Link.Params == textMark:
			text = append(text, ' ')
			textSpace = true
		default:
			return rawRow(cells)
		}
		m := byte(n<<2 | c.Width)
		meta = append(meta, m)
		plain = plain && m == plainMeta
		if textSpace {
			// A printed space: its mark is in the text, not the pen.
			if sameStyle(&c.Style, curStyle) && curLink == (uv.Link{}) {
				continue
			}
			curLink = uv.Link{}
		} else {
			if sameStyle(&c.Style, curStyle) && c.Link == curLink {
				continue
			}
			curLink = c.Link
		}
		curStyle = &c.Style
		idx := uint16(noPen)
		if !sameStyle(curStyle, &zeroStyle) || curLink != (uv.Link{}) {
			idx = pk.penIndex(&pens, curStyle, &curLink)
		}
		if idx != curIdx {
			runs = append(runs, styleRun{start: uint16(i), pen: idx})
			curIdx = idx
		}
	}
	pk.text, pk.meta, pk.runs, pk.pens = text, meta, runs, pens
	x := &rowExtra{}
	if !plain {
		x.meta = clone(meta)
	}
	if len(runs) > 0 {
		x.runs = clone(runs)
		x.pens = pk.share(pens)
	}
	if x.meta == nil && x.runs == nil {
		return packedRow{text: string(text)}
	}
	return packedRow{text: string(text), x: x}
}

// rawRow returns a row kept as its cells.
func rawRow(cells []uv.Cell) packedRow {
	return packedRow{x: &rowExtra{cells: clone(cells)}}
}

// clone returns a copy of s with no spare capacity, or nil when s is
// empty.
func clone[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return append(make([]T, 0, len(s)), s...)
}

// penIndex returns the index in *pens of the pen with style s and
// hyperlink l, adding it if it is not there.
func (pk *packer) penIndex(pens *[]*pen, s *uv.Style, l *uv.Link) uint16 {
	for k, q := range *pens {
		if q.link == *l && sameStyle(&q.style, s) {
			return uint16(k)
		}
	}
	q := pk.find(s, l)
	for k, r := range *pens {
		if r == q {
			return uint16(k)
		}
	}
	*pens = append(*pens, q)
	return uint16(len(*pens) - 1)
}

// find returns the pen with style s and hyperlink l that the last row
// used, or else intern's.
func (pk *packer) find(s *uv.Style, l *uv.Link) *pen {
	for _, q := range pk.last {
		if q.link == *l && sameStyle(&q.style, s) {
			return q
		}
	}
	return pk.intern(penKey{*s, *l})
}

var zeroStyle uv.Style

// sameStyle reads a style's three colors as six words, which needs them to
// be its first fields, in this order: these fail to compile otherwise.
var (
	_ = [1]struct{}{}[unsafe.Offsetof(zeroStyle.Fg)]
	_ = [1]struct{}{}[unsafe.Offsetof(zeroStyle.Bg)-2*unsafe.Sizeof(uintptr(0))]
	_ = [1]struct{}{}[unsafe.Offsetof(zeroStyle.UnderlineColor)-4*unsafe.Sizeof(uintptr(0))]
)

// sameStyle reports whether a and b hold the same colors (the same types
// and pointers) and attributes. It is quicker than ==, which it implies:
// most cells of a run hold the very same colors. Styles that are equal in
// another way only make an extra run or pen.
func sameStyle(a, b *uv.Style) bool {
	x, y := (*[6]unsafe.Pointer)(unsafe.Pointer(a)), (*[6]unsafe.Pointer)(unsafe.Pointer(b))
	return a.Attrs == b.Attrs && a.Underline == b.Underline &&
		x[0] == y[0] && x[1] == y[1] && x[2] == y[2] && x[3] == y[3] && x[4] == y[4] && x[5] == y[5]
}

// intern returns the pen equal to p that the packer knows, adding it if
// there is none. Once the packer knows maxPens pens it forgets them: rows
// keep theirs, and new rows make new ones.
func (pk *packer) intern(k penKey) *pen {
	if q, ok := pk.known[k]; ok {
		return q
	}
	if pk.known == nil || len(pk.known) >= maxPens {
		pk.known = make(map[penKey]*pen)
		pk.last = nil
	}
	q := &pen{penKey: k}
	pk.known[k] = q
	return q
}

// share returns a copy of pens, or the last row's when it holds the same.
func (pk *packer) share(pens []*pen) []*pen {
	if len(pens) == len(pk.last) {
		same := true
		for i := range pens {
			if pens[i] != pk.last[i] {
				same = false
				break
			}
		}
		if same {
			return pk.last
		}
	}
	pk.last = clone(pens)
	return pk.last
}
