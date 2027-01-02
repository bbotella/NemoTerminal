// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func viewItem(t *testing.T, dir, name, body string) Item {
	t.Helper()
	p := filepath.Join(dir, name)
	if e := os.WriteFile(p, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	return Item{Kind: "file", Name: name, Path: p}
}

func viewAction(t *testing.T, v *Viewer, name string, a Args, code string) {
	t.Helper()
	_, _, e := v.Method(name, a)
	if e == nil && code != "" || e != nil && e.Code != code {
		t.Fatalf("%s, expected %q, got %v", name, code, e)
	}
}

func screen(v *Viewer) string { return ansi.Strip(strings.Join(v.Draw(90, 18), "\n")) }

// covers: TREE-NAV-001
func TestViewerFilter(t *testing.T) {
	dir := t.TempDir()
	items := []Item{viewItem(t, dir, "alpha.txt", "first"), viewItem(t, dir, "beta.json", `{"key":42}`), viewItem(t, dir, "omega.log", "third")}
	v := new(Viewer)
	if err := v.Load(items, 1); err != nil {
		t.Fatal(err)
	}
	if s := screen(v); !strings.Contains(s, "alpha.txt") || !strings.Contains(s, "omega.log") {
		t.Fatal(s)
	}
	viewAction(t, v, "toggle_navigator", Args{}, "")
	q := "ALphA"
	viewAction(t, v, "filter", Args{Text: &q}, "")
	if s := screen(v); !strings.Contains(s, "alpha.txt") || strings.Contains(s, "omega.log") || !strings.Contains(s, `"key": 42`) {
		t.Fatal(s)
	}
	viewAction(t, v, "select_next", Args{}, "conflict")
	viewAction(t, v, "select_first", Args{}, "")
	if v.Filter != q || v.Index != 0 || !strings.Contains(screen(v), "first") {
		t.Fatal(screen(v))
	}
	viewAction(t, v, "select_previous", Args{}, "conflict")
	viewAction(t, v, "clear_filter", Args{}, "")
	screen(v)
	v.PointAt(Point{X: 1, Y: 3})
	if v.Index != 2 || !strings.Contains(screen(v), "third") {
		t.Fatal(screen(v))
	}
	viewAction(t, v, "select_next", Args{}, "conflict")
	viewAction(t, v, "toggle_header", Args{}, "conflict")
	viewAction(t, v, "toggle_hex", Args{}, "")
	viewAction(t, v, "toggle_wrap", Args{}, "conflict")
	viewAction(t, v, "toggle_line_numbers", Args{}, "conflict")
	if err := v.Load(items[:1], 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"filter", "select_first", "toggle_navigator", "go_parent", "open_entry"} {
		viewAction(t, v, name, Args{}, "conflict")
	}
}

func exampleArchive(t *testing.T, format string) string {
	t.Helper()
	var buf bytes.Buffer
	check := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	files := []struct{ name, body string }{{"one.txt", "first member"}, {"inner/two.json", `{"number":42}`}}
	switch format {
	case "zip":
		z := zip.NewWriter(&buf)
		for _, f := range files {
			w, e := z.Create(f.name)
			check(e)
			_, e = w.Write([]byte(f.body))
			check(e)
		}
		check(z.Close())
	case "tar", "tgz":
		var sink io.Writer = &buf
		var g *gzip.Writer
		if format == "tgz" {
			g = gzip.NewWriter(&buf)
			sink = g
		}
		w := tar.NewWriter(sink)
		for _, f := range files {
			check(w.WriteHeader(&tar.Header{Name: f.name, Mode: 0600, Size: int64(len(f.body))}))
			_, e := w.Write([]byte(f.body))
			check(e)
		}
		check(w.Close())
		if g != nil {
			check(g.Close())
		}
	}
	return buf.String()
}

// covers: TREE-NAV-001
func TestViewerCollections(t *testing.T) {
	for _, format := range []string{"zip", "tar", "tgz", "directory"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			var source Item
			if format == "directory" {
				sub := t.TempDir()
				viewItem(t, sub, "one.txt", "first member")
				viewItem(t, sub, "two.json", `{"number":42}`)
				source = Item{Path: sub, Kind: format}
			} else {
				source = viewItem(t, dir, "bundle."+format, exampleArchive(t, format))
			}
			v := new(Viewer)
			if err := v.Load([]Item{source}, 0); err != nil {
				t.Fatal(err)
			}
			if s := screen(v); !strings.Contains(s, "two.json") {
				t.Fatal(s)
			}
			viewAction(t, v, "go_parent", Args{}, "conflict")
			viewAction(t, v, "select_previous", Args{}, "conflict")
			viewAction(t, v, "open_entry", Args{}, "")
			if !strings.Contains(screen(v), "first member") {
				t.Fatal(screen(v))
			}
			viewAction(t, v, "select_next", Args{}, "")
			if !strings.Contains(screen(v), `"number": 42`) {
				t.Fatal(screen(v))
			}
			viewAction(t, v, "go_parent", Args{}, "")
			viewAction(t, v, "open_entry", Args{}, "")
			if !strings.Contains(screen(v), `"number": 42`) {
				t.Fatal(screen(v))
			}
			viewAction(t, v, "go_parent", Args{}, "")
			q := "nope"
			viewAction(t, v, "filter", Args{Text: &q}, "")
			viewAction(t, v, "open_entry", Args{}, "conflict")
			items := []Item{source, viewItem(t, dir, "another", "outer")}
			if err := v.Load(items, 0); err != nil {
				t.Fatal(err)
			}
			viewAction(t, v, "open_entry", Args{}, "")
			viewAction(t, v, "go_parent", Args{}, "")
			viewAction(t, v, "select_next", Args{}, "")
			if !strings.Contains(screen(v), "outer") {
				t.Fatal(screen(v))
			}
			if _, e := os.Stat(filepath.Join(dir, "inner")); !os.IsNotExist(e) {
				t.Fatal("unexpected extraction")
			}
		})
	}
}
