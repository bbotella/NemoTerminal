// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/third_party/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// capability is one field of the entry's source.
type capability struct {
	name  string
	kind  byte   // '!' boolean, '#' number, '=' string
	value string // the raw source text after '#' or '='
}

// parseSource reads the terminfo source: comment lines are dropped, fields
// are separated by unescaped commas, the first field holds the names.
func parseSource(t *testing.T, src string) (names []string, caps []capability) {
	t.Helper()
	var body strings.Builder
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "" {
			continue
		}
		body.WriteString(strings.TrimSpace(l))
		body.WriteByte(' ')
	}
	var fields []string
	var cur strings.Builder
	s := body.String()
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			cur.WriteByte(s[i])
			cur.WriteByte(s[i+1])
			i++
		case s[i] == ',':
			fields = append(fields, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(s[i])
		}
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		t.Fatalf("source does not end with a comma: %q", rest)
	}
	if len(fields) == 0 {
		t.Fatal("empty source")
	}
	names = strings.Split(fields[0], "|")
	for _, f := range fields[1:] {
		if i := strings.IndexAny(f, "=#"); i > 0 {
			caps = append(caps, capability{f[:i], f[i], f[i+1:]})
		} else {
			caps = append(caps, capability{f, '!', ""})
		}
	}
	return names, caps
}

// decode turns a parameterless terminfo string into its bytes.
func decode(t *testing.T, s string) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '^' && i+1 < len(s):
			i++
			if s[i] == '?' {
				b.WriteByte(0x7f)
			} else {
				b.WriteByte(s[i] & 0x1f)
			}
		case c == '\\' && i+1 < len(s):
			i++
			switch e := s[i]; e {
			case 'E', 'e':
				b.WriteByte(0x1b)
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 's':
				b.WriteByte(' ')
			case '0', '1', '2', '3':
				n, err := strconv.ParseUint(s[i:i+3], 8, 8)
				if err != nil {
					t.Fatalf("bad octal in %q", s)
				}
				b.WriteByte(byte(n))
				i += 2
			default:
				b.WriteByte(e)
			}
		case c == '%':
			t.Fatalf("decode: %q has parameters", s)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ---- a terminal under test -------------------------------------------------

type term struct {
	e       *cvt.Emulator
	mu      sync.Mutex
	replies bytes.Buffer
	sent    string // every reply read so far
	title   string
	bells   int
}

func newTerm(t *testing.T) *term {
	t.Helper()
	tm := &term{e: cvt.NewEmulator(80, 24)}
	tm.e.SetCallbacks(cvt.Callbacks{
		Title: func(s string) { tm.title = s },
		Bell:  func() { tm.bells++ },
	})
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := tm.e.Read(buf)
			tm.mu.Lock()
			tm.replies.Write(buf[:n])
			tm.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { tm.e.Close() })
	return tm
}

func (tm *term) write(s string) { _, _ = tm.e.WriteString(s) }

// reply waits briefly for what the terminal sent back, and clears it.
func (tm *term) reply() string {
	deadline := time.Now().Add(time.Second)
	for {
		tm.mu.Lock()
		s := tm.replies.String()
		if s != "" || time.Now().After(deadline) {
			tm.replies.Reset()
			tm.sent += s
			tm.mu.Unlock()
			return s
		}
		tm.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
}

func (tm *term) line(y int) string {
	var b strings.Builder
	for x := 0; x < tm.e.Width(); x++ {
		c := tm.e.CellAt(x, y)
		if c == nil || c.Content == "" {
			b.WriteByte(' ')
		} else {
			b.WriteString(c.Content)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func (tm *term) at() (int, int) { p := tm.e.CursorPosition(); return p.X, p.Y }

func (tm *term) style(x, y int) uv.Style { return tm.e.CellAt(x, y).Style }

func (tm *term) mode(m ansi.Mode) bool { set, _ := tm.e.ModeState(m); return set }

func fill(tm *term) {
	for y := 0; y < 24; y++ {
		tm.write(fmt.Sprintf("\x1b[%d;1H%c%s", y+1, 'A'+y, strings.Repeat(".", 9)))
	}
}

func penZero(tm *term) bool { p := tm.e.CursorPen(); return p.IsZero() }

func rgbOf(c color.Color) [3]uint8 {
	if c == nil {
		return [3]uint8{}
	}
	r, g, b, _ := c.RGBA()
	return [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
}

// ---- checks ----------------------------------------------------------------

// outputCheck is a capability a program sends: seq is its expansion with
// args (checked against tput when it is available), and check looks at
// the engine's state afterwards.
type outputCheck struct {
	args  []string
	seq   string
	check func(t *testing.T, tm *term)
	// sent marks a capability that describes what the terminal sends
	// rather than what it receives; the check then compares the reply.
	sent bool
}

func want(t *testing.T, what string, got, exp any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(exp) {
		t.Errorf("%s = %v, want %v", what, got, exp)
	}
}

func cursorAt(x, y int) func(t *testing.T, tm *term) {
	return func(t *testing.T, tm *term) {
		t.Helper()
		gx, gy := tm.at()
		want(t, "cursor", fmt.Sprint(gx, ",", gy), fmt.Sprint(x, ",", y))
	}
}

func attr(bit uint8, on bool) func(t *testing.T, tm *term) {
	return func(t *testing.T, tm *term) {
		t.Helper()
		want(t, "attribute", tm.e.CursorPen().Attrs&bit != 0, on)
	}
}

// consumed checks that a sequence the server acts on (not the engine)
// leaves the screen alone.
func consumed(t *testing.T, tm *term) {
	t.Helper()
	want(t, "screen", tm.line(0), "")
	want(t, "cursor", fmt.Sprint(tm.at()), "0 0")
}

var outputChecks = map[string]outputCheck{
	// Booleans and numbers.
	"am": {seq: strings.Repeat("a", 81), check: func(t *testing.T, tm *term) { want(t, "line 1", tm.line(1), "a") }},
	"bce": {seq: "\x1b[41m\x1b[2J", check: func(t *testing.T, tm *term) {
		want(t, "erased cell has the background", tm.style(5, 5).Bg != nil, true)
	}},
	"xenl": {seq: strings.Repeat("a", 80) + "\r\nb", check: func(t *testing.T, tm *term) { want(t, "line 1", tm.line(1), "b") }},
	"msgr": {seq: "\x1b[7mA\x1b[5;5HB", check: func(t *testing.T, tm *term) {
		want(t, "still reverse after moving", tm.style(4, 4).Attrs&uv.AttrReverse != 0, true)
	}},
	"it":     {seq: "\t", check: cursorAt(8, 0)},
	"cols":   {check: func(t *testing.T, tm *term) { want(t, "width", tm.e.Width(), 80) }},
	"lines":  {check: func(t *testing.T, tm *term) { want(t, "height", tm.e.Height(), 24) }},
	"colors": {seq: "\x1b[38;5;255m", check: func(t *testing.T, tm *term) { want(t, "fg", tm.e.CursorPen().Fg, ansi.IndexedColor(255)) }},
	"hs":     {seq: "\x1b]2;status\x07", check: func(t *testing.T, tm *term) { want(t, "title", tm.title, "status") }},
	"XT":     {seq: "\x1b]2;title\x07", check: func(t *testing.T, tm *term) { want(t, "title", tm.title, "title") }},
	"AX": {seq: "\x1b[31m\x1b[39m", check: func(t *testing.T, tm *term) {
		want(t, "fg reset", tm.e.CursorPen().Fg == nil, true)
	}},
	"Tc": {seq: "\x1b[38;2;1;2;3m", check: func(t *testing.T, tm *term) { want(t, "fg", rgbOf(tm.e.CursorPen().Fg), [3]uint8{1, 2, 3}) }},
	"Su": {seq: "\x1b[4:3m", check: func(t *testing.T, tm *term) { want(t, "underline", tm.e.CursorPen().Underline, uv.UnderlineCurly) }},

	// Cursor motion.
	"cr":   {seq: "abc\r", check: cursorAt(0, 0)},
	"cub":  {args: []string{"2"}, seq: "abc\x1b[2D", check: cursorAt(1, 0)},
	"cub1": {seq: "abc\b", check: cursorAt(2, 0)},
	"cud":  {args: []string{"3"}, seq: "\x1b[3B", check: cursorAt(0, 3)},
	"cud1": {seq: "\n", check: cursorAt(0, 1)},
	"cuf":  {args: []string{"4"}, seq: "\x1b[4C", check: cursorAt(4, 0)},
	"cuf1": {seq: "\x1b[C", check: cursorAt(1, 0)},
	"cup":  {args: []string{"4", "9"}, seq: "\x1b[5;10H", check: cursorAt(9, 4)},
	"cuu":  {args: []string{"2"}, seq: "\x1b[5;1H\x1b[2A", check: cursorAt(0, 2)},
	"cuu1": {seq: "\x1b[5;1H\x1b[A", check: cursorAt(0, 3)},
	"home": {seq: "\x1b[5;5H\x1b[H", check: cursorAt(0, 0)},
	"hpa":  {args: []string{"6"}, seq: "\x1b[7G", check: cursorAt(6, 0)},
	"vpa":  {args: []string{"6"}, seq: "\x1b[7d", check: cursorAt(0, 6)},
	"ht":   {seq: "a\t", check: cursorAt(8, 0)},
	"cbt":  {seq: "\x1b[1;12H\x1b[Z", check: cursorAt(8, 0)},
	"ind":  {seq: "\n", check: cursorAt(0, 1)},
	"sc":   {seq: "\x1b[3;4H\x1b7\x1b[H\x1b8", check: cursorAt(3, 2)},
	"rc":   {seq: "\x1b[3;4H\x1b7\x1b[10;10H\x1b8", check: cursorAt(3, 2)},
	"u7":   {seq: "\x1b[3;4H\x1b[6n", check: func(t *testing.T, tm *term) { want(t, "reply", tm.reply(), "\x1b[3;4R") }},
	"u6": {sent: true, seq: "\x1b[6n", check: func(t *testing.T, tm *term) {
		// u6 is the reply's format: row and column, one-based.
		want(t, "reply", tm.reply(), "\x1b[1;1R")
	}},
	"u9": {seq: "\x1b[c", check: func(t *testing.T, tm *term) { want(t, "reply", tm.reply(), "\x1b[?62;1;6;22c") }},
	"u8": {sent: true, seq: "\x1b[c", check: func(t *testing.T, tm *term) { want(t, "reply", tm.reply(), "\x1b[?62;1;6;22c") }},
	"RV": {seq: "\x1b[>c", check: func(t *testing.T, tm *term) {
		if r := tm.reply(); !strings.HasPrefix(r, "\x1b[>") || !strings.HasSuffix(r, "c") {
			t.Errorf("secondary device attributes reply %q", r)
		}
	}},

	// Editing and erasing, on a screen whose rows read "A.........", "B..."...
	"clear": {seq: "\x1b[H\x1b[2J", check: func(t *testing.T, tm *term) { want(t, "row 3", tm.line(3), ""); cursorAt(0, 0)(t, tm) }},
	"ed":    {seq: "\x1b[3;3H\x1b[J", check: func(t *testing.T, tm *term) { want(t, "rows", tm.line(2)+"|"+tm.line(3), "C.|") }},
	"el":    {seq: "\x1b[1;4H\x1b[K", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "A..") }},
	"el1":   {seq: "\x1b[1;4H\x1b[1K", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "    ......") }},
	"ech":   {args: []string{"3"}, seq: "\x1b[1;2H\x1b[3X", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "A   ......") }},
	"dch":   {args: []string{"2"}, seq: "\x1b[1;1H\x1b[2P", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "........") }},
	"dch1":  {seq: "\x1b[1;1H\x1b[P", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), ".........") }},
	"ich":   {args: []string{"2"}, seq: "\x1b[1;1H\x1b[2@", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "  A.........") }},
	"ich1":  {seq: "\x1b[1;1H\x1b[@", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), " A.........") }},
	"il":    {args: []string{"2"}, seq: "\x1b[1;1H\x1b[2L", check: func(t *testing.T, tm *term) { want(t, "row 2", tm.line(2), "A.........") }},
	"il1":   {seq: "\x1b[1;1H\x1b[L", check: func(t *testing.T, tm *term) { want(t, "row 1", tm.line(1), "A.........") }},
	"dl":    {args: []string{"2"}, seq: "\x1b[1;1H\x1b[2M", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "C.........") }},
	"dl1":   {seq: "\x1b[1;1H\x1b[M", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "B.........") }},
	"indn":  {args: []string{"2"}, seq: "\x1b[2S", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "C.........") }},
	"rin":   {args: []string{"2"}, seq: "\x1b[2T", check: func(t *testing.T, tm *term) { want(t, "row 2", tm.line(2), "A.........") }},
	"ri":    {seq: "\x1b[1;1H\x1bM", check: func(t *testing.T, tm *term) { want(t, "row 1", tm.line(1), "A.........") }},
	"csr": {args: []string{"2", "5"}, seq: "\x1b[3;6r", check: func(t *testing.T, tm *term) {
		top, bottom := tm.e.ScrollRegion()
		want(t, "region", fmt.Sprint(top, bottom), "2 5")
	}},
	"rep": {args: []string{"120", "4"}, seq: "\x1b[2Jx\x1b[3b", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "xxxx") }},
	"E3": {seq: strings.Repeat("\n", 30) + "\x1b[3J", check: func(t *testing.T, tm *term) {
		want(t, "scrollback lines", tm.e.ScrollbackLen(), 0)
	}},

	// Attributes and colours.
	"bold":  {seq: "\x1b[1m", check: attr(uv.AttrBold, true)},
	"dim":   {seq: "\x1b[2m", check: attr(uv.AttrFaint, true)},
	"sitm":  {seq: "\x1b[3m", check: attr(uv.AttrItalic, true)},
	"ritm":  {seq: "\x1b[3m\x1b[23m", check: attr(uv.AttrItalic, false)},
	"blink": {seq: "\x1b[5m", check: attr(uv.AttrBlink, true)},
	"rev":   {seq: "\x1b[7m", check: attr(uv.AttrReverse, true)},
	"smso":  {seq: "\x1b[7m", check: attr(uv.AttrReverse, true)},
	"rmso":  {seq: "\x1b[7m\x1b[27m", check: attr(uv.AttrReverse, false)},
	"invis": {seq: "\x1b[8m", check: attr(uv.AttrConceal, true)},
	"smxx":  {seq: "\x1b[9m", check: attr(uv.AttrStrikethrough, true)},
	"rmxx":  {seq: "\x1b[9m\x1b[29m", check: attr(uv.AttrStrikethrough, false)},
	"smul":  {seq: "\x1b[4m", check: func(t *testing.T, tm *term) { want(t, "underline", tm.e.CursorPen().Underline, uv.UnderlineSingle) }},
	"rmul":  {seq: "\x1b[4m\x1b[24m", check: func(t *testing.T, tm *term) { want(t, "underline", tm.e.CursorPen().Underline, uv.UnderlineNone) }},
	"Smulx": {args: []string{"3"}, seq: "\x1b[4:3m", check: func(t *testing.T, tm *term) { want(t, "underline", tm.e.CursorPen().Underline, uv.UnderlineCurly) }},
	"Setulc": {args: []string{"16711935"}, seq: "\x1b[58:2::255:0:255m", check: func(t *testing.T, tm *term) {
		want(t, "underline colour", rgbOf(tm.e.CursorPen().UnderlineColor), [3]uint8{255, 0, 255})
	}},
	"setaf": {args: []string{"200"}, seq: "\x1b[38;5;200m", check: func(t *testing.T, tm *term) { want(t, "fg", tm.e.CursorPen().Fg, ansi.IndexedColor(200)) }},
	"setab": {args: []string{"9"}, seq: "\x1b[101m", check: func(t *testing.T, tm *term) { want(t, "bg", tm.e.CursorPen().Bg, ansi.BrightRed) }},
	"setrgbf": {args: []string{"10", "20", "30"}, seq: "\x1b[38;2;10;20;30m", check: func(t *testing.T, tm *term) {
		want(t, "fg", rgbOf(tm.e.CursorPen().Fg), [3]uint8{10, 20, 30})
	}},
	"setrgbb": {args: []string{"10", "20", "30"}, seq: "\x1b[48;2;10;20;30m", check: func(t *testing.T, tm *term) {
		want(t, "bg", rgbOf(tm.e.CursorPen().Bg), [3]uint8{10, 20, 30})
	}},
	"op": {seq: "\x1b[31;42m\x1b[39;49m", check: func(t *testing.T, tm *term) {
		want(t, "default colours", tm.e.CursorPen().Fg == nil && tm.e.CursorPen().Bg == nil, true)
	}},
	"sgr0": {seq: "\x1b[1;4;7m\x1b(0\x1b(B\x1b[m", check: func(t *testing.T, tm *term) {
		want(t, "pen reset", penZero(tm), true)
		tm.write("q")
		want(t, "ASCII again", tm.line(0), "q")
	}},
	// sgr with standout and underline (p1, p2) and the line-drawing set (p9).
	"sgr": {args: []string{"1", "1", "0", "0", "0", "0", "0", "0", "1"}, seq: "\x1b(0\x1b[0;4;7m", check: func(t *testing.T, tm *term) {
		p := tm.e.CursorPen()
		want(t, "reverse and underline", p.Attrs&uv.AttrReverse != 0 && p.Underline == uv.UnderlineSingle, true)
		tm.write("q")
		want(t, "line drawing", tm.line(0), "─")
	}},

	// Line drawing: every character acsc maps is drawn as a glyph.
	"acsc": {check: func(t *testing.T, tm *term) {
		tm.write("\x1b(0")
		_, caps := parseSource(t, Source())
		for _, c := range caps {
			if c.name != "acsc" {
				continue
			}
			for i := 1; i < len(c.value); i += 2 {
				tm.write("\r" + string(c.value[i]))
				if g := tm.line(0); g == string(c.value[i]) {
					t.Errorf("%q is not translated in the line-drawing set", c.value[i])
				}
			}
		}
	}},
	"smacs": {seq: "\x1b(0q", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "─") }},
	"rmacs": {seq: "\x1b(0\x1b(Bq", check: func(t *testing.T, tm *term) { want(t, "row 0", tm.line(0), "q") }},

	// Palette.
	"ccc":   {}, // with initc and oc, checked through internal/vt below
	"initc": {args: []string{"1", "1000", "0", "500"}, seq: "\x1b]4;1;rgb:FF/00/7F\x1b\\"},
	"oc":    {seq: "\x1b]104\x07"},

	// Screen modes and the cursor.
	"smcup": {seq: "\x1b[?1049h", check: func(t *testing.T, tm *term) { want(t, "alternate screen", tm.e.IsAltScreen(), true) }},
	"rmcup": {seq: "\x1b[?1049h\x1b[?1049l", check: func(t *testing.T, tm *term) { want(t, "alternate screen", tm.e.IsAltScreen(), false) }},
	"smam":  {seq: "\x1b[?7l\x1b[?7h", check: func(t *testing.T, tm *term) { want(t, "autowrap", tm.mode(ansi.ModeAutoWrap), true) }},
	"rmam":  {seq: "\x1b[?7l", check: func(t *testing.T, tm *term) { want(t, "autowrap", tm.mode(ansi.ModeAutoWrap), false) }},
	"civis": {seq: "\x1b[?25l", check: func(t *testing.T, tm *term) { want(t, "hidden", tm.e.CursorHidden(), true) }},
	"cnorm": {seq: "\x1b[?25l\x1b[?25h", check: func(t *testing.T, tm *term) { want(t, "hidden", tm.e.CursorHidden(), false) }},
	"Ss": {args: []string{"5"}, seq: "\x1b[5 q", check: func(t *testing.T, tm *term) {
		s, blink := tm.e.CursorStyle()
		want(t, "cursor", fmt.Sprint(s, blink), fmt.Sprint(cvt.CursorBar, true))
	}},
	"Se": {seq: "\x1b[5 q\x1b[0 q", check: func(t *testing.T, tm *term) {
		s, _ := tm.e.CursorStyle()
		want(t, "cursor", s, cvt.CursorBlock)
	}},
	"Cs": {args: []string{"#ff0000"}, seq: "\x1b]12;#ff0000\x07", check: func(t *testing.T, tm *term) {
		want(t, "cursor colour", rgbOf(tm.e.CursorColor()), [3]uint8{255, 0, 0})
	}},
	"Cr": {seq: "\x1b]12;#ff0000\x07\x1b]112\x07", check: func(t *testing.T, tm *term) {
		want(t, "cursor colour", rgbOf(tm.e.CursorColor()), rgbOf(newTerm(t).e.CursorColor()))
	}},
	"hts": {seq: "\x1b[3g\x1b[1;5H\x1bH", check: func(t *testing.T, tm *term) { want(t, "tab stops", tm.e.TabStops(), []int{4}) }},
	"tbc": {seq: "\x1b[3g", check: func(t *testing.T, tm *term) { want(t, "tab stops", len(tm.e.TabStops()), 0) }},
	"rs1": {seq: "\x1b[1m\x1b[?1049h\x1bc", check: func(t *testing.T, tm *term) {
		want(t, "reset", !tm.e.IsAltScreen() && penZero(tm) && tm.line(0) == "", true)
	}},
	"bel": {seq: "\a", check: func(t *testing.T, tm *term) { want(t, "bells", tm.bells, 1) }},

	// Titles.
	"tsl": {args: []string{"0"}, seq: "\x1b]2;hello\x07", check: func(t *testing.T, tm *term) { want(t, "title", tm.title, "hello") }},
	"fsl": {seq: "\x1b]2;x\a", check: func(t *testing.T, tm *term) { want(t, "title", tm.title, "x") }},
	"dsl": {seq: "\x1b]2;x\a\x1b]2;\a", check: func(t *testing.T, tm *term) { want(t, "title", tm.title, "") }},

	// Modes programs turn on and off.
	"BE":   {seq: "\x1b[?2004h", check: func(t *testing.T, tm *term) { want(t, "mode 2004", tm.mode(ansi.ModeBracketedPaste), true) }},
	"BD":   {seq: "\x1b[?2004h\x1b[?2004l", check: func(t *testing.T, tm *term) { want(t, "mode 2004", tm.mode(ansi.ModeBracketedPaste), false) }},
	"fe":   {seq: "\x1b[?1004h", check: func(t *testing.T, tm *term) { want(t, "mode 1004", tm.mode(ansi.ModeFocusEvent), true) }},
	"fd":   {seq: "\x1b[?1004h\x1b[?1004l", check: func(t *testing.T, tm *term) { want(t, "mode 1004", tm.mode(ansi.ModeFocusEvent), false) }},
	"Sync": {args: []string{"1"}, seq: "\x1b[?2026h", check: func(t *testing.T, tm *term) { want(t, "mode 2026", tm.mode(ansi.ModeSynchronizedOutput), true) }},
	"XM": {args: []string{"1"}, seq: "\x1b[?1006;1000h", check: func(t *testing.T, tm *term) {
		want(t, "modes 1000 and 1006", tm.mode(ansi.ModeMouseNormal) && tm.mode(ansi.ModeMouseExtSgr), true)
	}},

	// What the terminal sends: paste brackets, focus reports, mouse reports.
	"PS": {sent: true, seq: "\x1b[?2004h", check: func(t *testing.T, tm *term) {
		tm.e.Paste("x")
		want(t, "paste", tm.reply(), "\x1b[200~x\x1b[201~")
	}},
	"PE": {sent: true, seq: "\x1b[?2004h", check: func(t *testing.T, tm *term) {
		tm.e.Paste("y")
		want(t, "paste", tm.reply(), "\x1b[200~y\x1b[201~")
	}},
	"kxIN":  {sent: true, seq: "\x1b[?1004h", check: func(t *testing.T, tm *term) { tm.e.Focus(); want(t, "focus", tm.reply(), "\x1b[I") }},
	"kxOUT": {sent: true, seq: "\x1b[?1004h", check: func(t *testing.T, tm *term) { tm.e.Blur(); want(t, "blur", tm.reply(), "\x1b[O") }},
	"kmous": {sent: true, seq: "\x1b[?1006;1000h", check: func(t *testing.T, tm *term) {
		tm.e.SendMouse(cvt.MouseClick{X: 4, Y: 2, Button: cvt.MouseLeft})
		if r := tm.reply(); !strings.HasPrefix(r, "\x1b[<") {
			t.Errorf("mouse report %q does not start with kmous", r)
		}
	}},
	"xm": {sent: true, seq: "\x1b[?1006;1000h", check: func(t *testing.T, tm *term) {
		// xm describes an SGR report: button;column;row then M or m.
		tm.e.SendMouse(cvt.MouseClick{X: 4, Y: 2, Button: cvt.MouseLeft})
		want(t, "mouse report", tm.reply(), "\x1b[<0;5;3M")
	}},

	// Handled by the server, not the engine: clipboard writes (OSC 52,
	// TERM-CLIP-001) and OSC 7501 (feature 011). The engine must swallow
	// them.
	"Ms":  {args: []string{"c", "aGk="}, seq: "\x1b]52;c;aGk=\x07", check: consumed},
	"Pst": {args: []string{"x"}, seq: "\x1b]7501;x\x1b\\", check: consumed},
}

// filled lists the checks that start from a screen filled by fill.
var filled = map[string]bool{"clear": true, "ed": true, "el": true, "el1": true, "ech": true, "dch": true,
	"dch1": true, "ich": true, "ich1": true, "il": true, "il1": true, "dl": true, "dl1": true, "indn": true,
	"rin": true, "ri": true}

// declared capabilities state a fact that needs no sequence.
var declared = map[string]string{
	"npc":   "the engine needs no padding character",
	"pairs": "colour pairs are a curses notion; any foreground/background combination works",
	"Nemo":  "marks nemo's own build (TI-ENTRY-003), no terminal feature",
}

// keyFor maps a key capability to the key event that sends it.
func keyFor(t *testing.T, name string) (keyenc.Key, bool) {
	t.Helper()
	mods := map[int]string{2: "shift", 3: "alt", 4: "shift+alt", 5: "ctrl", 6: "shift+ctrl", 7: "ctrl+alt"}
	simple := map[string]keyenc.Key{
		"kbs": {Key: "backspace"}, "kcbt": {Key: "tab", Mods: "shift"},
		"kcub1": {Key: "arrow_left"}, "kcud1": {Key: "arrow_down"}, "kcuf1": {Key: "arrow_right"}, "kcuu1": {Key: "arrow_up"},
		"kdch1": {Key: "delete"}, "kend": {Key: "end"}, "khome": {Key: "home"}, "kich1": {Key: "insert"},
		"knp": {Key: "page_down"}, "kpp": {Key: "page_up"},
		"kDC": {Key: "delete", Mods: "shift"}, "kEND": {Key: "end", Mods: "shift"}, "kHOM": {Key: "home", Mods: "shift"},
		"kIC": {Key: "insert", Mods: "shift"}, "kLFT": {Key: "arrow_left", Mods: "shift"}, "kNXT": {Key: "page_down", Mods: "shift"},
		"kPRV": {Key: "page_up", Mods: "shift"}, "kRIT": {Key: "arrow_right", Mods: "shift"},
		"kind": {Key: "arrow_down", Mods: "shift"}, "kri": {Key: "arrow_up", Mods: "shift"},
	}
	if k, ok := simple[name]; ok {
		return k, true
	}
	if m := regexp.MustCompile(`^kf(\d+)$`).FindStringSubmatch(name); m != nil {
		n, _ := strconv.Atoi(m[1])
		f, group := (n-1)%12+1, (n-1)/12
		mod := []string{"", "shift", "ctrl", "shift+ctrl", "alt", "shift+alt"}[group]
		return keyenc.Key{Key: "f" + strconv.Itoa(f), Mods: mod}, true
	}
	if m := regexp.MustCompile(`^k(UP|DN|LFT|RIT|HOM|END|DC|IC|NXT|PRV)([3-7])$`).FindStringSubmatch(name); m != nil {
		n, _ := strconv.Atoi(m[2])
		key := map[string]string{"UP": "arrow_up", "DN": "arrow_down", "LFT": "arrow_left", "RIT": "arrow_right",
			"HOM": "home", "END": "end", "DC": "delete", "IC": "insert", "NXT": "page_down", "PRV": "page_up"}[m[1]]
		return keyenc.Key{Key: key, Mods: mods[n]}, true
	}
	return keyenc.Key{}, false
}

// tput expands a capability with the compiled entry, or returns "" when
// tput or the compiled entry is not available.
func tput(t *testing.T, dir, name string, args []string) (string, bool) {
	t.Helper()
	if dir == "" {
		return "", false
	}
	cmd := exec.Command("tput", append([]string{"-T", Name, name}, args...)...)
	cmd.Env = []string{"TERMINFO=" + dir, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// compiledDir compiles the entry into a temporary TERMINFO directory with
// the system's tic, or returns "" when there is none.
func compiledDir(t *testing.T) string {
	t.Helper()
	tic, err := exec.LookPath("tic")
	if err != nil {
		return ""
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.ti")
	if err := os.WriteFile(src, []byte(Source()), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "db")
	cmd := exec.Command(tic, "-x", "-o", out, src)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("tic: %v: %s", err, stderr.String())
	}
	if s := strings.TrimSpace(stderr.String()); s != "" {
		t.Errorf("tic warned: %s", s)
	}
	return out
}

// TestEntryDescribesTheEngine checks every capability of the entry against
// the VT engine and the key encoder, and the expansions against tput.
//
// covers: TI-ENTRY-001, TI-ENTRY-002
func TestEntryDescribesTheEngine(t *testing.T) {
	names, caps := parseSource(t, Source())
	if len(names) < 3 || names[0] != Name || names[1] != "nemo" {
		t.Fatalf("names = %q, want xterm-rex|nemo|description", names)
	}
	db := compiledDir(t)
	if db != "" {
		for _, n := range names[:2] {
			if len(entryPathsExisting(db, n)) == 0 {
				t.Errorf("tic made no file for %s", n)
			}
		}
	}
	seen := map[string]bool{}
	for _, c := range caps {
		if seen[c.name] {
			t.Errorf("%s is listed twice", c.name)
		}
		seen[c.name] = true
		t.Run(c.name, func(t *testing.T) {
			if why, ok := declared[c.name]; ok {
				t.Log(why)
				return
			}
			if strings.HasPrefix(c.name, "k") && c.kind == '=' {
				if k, ok := keyFor(t, c.name); ok {
					want(t, "key encoder output", fmt.Sprintf("%q", keyenc.Encode(k)), fmt.Sprintf("%q", decode(t, c.value)))
					return
				}
			}
			oc, ok := outputChecks[c.name]
			if !ok {
				t.Fatalf("no check for capability %s", c.name)
			}
			if c.kind == '=' && oc.seq != "" && !oc.sent && !strings.Contains(c.value, "%") {
				// A parameterless string must be the sequence itself, or its
				// prefix (u6 and kmous describe replies).
				if got := decode(t, c.value); !strings.Contains(oc.seq, got) {
					t.Errorf("checked sequence %q does not contain %s=%q", oc.seq, c.name, got)
				}
			}
			if c.kind == '=' && strings.Contains(c.value, "%") && !oc.sent {
				if got, ok := tput(t, db, c.name, oc.args); ok && !strings.Contains(oc.seq, got) {
					t.Errorf("tput %s %v = %q, not in the checked sequence %q", c.name, oc.args, got, oc.seq)
				}
			}
			if oc.check == nil {
				return
			}
			tm := newTerm(t)
			if filled[c.name] {
				fill(tm)
				tm.write("\x1b[H")
			}
			tm.write(oc.seq)
			oc.check(t, tm)
			if oc.sent && !strings.Contains(c.value, "%") && !strings.Contains(tm.sent, decode(t, c.value)) {
				t.Errorf("the terminal sent %q, which does not contain %s", tm.sent, c.name)
			}
		})
	}
	for n := range outputChecks {
		if !seen[n] {
			t.Errorf("check for %s, which the entry does not list", n)
		}
	}
	// The palette capabilities act on nemo's own OSC 4/104 handling.
	term := vt.New(vt.Options{})
	defer term.Close()
	palette := func() string {
		s, err := term.Format(vt.FormatOptions{Format: vt.FormatVT, Extras: vt.ExtraPalette})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := palette()
	_, _ = io.WriteString(term, outputChecks["initc"].seq)
	if !strings.Contains(palette(), "\x1b]4;1;rgb:ff/00/7f") {
		t.Error("initc did not change colour 1")
	}
	_, _ = io.WriteString(term, outputChecks["oc"].seq)
	if palette() != before {
		t.Error("oc did not restore the palette")
	}
}

func entryPathsExisting(dir, name string) []string {
	var out []string
	for _, p := range entryPaths(dir, name) {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// TestEntryCompilesWithTic checks that tic accepts the entry as it is
// installed on this platform.
//
// covers: TI-ENTRY-001
func TestEntryCompilesWithTic(t *testing.T) {
	if _, err := exec.LookPath("tic"); err != nil {
		t.Skip("no tic here")
	}
	db := compiledDir(t)
	if len(entryPathsExisting(db, Name)) == 0 {
		t.Fatalf("no compiled %s under %s", Name, db)
	}
}
