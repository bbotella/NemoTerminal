// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package vt

import (
	"image/color"
	"strings"
	"testing"
	"time"
)

func newTerm(t *testing.T, cols, rows int, out string) Terminal {
	t.Helper()
	term := New(Options{Cols: cols, Rows: rows})
	t.Cleanup(func() { term.Close() })
	term.Write([]byte(out))
	return term
}

// format renders term, failing the test on an error.
func format(t *testing.T, term Terminal, o FormatOptions) string {
	t.Helper()
	s, err := term.Format(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// covers: TERM-FORMAT-001, TERM-FORMAT-004
func TestTextKeepsWrittenSpaces(t *testing.T) {
	for _, tc := range []struct {
		name, out, plain, trimmed string
	}{
		// The reference's answers to the same output (observed).
		{"trailing blank rows", "hi  \r\n\r\n mid\r\n\r\n\r\n", "hi  \n\n mid", "hi\n\n mid"},
		{"rows of spaces", "a\r\n   \r\n\x1b[41m  \x1b[0m\r\n\r\n", "a\n   \n  ", "a\n\n"},
		{"cursor moves are blank", "a\x1b[5Cb  ", "a     b  ", "a     b"},
		{"tab", "\xc3\xa9\xe6\xbc\xa2\"\\\t\x01x\r\n", "é漢\"\\   x", "é漢\"\\   x"},
		{"erased cells are blank", "abc  \x1b[3D\x1b[K\r\n\x1b[44m\x1b[K\x1b[0m\r\n", "ab", "ab"},
		{"nothing", "\r\n\r\n", "", ""},
		{"prompt", "$ ", "$ ", "$"},
	} {
		term := newTerm(t, 20, 6, tc.out)
		if got := format(t, term, FormatOptions{}); got != tc.plain {
			t.Errorf("%s: text = %q, want %q", tc.name, got, tc.plain)
		}
		if got := format(t, term, FormatOptions{Trim: true}); got != tc.trimmed {
			t.Errorf("%s: trimmed = %q, want %q", tc.name, got, tc.trimmed)
		}
	}
}

// covers: TERM-FORMAT-004
func TestWrittenSpacesSurviveScrollback(t *testing.T) {
	term := newTerm(t, 10, 2, "a  \r\nb\r\nc\r\nd")
	if got := format(t, term, FormatOptions{}); got != "a  \nb\nc\nd" {
		t.Fatalf("text = %q", got)
	}
	// Erasing makes the cells blank again: they are not text.
	term = newTerm(t, 10, 3, "xy   \x1b[1;3H\x1b[K")
	if got := format(t, term, FormatOptions{}); got != "xy" {
		t.Fatalf("erased text = %q", got)
	}
}

// covers: TERM-FORMAT-005
func TestHTMLFormat(t *testing.T) {
	term := newTerm(t, 80, 5, "plain <&>\"x\r\n\x1b[1;31mred\x1b[0m \x1b[4;38;5;33mul\x1b[0m \x1b[48;2;1;2;3mbg\x1b[0m\r\n\r\n")
	want := `<div style="font-family: monospace; white-space: pre;">plain &lt;&amp;&gt;&quot;x` + "\n" +
		`<div style="display: inline;color: var(--vt-palette-1);font-weight: bold;">red</div> ` +
		`<div style="display: inline;color: var(--vt-palette-33);text-decoration-line: underline;text-decoration-style: solid;">ul</div> ` +
		`<div style="display: inline;background-color: rgb(1, 2, 3);">bg</div></div>`
	if got := format(t, term, FormatOptions{Format: FormatHTML}); got != want {
		t.Fatalf("html =\n%q\nwant\n%q", got, want)
	}
	// Every attribute at once, in the reference's order; other characters
	// become numeric references. trim does not apply to html.
	term = newTerm(t, 80, 5, "\x1b[1;2;3;4;5;7;8;9;31;42;58;5;3mX\x1b[0m'\xc3\xa9  \r\n\x1b[44m\x1b[K\x1b[0m")
	want = `<div style="font-family: monospace; white-space: pre;"><div style="display: inline;color: var(--vt-palette-1);` +
		`background-color: var(--vt-palette-2);text-decoration-color: var(--vt-palette-3);` +
		`text-decoration-line: underline line-through blink;text-decoration-style: solid;font-weight: bold;` +
		`font-style: italic;opacity: 0.5;visibility: hidden;filter: invert(100%);">X</div>&#39;&#233;  </div>`
	if got := format(t, term, FormatOptions{Format: FormatHTML, Trim: true}); got != want {
		t.Fatalf("html =\n%q\nwant\n%q", got, want)
	}
}

// covers: TERM-FORMAT-006
func TestVTFormat(t *testing.T) {
	term := newTerm(t, 80, 4, "\x1b[1;2;3;4;5;7;8;9;31;42;58;5;3mX\x1b[0m'\xc3\xa9\r\n\x1b[31mrow1\r\nrow2\x1b[0m\r\n\x1b[44m\x1b[K\x1b[0m")
	want := "\x1b[0m\x1b[1m\x1b[2m\x1b[3m\x1b[5m\x1b[7m\x1b[8m\x1b[9m\x1b[4m\x1b[38;5;1m\x1b[48;5;2m\x1b[58;5;3mX\x1b[0m'é\r\n" +
		"\x1b[0m\x1b[38;5;1mrow1\x1b[0m\r\n\x1b[0m\x1b[38;5;1mrow2\x1b[0m\r\n\x1b[0m\x1b[48;5;4m\x1b[80X\x1b[80C\x1b[0m"
	if got := format(t, term, FormatOptions{Format: FormatVT}); got != want {
		t.Fatalf("vt =\n%q\nwant\n%q", got, want)
	}
	// Blank cells inside a line are cursor moves; with trim the empty rows
	// at the end go, the written spaces stay.
	term = newTerm(t, 10, 3, "a\x1b[5Cb  ")
	if got := format(t, term, FormatOptions{Format: FormatVT, Trim: true}); got != "a\x1b[5Cb  " {
		t.Fatalf("vt gaps = %q", got)
	}
	// Hyperlinks open and close around their text.
	term = newTerm(t, 10, 1, "\x1b]8;;http://e.x\x1b\\L\x1b[1;32mS")
	if got := format(t, term, FormatOptions{Format: FormatVT}); got != "\x1b]8;;http://e.x\x1b\\L\x1b[0m\x1b[1m\x1b[38;5;2mS\x1b[0m\x1b]8;;\x1b\\" {
		t.Fatalf("vt link = %q", got)
	}
}

// covers: TERM-FORMAT-007
func TestVTExtras(t *testing.T) {
	term := newTerm(t, 20, 3, "\x1b[?2004h\x1b[?1h\x1b[4h\x1b[2;3r\x1b(0\x1b[1;32mS\x1b[2;5H")
	got := format(t, term, FormatOptions{Format: FormatVT, Pwd: "file://h/x",
		Extras: ExtraModes | ExtraScrollingRegion | ExtraPwd | ExtraCursor | ExtraStyle | ExtraCharsets | ExtraTabstops})
	want := "\x1b[4h\x1b[?1h\x1b[?2004h" + "\x1b[3g\x1b[9G\x1bH\x1b[17G\x1bH\x1b[H" +
		"\x1b[0m\x1b[1m\x1b[38;5;2mS\x1b[0m\r\n\r\n" +
		"\x1b[2;3r" + "\x1b]7;file://h/x\x1b\\" + "\x1b[2;5H" + "\x1b[0m\x1b[1m\x1b[38;5;2m" + "\x1b(0"
	if got != want {
		t.Fatalf("extras =\n%q\nwant\n%q", got, want)
	}
	// The charsets extra re-designates each set a program designated,
	// ASCII included, and invokes the sets in GL and GR that are not G0
	// and G2, as the reference does (spec/behavior/vt-extras.txtar).
	for in, want := range map[string]string{
		"x":                "",
		"\x1b)0x":          "\x1b)0",
		"\x1b)0\x0ex":      "│\x1b)0\x0e", // SO invokes G1, the special graphics
		"\x1b*0\x1b+Ax":    "\x1b*0\x1b+A",
		"\x1b(0\x1b(Bx":    "\x1b(B",
		"\x1b(0\x1bcx":     "",
		"\x1bn\x1b|x":      "\x1bn\x1b|",
		"\x1bo\x1b~\x1b}x": "\x1bo",
	} {
		term := newTerm(t, 5, 1, in)
		got := format(t, term, FormatOptions{Format: FormatVT, Extras: ExtraCharsets})
		if got, _ = strings.CutPrefix(got, "x"); got != want {
			t.Errorf("charsets after %q = %q, want %q", in, got, want)
		}
	}
	pal := format(t, term, FormatOptions{Format: FormatVT, Extras: ExtraPalette})
	if !strings.HasPrefix(pal, "\x1b]4;0;rgb:1d/1f/21\x1b\\\x1b]4;1;rgb:cc/66/66\x1b\\") ||
		!strings.Contains(pal, "\x1b]4;255;rgb:ee/ee/ee\x1b\\") {
		t.Fatalf("palette = %q", pal[:80])
	}
}

// covers: TERM-ED-001
func TestEraseDisplayAndScrollback(t *testing.T) {
	// ED 2 erases the screen in place: nothing moves to the scrollback.
	term := newTerm(t, 10, 3, "one\r\ntwo\r\n\x1b[2Jthree")
	if got := term.Text(TextOptions{}); got != "\n\nthree" {
		t.Fatalf("after ED 2: %q", got)
	}
	// ED 3 erases the scrollback and keeps the screen.
	term = newTerm(t, 10, 2, "L1\r\nL2\r\nL3\r\nL4\x1b[3J")
	if got := term.Text(TextOptions{}); got != "L3\nL4" {
		t.Fatalf("after ED 3: %q", got)
	}
	// RIS erases everything, the scrollback included.
	// The alternate screen starts blank, with the cursor where it was.
	term = newTerm(t, 10, 2, "abc\x1b[?1049hALT")
	if got := term.Text(TextOptions{}); got != "   ALT" {
		t.Fatalf("alternate screen: %q", got)
	}
	term = newTerm(t, 10, 2, "L1\r\nL2\r\nL3\r\nL4\x1bcafter")
	if got := term.Text(TextOptions{}); got != "after" {
		t.Fatalf("after RIS: %q", got)
	}
}

type replyBuf struct{ syncBuf }

// covers: TERM-THEME-001
func TestThemeColorsAnswerQueries(t *testing.T) {
	var replies replyBuf
	term := New(Options{Cols: 20, Rows: 4, Replies: &replies})
	defer term.Close()
	query := "\x1b]10;?\x07\x1b]11;?\x07\x1b]12;?\x07\x1b]4;1;?\x07\x1b]4;2;?\x07\x1b[?996n"
	term.Write([]byte(query))
	want := "\x1b]10;rgb:ffff/ffff/ffff\x07\x1b]11;rgb:2828/2c2c/3434\x07\x1b]12;rgb:ffff/ffff/ffff\x07" +
		"\x1b]4;1;rgb:cccc/6666/6666\x07\x1b]4;2;rgb:b5b5/bdbd/6868\x07\x1b[?997;1n"
	waitReplies(t, &replies, want)

	replies = replyBuf{}
	term2 := New(Options{Cols: 20, Rows: 4, Replies: &replies})
	defer term2.Close()
	term2.SetTheme(Theme{
		Foreground: color.RGBA{0xd6, 0xde, 0xeb, 0xff}, Background: color.RGBA{0xff, 0xff, 0xff, 0xff},
		Cursor: color.RGBA{0x80, 0xa4, 0xc2, 0xff}, Palette: map[int]color.Color{1: color.RGBA{0xef, 0x53, 0x50, 0xff}},
	})
	term2.Write([]byte(query))
	want = "\x1b]10;rgb:d6d6/dede/ebeb\x07\x1b]11;rgb:ffff/ffff/ffff\x07\x1b]12;rgb:8080/a4a4/c2c2\x07" +
		"\x1b]4;1;rgb:efef/5353/5050\x07\x1b]4;2;rgb:b5b5/bdbd/6868\x07\x1b[?997;2n"
	waitReplies(t, &replies, want)
}

func waitReplies(t *testing.T, r *replyBuf, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for r.String() != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := r.String(); got != want {
		t.Fatalf("replies =\n%q\nwant\n%q", got, want)
	}
}

// covers: TERM-MODES-001
func TestModes(t *testing.T) {
	term := newTerm(t, 10, 2, "\x1b[?2004h\x1b[4h\x1b[?7l")
	set := map[string]bool{}
	for _, m := range term.Modes() {
		if m.Set != m.Default {
			set[m.Name] = m.Set
		}
	}
	if len(set) != 3 || !set["bracketed_paste"] || !set["insert"] || set["wraparound"] {
		t.Fatalf("changed modes = %v", set)
	}
}

// FuzzFormat renders random output in every format, and checks that the
// output is the same as the reference renderer's (format_ref_test.go).
//
// covers: TERM-FORMAT-001, TERM-FORMAT-005, TERM-FORMAT-006
func FuzzFormat(f *testing.F) {
	f.Add([]byte("hi  \r\n\x1b[31mred\x1b[0m\x1b[5Cx\r\n\x1b[44m\x1b[K"), uint16(0xffff))
	f.Add([]byte("\x1b]8;;u\x1b\\a\x1b[?1049h\x1b[2J\x1b(0q\x1bc"), uint16(1))
	f.Fuzz(func(t *testing.T, out []byte, extras uint16) {
		term := New(Options{Cols: 12, Rows: 4, ScrollbackLines: 50})
		defer term.Close()
		term.Write(out)
		txt := format(t, term, FormatOptions{})
		if strings.HasSuffix(txt, "\n") {
			t.Fatalf("text ends with a blank line: %q", txt)
		}
		h := format(t, term, FormatOptions{Format: FormatHTML, Unwrap: true})
		if !strings.HasPrefix(h, "<div") || !strings.HasSuffix(h, "</div>") {
			t.Fatalf("html = %q", h)
		}
		_ = format(t, term, FormatOptions{Format: FormatVT, Extras: Extra(extras), Pwd: "p"})
		sameAsReference(t, term, Extra(extras))
		_ = term.ClearSequence()
	})
}

// covers: TERM-RESIZE-001
func TestSizeReports(t *testing.T) {
	var replies replyBuf
	term := New(Options{Cols: 80, Rows: 24, Replies: &replies})
	defer term.Close()
	query := "\x1b[14t\x1b[16t\x1b[18t\x1b[19t\x1b[5n"
	term.Write([]byte(query))
	waitReplies(t, &replies, "\x1b[4;384;640t\x1b[6;16;8t\x1b[8;24;80t\x1b[9;24;80t\x1b[0n")

	replies = replyBuf{}
	term.SetCellSize(11, 21)
	term.Resize(95, 33)
	term.Write([]byte(query))
	waitReplies(t, &replies, "\x1b[4;693;1045t\x1b[6;21;11t\x1b[8;33;95t\x1b[9;33;95t\x1b[0n")

	// Mode 2048 reports when it is set and on each resize.
	replies = replyBuf{}
	term.Write([]byte("\x1b[?2048h"))
	waitReplies(t, &replies, "\x1b[48;33;95;693;1045t")
	replies = replyBuf{}
	term.SetCellSize(10, 20)
	term.Resize(92, 32)
	waitReplies(t, &replies, "\x1b[48;32;92;640;920t")
}
