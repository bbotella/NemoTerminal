// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// covers: TREE-STYLE-001
func TestStyledViewer(t *testing.T) {
	dir := t.TempDir()
	var v Viewer
	load := func(name, content string) []string {
		t.Helper()
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
		if e := v.Load([]Item{{Path: path}}, 0); e != nil {
			t.Fatal(e)
		}
		return v.Draw(60, 12)
	}
	data := strings.Join(load("a.json", `{"key":"hello", "n":42, "ok":true, "nil":null}`), "\n")
	if !strings.Contains(data, "\x1b[38;5;4m") || !strings.Contains(data, "\x1b[38;5;2m") || !strings.Contains(ansi.Strip(data), `"key": "hello"`) {
		t.Errorf("JSON: %q", data)
	}
	v.Inspector = true
	md := strings.Join(load("notes.mdx", "# hi\n\x1b]8;;x\x07\x1b[31mred\x1b[0m\n"), "\n")
	if !strings.Contains(ansi.Strip(md), "# hi") || !strings.Contains(md, "text/markdown") || strings.Contains(md, "\x1b]") || strings.Contains(md, "\x1b[31m") {
		t.Errorf("MDX: %q", md)
	}
	for _, s := range []string{"a\x1b[2J\x07test", "\x1b]52;;fake\x07", "\x1b[?25l", "a\x1b_Ga=d\x1b\\", "abc\u009b4m"} {
		if strings.ContainsAny(FitStyled(s, 50), "\x07\x1b\u009b") {
			t.Fatalf("unsafe output %q", s)
		}
	}
	if w := ansi.StringWidth(FitStyled("\x1b[38;5;2mhello\x1b[0m", 4)); w != 4 {
		t.Fatal(w)
	}
}

func TestImageRows(t *testing.T) {
	im := image.NewRGBA(image.Rect(3, 4, 9, 10))
	im.Set(3, 4, color.RGBA{R: 255, A: 255})
	im.Set(3, 5, color.RGBA{B: 255, A: 255})
	rows := renderImage(im, 6, 3)
	if len(rows) != 3 || ansi.StringWidth(rows[0]) != 6 || !strings.Contains(rows[0], "38;2;255;0;0") || !strings.Contains(rows[0], "48;2;0;0;255") {
		t.Fatalf("image %q", rows)
	}
	for _, row := range renderImage(im, 1, 1) {
		if ansi.StringWidth(row) > 1 {
			t.Fatal(row)
		}
	}
}
