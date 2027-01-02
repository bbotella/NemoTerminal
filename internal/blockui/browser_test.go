// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// covers: TREE-READ-001
func TestBrowserSelectionAndLinks(t *testing.T) {
	dir := t.TempDir()
	viewItem(t, dir, "alpha.txt", "hello")
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	for label, dst := range map[string]string{"afile": "alpha.txt", "adir": "folder", "broken": "missing"} {
		if err := os.Symlink(dst, filepath.Join(dir, label)); err != nil {
			t.Fatal(err)
		}
	}
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	b, e := (Folder{Dir: dir}).Read(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if b.Selection().Name != "folder" {
		t.Fatalf("links changed sort order: %+v", b.Selection())
	}
	for label, mime := range map[string]string{"afile": "text/plain", "adir": "inode/directory", "broken": ""} {
		res, _, e := b.Method("selected", Args{Path: label})
		if e != nil {
			t.Fatal(e)
		}
		v := res.(map[string]any)["items"].([]Item)[0]
		if v.Kind != "link" || v.MIME != mime || label == "afile" && (v.Size == nil || *v.Size != 5) {
			t.Errorf("item %+v", v)
		}
	}
	_, fx, pe := b.Method("open_entry", Args{Path: fifo})
	if pe != nil || fx.Copy != fifo || len(fx.Open) != 0 {
		t.Fatalf("special file result: %+v %v", fx, pe)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := (Folder{Dir: dir}).Read(ctx); e != context.Canceled {
		t.Fatal(e)
	}
}
