// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func zeros(n int) string { return strings.Repeat("0", n) }

func text(t *testing.T, term Terminal, unwrap bool) string {
	t.Helper()
	return term.Text(TextOptions{Trim: true, Unwrap: unwrap})
}

// covers: TERM-FORMAT-003
func TestSoftWrapOnlyWhenTheCursorWraps(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	term.Write([]byte(zeros(80) + "\r\n" + zeros(85) + "\r\nend\r\n"))
	want := zeros(80) + "\n" + zeros(85) + "\nend"
	if got := text(t, term, true); got != want {
		t.Fatalf("unwrap:\n%s\nwant:\n%s", got, want)
	}
	want = zeros(80) + "\n" + zeros(80) + "\n" + zeros(5) + "\nend"
	if got := text(t, term, false); got != want {
		t.Fatalf("plain:\n%s", got)
	}
}

// covers: TERM-FORMAT-003
func TestSoftWrapSurvivesScrollback(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	var b, want strings.Builder
	for i := 1; i <= 30; i++ {
		line := fmt.Sprintf("L%02d%s", i, zeros(82))
		b.WriteString(line + "\r\n")
		fmt.Fprintf(&want, "%s\n", line)
	}
	term.Write([]byte(b.String()))
	if got := text(t, term, true); got != strings.TrimSuffix(want.String(), "\n") {
		t.Fatalf("unwrap:\n%s", got)
	}
}

// covers: TERM-FORMAT-003
func TestSoftWrapKeepsSpacesAndSkipsWideSpacer(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	spaced := "a" + zeros(76) + "   bbbb"
	wide := "a" + zeros(78) + "界bb"
	term.Write([]byte(spaced + "\r\n" + wide + "\r\n"))
	if got, want := text(t, term, true), spaced+"\n"+wide; got != want {
		t.Fatalf("unwrap = %q, want %q", got, want)
	}
	if got, want := text(t, term, false), "a"+zeros(76)+"\nbbbb\na"+zeros(78)+"\n界bb"; got != want {
		t.Fatalf("plain = %q, want %q", got, want)
	}
}

// covers: TERM-FORMAT-003
func TestSoftWrapClearedWhenRowIsRewritten(t *testing.T) {
	long := "ab" + zeros(83) // two rows at 80 columns
	cases := []struct {
		name, seq string
		joined    bool
	}{
		{"EL0", "\x1b[2A\x1b[5G\x1b[K", false},
		{"EL1 keeps", "\x1b[2A\x1b[5G\x1b[1K", true},
		{"EL2", "\x1b[2A\x1b[2K", false},
		{"ECH", "\x1b[2A\x1b[10G\x1b[2X", false},
		{"DCH", "\x1b[2A\x1b[10G\x1b[P", false},
		{"ICH keeps", "\x1b[2A\x1b[10G\x1b[@", true},
		{"overwrite keeps", "\x1b[2Ahello", true},
		{"ED0", "\x1b[2A\x1b[5G\x1b[J", false},
		{"ED1 above", "\x1b[1A\x1b[3G\x1b[1J", false},
		{"IL below clears above", "\x1b[1A\x1b[L", false},
		{"DL below clears above", "\x1b[1A\x1b[M", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			term := New(Options{Cols: 80, Rows: 24})
			defer term.Close()
			term.Write([]byte(long + "\r\n" + c.seq))
			got := text(t, term, true)
			lines := strings.Split(got, "\n")
			joined := len(lines[0]) > 80
			if joined != c.joined {
				t.Fatalf("joined = %t, want %t: %q", joined, c.joined, got)
			}
		})
	}
}

// covers: TERM-FORMAT-003
func TestSoftWrapMovesWithLines(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	long := "ab" + zeros(83)
	// A line inserted above the wrapped row, a reverse index in a region,
	// and a deleted line above it all move the row with its flag.
	term.Write([]byte("top\r\n" + long + "\r\nnext\r\n"))
	term.Write([]byte("\x1b[1;1H\x1b[L"))               // IL at the top: everything moves down
	term.Write([]byte("\x1b[1;6r\x1b[1;1H\x1bM\x1b[r")) // RI in a region
	term.Write([]byte("\x1b[1;1H\x1b[M"))               // DL: lost, not scrolled back
	got := text(t, term, true)
	if want := "\ntop\n" + long + "\nnext"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// covers: TERM-FORMAT-003
func TestSoftWrapAltScreen(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	main := "main" + zeros(81)
	alt := "alt" + zeros(82)
	term.Write([]byte(main + "\r\n\x1b[?1049h\x1b[H" + alt + "\r\n")) // the cursor keeps its place
	if got := text(t, term, true); got != alt {
		t.Fatalf("alt screen unwrap = %q", got)
	}
	term.Write([]byte("\x1b[?1049l"))
	if got := text(t, term, true); got != main {
		t.Fatalf("main screen unwrap = %q", got)
	}
}

// covers: TERM-RESIZE-003
func TestReflowOnWidthChange(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	a := "ab" + zeros(83)
	b := zeros(79) + "1"
	term.Write([]byte(a + "\r\n" + b + "\r\nend\r\n"))

	term.Resize(40, 24)
	want := strings.Join([]string{a[:40], a[40:80], a[80:], b[:40], b[40:], "end"}, "\n")
	if got := text(t, term, false); got != want {
		t.Fatalf("narrowed:\n%s\nwant:\n%s", got, want)
	}
	if got := text(t, term, true); got != a+"\n"+b+"\nend" {
		t.Fatalf("narrowed unwrap:\n%s", got)
	}
	// The cursor stayed below "end".
	term.Write([]byte("X"))
	if got := text(t, term, true); !strings.HasSuffix(got, "end\nX") {
		t.Fatalf("cursor moved: %q", got)
	}

	term.Resize(100, 24)
	if got := text(t, term, false); got != a+"\n"+b+"\nend\nX" {
		t.Fatalf("widened:\n%s", got)
	}
}

// covers: TERM-RESIZE-003
func TestReflowKeepsPendingWrap(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	term.Write([]byte(zeros(80)))
	term.Resize(40, 24)
	term.Write([]byte("X"))
	if got, want := text(t, term, false), zeros(40)+"\n"+zeros(40)+"\nX"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// covers: TERM-RESIZE-003
func TestReflowHeightUsesScrollback(t *testing.T) {
	term := New(Options{Cols: 80, Rows: 24})
	defer term.Close()
	for i := 1; i <= 20; i++ {
		term.Write([]byte(fmt.Sprintf("L%02d\r\n", i)))
	}
	// Shrinking drops the blank rows below the cursor, then scrolls lines
	// off the top; a cursor that was there stays on the top row.
	term.Write([]byte("\x1b[5;1H"))
	term.Resize(80, 10)
	term.Write([]byte("\x1b[1;1HTOP"))
	got := strings.Split(text(t, term, false), "\n")
	if len(got) != 20 || got[10] != "TOP" || got[19] != "L20" {
		t.Fatalf("after shrinking: %q", got)
	}
	// Growing with the cursor above the bottom row adds blank rows below
	// and keeps the cursor's row, as the reference does
	// (spec/behavior/resize-height.txtar).
	term.Resize(80, 15)
	term.Write([]byte("\x1b[1;1HUP"))
	got = strings.Split(text(t, term, false), "\n")
	if len(got) != 20 || got[10] != "UPP" || got[5] != "L06" {
		t.Fatalf("after growing above the bottom: %q", got)
	}
	// With the cursor on the bottom row, growing brings lines back from the
	// scrollback, as many as it holds, and then adds blank rows.
	term.Write([]byte("\x1b[15;1HEND"))
	term.Resize(80, 18)
	term.Write([]byte("X\x1b[1;1HUP\x1b[18;5H"))
	got = strings.Split(text(t, term, false), "\n")
	if len(got) != 25 || got[7] != "UP8" || got[24] != "ENDX" {
		t.Fatalf("after growing at the bottom: %q", got)
	}
	term.Resize(80, 40)
	term.Write([]byte("Y\x1b[1;1HZ"))
	got = strings.Split(text(t, term, false), "\n")
	if len(got) != 25 || got[0] != "Z01" || got[24] != "ENDXY" {
		t.Fatalf("after growing past the scrollback: %q", got)
	}
}

// covers: TERM-RESIZE-003
func TestReflowRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	pieces := []string{"a", "b", " ", "界", "é", "  ", "xyz"}
	for iter := 0; iter < 50; iter++ {
		cols := 5 + r.IntN(60)
		term := New(Options{Cols: cols, Rows: 3 + r.IntN(20), ScrollbackLines: 1000})
		var lines []string
		for i := 0; i < 1+r.IntN(30); i++ {
			var b strings.Builder
			b.WriteString(fmt.Sprintf("%d:", i))
			for j := r.IntN(40); j > 0; j-- {
				b.WriteString(pieces[r.IntN(len(pieces))])
			}
			line := strings.TrimRight(b.String(), " ")
			lines = append(lines, line)
			term.Write([]byte(line + "\r\n"))
		}
		want := strings.Join(lines, "\n")
		for k := 0; k < 5; k++ {
			term.Resize(5+r.IntN(60), 3+r.IntN(20))
			if got := text(t, term, true); got != want {
				term.Close()
				t.Fatalf("iteration %d resize %d: got\n%s\nwant\n%s", iter, k, got, want)
			}
		}
		term.Close()
	}
}
