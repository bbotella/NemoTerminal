// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package blockui

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
)

// covers: TREE-READ-001
func TestBrowserFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	b, err := (Folder{Dir: dir}).Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, fx, pe := b.Method("open_entry", Args{Path: fifo})
	if pe != nil || fx.Copy != fifo || len(fx.Open) != 0 {
		t.Fatalf("special file result: %+v %v", fx, pe)
	}
}
