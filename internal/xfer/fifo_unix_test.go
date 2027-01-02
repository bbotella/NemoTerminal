// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package xfer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// covers: FS-UP-002
func TestNoFIFO(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, "d", "file"), "payload", 0600)
	if err := syscall.Mkfifo(filepath.Join(src, "d", "pipe"), 0o600); err != nil {
		t.Fatal("no FIFO:", err)
	}
	b, p := pack(t, filepath.Join(src, "d"))
	p.Dest, p.Into = dst, true
	if p.Entries != 2 || p.Size != 7 {
		t.Fatalf("counted %+v", p)
	}
	if err := Receive(b, p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "d", "pipe")); err == nil {
		t.Error("the FIFO was copied")
	}
}
