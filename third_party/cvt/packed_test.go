package cvt

// The nemo authors (2026): packed rows give back exactly the cells they were
// made from.

import (
	"image/color"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// checkRoundTrip packs cells and checks every way of reading them back.
func checkRoundTrip(t *testing.T, pk *packer, cells []uv.Cell) packedRow {
	t.Helper()
	r := pk.pack(cells)
	if r.len() != len(cells) {
		t.Fatalf("len = %d, want %d", r.len(), len(cells))
	}
	got := r.appendTo(nil)
	if len(cells) == 0 {
		if len(got) != 0 {
			t.Fatalf("empty row unpacked to %d cells", len(got))
		}
		return r
	}
	if !reflect.DeepEqual(got, uv.Line(cells)) {
		for i := range cells {
			if !reflect.DeepEqual(got[i], cells[i]) {
				t.Fatalf("cell %d = %#v, want %#v", i, got[i], cells[i])
			}
		}
		t.Fatalf("unpacked %#v, want %#v", got, cells)
	}
	blank := true
	for i := range cells {
		if c := r.cellAt(i); !reflect.DeepEqual(c, cells[i]) {
			t.Fatalf("cellAt(%d) = %#v, want %#v", i, c, cells[i])
		}
		blank = blank && isBlank(&cells[i])
	}
	if r.lastBlank() != isBlank(&cells[len(cells)-1]) {
		t.Fatalf("lastBlank = %v", r.lastBlank())
	}
	if r.isBlankText() != blank {
		t.Fatalf("isBlankText = %v, want %v", r.isBlankText(), blank)
	}
	return r
}

func textCells(s string) []uv.Cell {
	var cells []uv.Cell
	for _, r := range s {
		c := uv.Cell{Content: string(r), Width: 1}
		markText(&c, uv.Link{})
		cells = append(cells, c)
	}
	return cells
}

func TestPackRoundTrip(t *testing.T) {
	red := uv.Style{Fg: ansi.BasicColor(1)}
	full := uv.Style{
		Fg:             ansi.IndexedColor(200),
		Bg:             color.RGBA{1, 2, 3, 255},
		UnderlineColor: ansi.BasicColor(9),
		Underline:      uv.UnderlineCurly,
		Attrs:          uv.AttrBold | uv.AttrItalic | uv.AttrFaint | uv.AttrBlink | uv.AttrRapidBlink | uv.AttrReverse | uv.AttrConceal | uv.AttrStrikethrough,
	}
	link := uv.Link{URL: "http://x", Params: "id=1"}
	styled := func(cells []uv.Cell, s uv.Style) []uv.Cell {
		for i := range cells {
			cells[i].Style = s
		}
		return cells
	}
	for _, tc := range []struct {
		name       string
		cells      []uv.Cell
		plain, raw bool
	}{
		{"empty", nil, true, false},
		{"ascii", textCells("hello, world"), true, false},
		{"printed and empty spaces", append(append(textCells("a b"), uv.EmptyCell, uv.EmptyCell), textCells("c ")...), true, false},
		{"only blanks", []uv.Cell{uv.EmptyCell, uv.EmptyCell}, true, false},
		{"zero cells", []uv.Cell{{}, textCells("x")[0], {}}, false, false},
		{"wide", []uv.Cell{{Content: "界", Width: 2}, {}, {Content: "a", Width: 1}, {Content: "日", Width: 2}, {}}, false, false},
		{"graphemes", []uv.Cell{{Content: "é", Width: 1}, {Content: "👍🏽", Width: 2}, {}, {Content: "🇪🇸", Width: 2}, {}}, false, false},
		{"widths", []uv.Cell{{Content: "a", Width: 0}, {Content: "b", Width: 3}, {Content: "", Width: 1}, {Content: " ", Width: 2}}, false, false},
		{"one style", styled(textCells("red text"), red), false, false},
		{"every style field", styled(textCells("x y"), full), false, false},
		{"styled blanks", styled([]uv.Cell{uv.EmptyCell, uv.EmptyCell}, uv.Style{Bg: ansi.BasicColor(4)}), false, false},
		{"style runs", append(append(styled(textCells("ab"), red), textCells(" c ")...), styled(textCells("de"), full)...), false, false},
		{"links", []uv.Cell{{Content: "l", Width: 1, Link: link}, {Content: " ", Width: 1, Link: link}, {Content: "k", Width: 1, Link: uv.Link{URL: "u"}}, textCells(" ")[0]}, false, false},
		{"marked non-space", []uv.Cell{{Content: "x", Width: 1, Link: textLink}}, false, false},
		// Rows kept as cells.
		{"long grapheme", []uv.Cell{{Content: strings.Repeat("é", 40), Width: 1}}, false, true},
		{"wide width", []uv.Cell{{Content: "a", Width: 4}}, false, true},
		{"negative width", []uv.Cell{{Content: "a", Width: -1}}, false, true},
		{"nul", []uv.Cell{{Content: "\x00", Width: 1}}, false, true},
		{"space with params only", []uv.Cell{{Content: " ", Width: 1, Link: uv.Link{Params: "id=2"}}}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pk packer
			r := checkRoundTrip(t, &pk, tc.cells)
			if (r.x == nil) != tc.plain || (r.x != nil && r.x.cells != nil) != tc.raw {
				t.Fatalf("plain = %v, raw = %v, want %v, %v", r.x == nil, r.x != nil && r.x.cells != nil, tc.plain, tc.raw)
			}
		})
	}
}

func TestPackLongRow(t *testing.T) {
	var pk packer
	cells := textCells(strings.Repeat("a", maxPackedCells+1))
	cells[3].Style.Fg = ansi.BasicColor(2)
	r := checkRoundTrip(t, &pk, cells)
	if r.x == nil || r.x.cells == nil {
		t.Fatal("expected a row too long for runs to be kept as cells")
	}
	// A plain row has no limit.
	r = checkRoundTrip(t, &pk, textCells(strings.Repeat("b", maxPackedCells+1)))
	if r.x != nil {
		t.Fatal("expected a long plain row to be plain")
	}
}

// A plain row costs its text and a header; rows with the same styles share
// them.
func TestPackSize(t *testing.T) {
	var pk packer
	line := textCells(strings.Repeat("x", 76))
	r := pk.pack(line)
	if got, want := r.size(), 76+int(unsafe.Sizeof(packedRow{})); got != want {
		t.Fatalf("plain row size %d, want %d", got, want)
	}
	red, blue := uv.Style{Fg: ansi.BasicColor(1)}, uv.Style{Fg: ansi.BasicColor(4)}
	row := func() []uv.Cell {
		cells := textCells("aa bb cc")
		for i := range cells {
			if i%3 == 0 {
				cells[i].Style = red
			} else if i%3 == 1 {
				cells[i].Style = blue
			}
		}
		return cells
	}
	a, b := pk.pack(row()), pk.pack(row())
	if len(a.x.pens) != 2 || &a.x.pens[0] != &b.x.pens[0] {
		t.Fatalf("rows with the same styles do not share their pens: %d pens", len(a.x.pens))
	}
	// Forgetting the pens keeps the rows whole.
	for i := range maxPens + 10 {
		cells := textCells("z")
		cells[0].Style.Fg = ansi.TrueColor(uint32(i))
		checkRoundTrip(t, &pk, cells)
	}
	if len(pk.known) > maxPens {
		t.Fatalf("packer knows %d pens", len(pk.known))
	}
	checkRoundTrip(t, &pk, row())
	if got := a.appendTo(nil); !reflect.DeepEqual(got, uv.Line(row())) {
		t.Fatal("an old row changed")
	}
}

// fuzzCells makes a row out of data: each byte picks a cell's content,
// width, style and hyperlink.
func fuzzCells(data []byte) []uv.Cell {
	contents := []string{"a", " ", " ", "", "界", "é", "👍🏽", "\x00", "~", strings.Repeat("é", 33), "\xff"}
	styles := []uv.Style{{}, {}, {Fg: ansi.BasicColor(1)}, {Bg: ansi.IndexedColor(100), Attrs: uv.AttrBold},
		{UnderlineColor: color.RGBA{9, 8, 7, 255}, Underline: uv.UnderlineDouble}, {Fg: ansi.TrueColor(0x123456), Attrs: uv.AttrReverse}}
	links := []uv.Link{{}, {}, textLink, {URL: "http://a"}, {URL: "http://b", Params: "id=x"}, {Params: "id=y"}}
	var cells []uv.Cell
	for i := 0; i+1 < len(data); i += 2 {
		a, b := data[i], data[i+1]
		cells = append(cells, uv.Cell{
			Content: contents[int(a)%len(contents)],
			Width:   int(a/16)%5 - 1 + int(b>>7),
			Style:   styles[int(b)%len(styles)],
			Link:    links[int(b/8)%len(links)],
		})
	}
	return cells
}

// FuzzPackRoundTrip packs random rows, which must unpack to the same cells.
func FuzzPackRoundTrip(f *testing.F) {
	f.Add([]byte("hello world"))
	f.Add([]byte{0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 0x80, 0x81, 0xff, 0x40})
	var pk packer
	f.Fuzz(func(t *testing.T, data []byte) {
		checkRoundTrip(t, &pk, fuzzCells(data))
	})
}

// covers: TERM-VT-001
func TestScrollbackByteLimit(t *testing.T) {
	sb := NewScrollback(1000)
	if sb.MaxBytes() != DefaultScrollbackBytes {
		t.Fatalf("default byte limit %d", sb.MaxBytes())
	}
	line := testLine(strings.Repeat("x", 100), 100)
	per := (&packedRow{text: strings.Repeat("x", 100)}).size()
	sb.SetMaxBytes(10 * per)
	for i := range 50 {
		l := slicesClone(line)
		l[0].Content = string(rune('a' + i%26))
		sb.Push(l)
		if sb.Bytes() > sb.MaxBytes() {
			t.Fatalf("after %d lines: %d bytes, limit %d", i+1, sb.Bytes(), sb.MaxBytes())
		}
	}
	if sb.Len() != 10 || lineText(sb.Line(9))[0] != 'a'+49%26 {
		t.Fatalf("kept %d lines, newest %q", sb.Len(), lineText(sb.Line(9))[:1])
	}
	// Lowering the limit drops the oldest lines; a line larger than the
	// limit is still kept alone.
	sb.SetMaxBytes(3 * per)
	if sb.Len() != 3 || sb.Bytes() != 3*per {
		t.Fatalf("after lowering the limit: %d lines, %d bytes", sb.Len(), sb.Bytes())
	}
	sb.Push(testLine(strings.Repeat("y", 400), 400))
	if sb.Len() != 1 || len(sb.Line(0)) != 400 {
		t.Fatalf("a large line: %d lines", sb.Len())
	}
	sb.Clear()
	if sb.Len() != 0 || sb.Bytes() != 0 {
		t.Fatalf("after clearing: %d lines, %d bytes", sb.Len(), sb.Bytes())
	}
}

func slicesClone(l uv.Line) uv.Line { return append(uv.Line(nil), l...) }
