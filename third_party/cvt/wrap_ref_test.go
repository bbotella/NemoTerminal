package cvt

// The nemo authors (2026): checks that the bounded reflow (wrap.go) gives
// the same result as laying out the whole scrollback (reflowRef).

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// resizeRef is Emulator.Resize with the reference reflow.
func resizeRef(e *Emulator, width, height int) {
	main := &e.scrs[0]
	if e.scr == main {
		e.atPhantom = main.reflowRef(width, height, e.atPhantom)
		e.tabstops = uv.DefaultTabStops(width)
		return
	}
	main.reflowRef(width, height, false)
	x, y := e.scr.CursorPosition()
	if e.atPhantom && x < width-1 {
		e.atPhantom = false
		x++
	}
	y = min(max(y, 0), height-1)
	x = min(max(x, 0), width-1)
	e.scrs[1].Resize(width, height)
	e.tabstops = uv.DefaultTabStops(width)
	e.setCursor(x, y)
}

// sameState reports how the main screens and scrollbacks of a and b
// differ, if they do.
func sameState(a, b *Emulator) string {
	if a.atPhantom != b.atPhantom {
		return fmt.Sprintf("phantom %v != %v", a.atPhantom, b.atPhantom)
	}
	for i := range a.scrs {
		sa, sb := &a.scrs[i], &b.scrs[i]
		if sa.cur.Position != sb.cur.Position {
			return fmt.Sprintf("screen %d cursor %v != %v", i, sa.cur.Position, sb.cur.Position)
		}
		if !reflect.DeepEqual(sa.buf.Lines, sb.buf.Lines) {
			return fmt.Sprintf("screen %d cells differ", i)
		}
		if !reflect.DeepEqual(sa.used, sb.used) || !reflect.DeepEqual(sa.wrap, sb.wrap) {
			return fmt.Sprintf("screen %d used/wrap %v %v != %v %v", i, sa.used, sa.wrap, sb.used, sb.wrap)
		}
	}
	ka, kb := a.Scrollback(), b.Scrollback()
	if ka.Len() != kb.Len() {
		return fmt.Sprintf("scrollback %d lines != %d", ka.Len(), kb.Len())
	}
	for i := range ka.Len() {
		la, lb := ka.Line(i), kb.Line(i)
		if len(la) != len(lb) || (len(la) > 0 && !reflect.DeepEqual(la, lb)) || ka.Wrap(i) != kb.Wrap(i) {
			return fmt.Sprintf("scrollback line %d: %q %v != %q %v", i, lineText(la), ka.Wrap(i), lineText(lb), kb.Wrap(i))
		}
	}
	return ""
}

// randomOutput returns program output with text, wide characters, colors,
// cursor moves and erases.
func randomOutput(r *rand.Rand, cols, rows int) string {
	pieces := []string{"a", "bc", " ", "  ", "界", "é", "xyz", "\r\n", "\r\n", "\n", "\r",
		"\x1b[31m", "\x1b[0m", "\x1b[44m", "\x1b[K", "\x1b[1K", "\x1b[J", "\x1b[2J", "\x1b[3J",
		"\x1b[?1049h", "\x1b[?1049l", "\t", "\x1b[L", "\x1b[M", "\x1b[@", "\x1b[P", "\x1bM", "\x1bD"}
	var b strings.Builder
	for k := r.IntN(60); k > 0; k-- {
		switch r.IntN(12) {
		case 0:
			fmt.Fprintf(&b, "\x1b[%d;%dH", 1+r.IntN(rows+2), 1+r.IntN(cols+2))
		case 1:
			b.WriteString(strings.Repeat("0123456789", 1+r.IntN(12)))
		default:
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
	}
	return b.String()
}

// covers: TERM-RESIZE-004
func TestReflowMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 5))
	for iter := 0; iter < 300; iter++ {
		cols, rows := 1+r.IntN(40), 1+r.IntN(12)
		a, b := NewEmulator(cols, rows), NewEmulator(cols, rows)
		sbLines := 1 + r.IntN(40)
		a.SetScrollbackSize(sbLines)
		b.SetScrollbackSize(sbLines)
		for step := 0; step < 40; step++ {
			if r.IntN(3) == 0 {
				cols, rows = 1+r.IntN(40), 1+r.IntN(12)
				a.Resize(cols, rows)
				resizeRef(b, cols, rows)
				if d := sameState(a, b); d != "" {
					t.Fatalf("iteration %d step %d, resize to %dx%d: %s", iter, step, cols, rows, d)
				}
				if err := a.CheckState(); err != nil {
					t.Fatalf("iteration %d step %d: %v", iter, step, err)
				}
				continue
			}
			out := randomOutput(r, cols, rows)
			_, _ = a.Write([]byte(out))
			_, _ = b.Write([]byte(out))
		}
		a.Close()
		b.Close()
	}
}

// FuzzReflowMatchesReference feeds output and resizes to two emulators, one
// with the reference reflow. In data, 0xff W H resizes to 1+W%120 columns
// by 1+H%40 rows; other bytes are output. The scrollback holds 1+sb%64 lines.
func FuzzReflowMatchesReference(f *testing.F) {
	f.Add([]byte("hello world\r\n\xff\x05\x03"+strings.Repeat("long line ", 20)+"\xff\x50\x10\x1b[2J\x1b[H\xff\x00\x00"), uint8(3))
	f.Add([]byte("a\u754cb\u754c\r\n\x1b[31mred\x1b[0m\xff\x02\x05\xff\x77\x27"), uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, sb uint8) {
		a, b := NewEmulator(80, 24), NewEmulator(80, 24)
		defer a.Close()
		defer b.Close()
		go func() { _, _ = io.Copy(io.Discard, a) }()
		go func() { _, _ = io.Copy(io.Discard, b) }()
		a.SetScrollbackSize(1 + int(sb)%64)
		b.SetScrollbackSize(1 + int(sb)%64)
		for len(data) > 0 {
			if data[0] == 0xff {
				if len(data) < 3 {
					return
				}
				w, h := 1+int(data[1])%120, 1+int(data[2])%40
				a.Resize(w, h)
				resizeRef(b, w, h)
				if d := sameState(a, b); d != "" {
					t.Fatalf("resize to %dx%d: %s", w, h, d)
				}
				if err := a.CheckState(); err != nil {
					t.Fatal(err)
				}
				data = data[3:]
				continue
			}
			n := bytes.IndexByte(data, 0xff)
			if n < 0 {
				n = len(data)
			}
			_, _ = a.Write(data[:n])
			_, _ = b.Write(data[:n])
			data = data[n:]
		}
	})
}
