// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestHelpTextOwnWords checks that no string literal in the CLI shares a run
// of six words with the reference documentation (constitution, clean room).
// The docs live in the gitignored research/ directory, so the test only runs
// where they have been fetched.
func TestHelpTextOwnWords(t *testing.T) {
	docs, err := os.ReadFile("../../research/docs/llms-full.txt")
	if err != nil {
		t.Skip("reference docs not present (research/ is local only)")
	}
	word := regexp.MustCompile(`[a-z0-9']+`)
	grams := map[string]bool{}
	w := word.FindAllString(strings.ToLower(string(docs)), -1)
	for i := 0; i+6 <= len(w); i++ {
		grams[strings.Join(w[i:i+6], " ")] = true
	}
	lit := regexp.MustCompile("\"(?:[^\"\\\\\\n]|\\\\.)*\"|`[^`]*`")
	// A command's usage synopsis (the Use: value, "move [WINDOW] (--before
	// W | ...)") is an interface identifier, which may match the reference's.
	use := regexp.MustCompile(`Use:\s*("(?:[^"\\\n]|\\.)*")`)
	files, _ := filepath.Glob("*.go")
	more, _ := filepath.Glob("../../cmd/*/*.go")
	ti, _ := filepath.Glob("../terminfo/*.go")
	more = append(more, ti...)
	for _, f := range append(files, more...) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		synopses := map[int]bool{}
		for _, m := range use.FindAllStringSubmatchIndex(string(src), -1) {
			synopses[m[2]] = true
		}
		for _, at := range lit.FindAllStringIndex(string(src), -1) {
			l := string(src[at[0]:at[1]])
			if synopses[at[0]] {
				continue
			}
			text := strings.ReplaceAll(strings.ToLower(l), "nemo", "rex")
			tw := word.FindAllString(text, -1)
			for i := 0; i+6 <= len(tw); i++ {
				if g := strings.Join(tw[i:i+6], " "); grams[g] && !messageAllowed[g] {
					t.Errorf("%s: %q shares %q with the reference docs; reword it", f, l, g)
					break
				}
			}
		}
	}
}

// messageAllowed are six-word runs of error messages that nemo repeats
// word for word, because scripts and tests match them; they are
// interface, not prose.
var messageAllowed = map[string]bool{
	"a url host port or port": true, // "target %q: want a URL, host:port or port"
}

// specAllowed are six-word runs the specs may share with the reference
// docs because they are lists of identifiers, not prose.
var specAllowed = map[string]bool{
	"u 0000 u 001f u 007f":            true, // code point ranges
	"right left above or below ratio": true, // flag values and names
}

// TestSpecProseOwnWords extends the clean-room check to the specs' prose
// (spec/**/*.md, and the # comments of spec/behavior/*.txtar): no six-word
// run may come from the reference docs. Code spans and fenced blocks are
// skipped, as identifiers and wire examples may match.
func TestSpecProseOwnWords(t *testing.T) {
	docs, err := os.ReadFile("../../research/docs/llms-full.txt")
	if err != nil {
		t.Skip("reference docs not present (research/ is local only)")
	}
	word := regexp.MustCompile(`[a-z0-9']+`)
	grams := map[string]bool{}
	w := word.FindAllString(strings.ToLower(string(docs)), -1)
	for i := 0; i+6 <= len(w); i++ {
		grams[strings.Join(w[i:i+6], " ")] = true
	}
	code := regexp.MustCompile("`[^`]*`")
	var files []string
	_ = filepath.WalkDir("../../spec", func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".md") || strings.HasPrefix(p, "../../spec/behavior/") && strings.HasSuffix(p, ".txtar")) {
			files = append(files, p)
		}
		return nil
	})
	if len(files) == 0 {
		t.Fatal("no spec files found")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// Prose is checked a paragraph at a time, so a run that wraps onto
		// the next line is still seen; n is the paragraph's first line.
		var para []string
		start := 0
		check := func() {
			text := strings.Join(para, " ")
			para = para[:0]
			text = strings.ReplaceAll(strings.ToLower(code.ReplaceAllString(text, " ")), "nemo", "rex")
			tw := word.FindAllString(text, -1)
			for i := 0; i+6 <= len(tw); i++ {
				if g := strings.Join(tw[i:i+6], " "); grams[g] && !specAllowed[g] {
					t.Errorf("%s:%d (paragraph) shares %q with the reference docs; reword it", f, start, g)
					i += 5 // report every run, not each overlapping one
				}
			}
		}
		fence := false
		for n, line := range strings.Split(string(src), "\n") {
			if strings.HasSuffix(f, ".txtar") {
				if strings.HasPrefix(line, "-- ") {
					break
				}
				if !strings.HasPrefix(line, "#") {
					check()
					continue
				}
				line = strings.TrimPrefix(line, "#")
			}
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "```") {
				check()
				fence = !fence
				continue
			}
			if fence {
				continue
			}
			// Blank lines, headings, list items and table rows start a new
			// paragraph.
			if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "|") ||
				strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
				check()
			}
			if trim == "" {
				continue
			}
			if len(para) == 0 {
				start = n + 1
			}
			para = append(para, trim)
		}
		check()
	}
}
