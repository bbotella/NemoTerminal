// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"compress/flate"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/difftest"
)

// shortDir returns a temp dir short enough for a Unix socket path.
func shortDir(t *testing.T) string {
	d, err := os.MkdirTemp("", "sp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestClearStale(t *testing.T) {
	dir := shortDir(t)

	if err := clearStale(filepath.Join(dir, "missing.sock")); err != nil {
		t.Fatalf("missing path: %v", err)
	}

	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearStale(file); err == nil {
		t.Fatal("regular file accepted")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("regular file removed")
	}

	if err := clearStale(dir); err == nil {
		t.Fatal("directory accepted")
	}

	live := filepath.Join(dir, "live.sock")
	ln, err := net.Listen("unix", live)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := clearStale(live); err == nil || !strings.Contains(err.Error(), "listening") {
		t.Fatalf("live socket: %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("live socket removed")
	}

	stale := filepath.Join(dir, "stale.sock")
	l2, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	l2.(*net.UnixListener).SetUnlinkOnClose(false)
	l2.Close()
	if err := clearStale(stale); err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatal("stale socket kept")
	}
}

func TestRealSocketsRefused(t *testing.T) {
	for _, p := range difftest.DefaultSockets() {
		if difftest.CheckIsolated(p) == nil {
			t.Errorf("%s accepted", p)
		}
	}
}

func deflate(t *testing.T, s string) []byte {
	var b bytes.Buffer
	w, _ := flate.NewWriter(&b, flate.BestCompression)
	w.Write([]byte(s))
	w.Flush()
	out := b.Bytes()
	return bytes.TrimSuffix(out, []byte{0, 0, 0xff, 0xff})
}

func TestInflate(t *testing.T) {
	data, kind := inflate(deflate(t, `{"type":"hello"}`), "ws-text")
	if string(data) != `{"type":"hello"}` || kind != "ws-text deflated" {
		t.Fatalf("got %q %q", data, kind)
	}
	// Corrupt input: the raw payload is kept and the error is named.
	raw := []byte{0xff, 0xff, 0xff}
	data, kind = inflate(raw, "ws-text")
	if !bytes.Equal(data, raw) || !strings.Contains(kind, "deflate-failed") || !strings.Contains(kind, "err=") {
		t.Fatalf("got %q %q", data, kind)
	}
}
