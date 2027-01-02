// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// peerTestListener listens on a fresh socket and wraps it in a peerListener
// that admits only uid.
func peerTestListener(t *testing.T, uid int) (*peerListener, string) {
	t.Helper()
	path := filepath.Join(shortDir(t), "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	pl := &peerListener{Listener: ln, uid: uid, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { pl.Close() })
	return pl, path
}

// covers: SRV-LISTEN-003
func TestPeerListenerRefusesOtherUID(t *testing.T) {
	// The listener believes the server runs as another user, so this
	// process is a foreign peer.
	pl, path := peerTestListener(t, os.Getuid()+1)
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := pl.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// The server closes the connection before reading anything: an upgrade
	// request gets no reply, only end of file.
	_, _ = c.Write([]byte("GET /api/control HTTP/1.1\r\nHost: rex\r\n\r\n"))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := c.Read(make([]byte, 64))
	if n != 0 || err == nil {
		t.Fatalf("read from refused connection = %d bytes, %v; want 0 bytes and EOF", n, err)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("connection from another uid was left open")
	}
	select {
	case ac := <-accepted:
		ac.Close()
		t.Fatal("Accept returned a connection from another uid")
	case <-time.After(100 * time.Millisecond):
	}
}

// covers: SRV-LISTEN-003
func TestPeerListenerAdmitsOwnUIDWithPrincipal(t *testing.T) {
	pl, path := peerTestListener(t, os.Getuid())
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := pl.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var sc net.Conn
	select {
	case sc = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("connection from the server's own uid was not accepted")
	}
	defer sc.Close()
	p, err := peerPrincipal(sc)
	if err != nil {
		t.Fatal(err)
	}
	if p.UID != os.Getuid() || p.GID != os.Getgid() || p.PID != os.Getpid() {
		t.Errorf("principal = %+v, want uid %d gid %d pid %d", p, os.Getuid(), os.Getgid(), os.Getpid())
	}
	b, _ := json.Marshal(p)
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	want := map[string]any{
		"kind": "peer", "transport": "unix", "display": "uid " + strconv.Itoa(os.Getuid()),
		"uid": float64(os.Getuid()), "gid": float64(os.Getgid()), "pid": float64(os.Getpid()),
	}
	if addr := sc.RemoteAddr().String(); addr != "" {
		want["remote_addr"] = addr
	}
	if len(got) != len(want) {
		t.Errorf("principal JSON = %s, want exactly the keys %v", b, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("principal %s = %v, want %v (%s)", k, got[k], v, b)
		}
	}
}
