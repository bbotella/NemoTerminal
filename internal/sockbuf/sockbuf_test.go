// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sockbuf

import (
	"net"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestGrow(t *testing.T) {
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	Grow(c)
	if runtime.GOOS != "darwin" {
		return // Linux caps the size at net.core.wmem_max
	}
	raw, _ := c.(*net.UnixConn).SyscallConn()
	var got int
	raw.Control(func(fd uintptr) { got, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF) })
	if got < Size {
		t.Fatalf("send buffer %d, want at least %d", got, Size)
	}
	Grow(nil) // not a Unix connection: nothing happens
}
