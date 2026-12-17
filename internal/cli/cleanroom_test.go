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
	// A command's usage synopsis ("move [WINDOW] (--before W | ...)") is an
	// interface identifier, which may match the reference's.
	synopsis := regexp.MustCompile(`^"[a-z][a-z-]*( [A-Z\[(][^"]*)?"$`)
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
		for _, l := range lit.FindAllString(string(src), -1) {
			if synopsis.MatchString(l) {
				continue
			}
			text := strings.ReplaceAll(strings.ToLower(l), "nemo", "rex")
			tw := word.FindAllString(text, -1)
			for i := 0; i+6 <= len(tw); i++ {
				if g := strings.Join(tw[i:i+6], " "); grams[g] {
					t.Errorf("%s: %q shares %q with the reference docs; reword it", f, l, g)
					break
				}
			}
		}
	}
}
