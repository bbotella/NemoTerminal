// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// covers: TERM-FORMAT-002
func FuzzCutJSON(f *testing.F) {
	for _, s := range []string{"hi  \n\n mid", "é漢\"\\", "<&>\x01 ", "\xa2\xa2x", ""} {
		f.Add(s, 0, 5)
	}
	f.Fuzz(func(t *testing.T, s string, off, max int) {
		if off < 0 || off >= len(s) || max < 0 {
			return
		}
		end := cutJSON(s, off, max)
		if end < off || end > len(s) {
			t.Fatalf("cutJSON(%q, %d, %d) = %d", s, off, max, end)
		}
		if off < len(s) && end == off {
			t.Fatalf("no progress at %d of %q", off, s)
		}
		// From the start of a character, a cut never splits one.
		if end < len(s) && utf8.ValidString(s) && utf8.RuneStart(s[off]) && !utf8.RuneStart(s[end]) {
			t.Fatalf("cut inside a character: %q at %d", s, end)
		}
		if end-off > 1 && jsonSize(s[off:end]) > max {
			// More than one character may only be taken within max.
			if _, n := utf8.DecodeRuneInString(s[off:]); n != end-off {
				t.Fatalf("cutJSON(%q, %d, %d) = %d exceeds the limit", s, off, max, end)
			}
		}
	})
}

// covers: TERM-CLIP-001
func FuzzParseClipboard(f *testing.F) {
	for _, s := range []string{"c;aGVsbG8=", ";ZA", "s0;Yw==", "c;?", "c;!!!", "p;"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		text, ok := parseClipboard(body)
		if ok && text == "" {
			t.Fatalf("accepted an empty copy from %q", body)
		}
		if ok && strings.Contains(string(body), "?") && strings.HasSuffix(string(body), ";?") {
			t.Fatalf("accepted a query %q", body)
		}
	})
}

// covers: TERM-THEME-001
func FuzzParseTheme(f *testing.F) {
	f.Add("#011627", "d6deeb", "", "1=#ef5350", "light")
	f.Add("zzz", "", "x", "300=#fff", "blue")
	f.Fuzz(func(t *testing.T, bg, fg, cur, pal, scheme string) {
		th, perr := parseTheme(bg, fg, cur, []string{pal}, scheme)
		if perr != nil {
			if perr.Code != "bad_request" {
				t.Fatalf("code %q", perr.Code)
			}
			return
		}
		for i := range th.Palette {
			if i < 0 || i > 255 {
				t.Fatalf("palette index %d accepted", i)
			}
		}
	})
}
