// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// echoServer answers each line with "echo:" and the line.
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					c.Write([]byte("echo:" + line))
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// roundTrip sends one line through addr and reports whether the echo came.
func roundTrip(addr, msg string) bool {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(msg + "\n")); err != nil {
		return false
	}
	got, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && got == "echo:"+msg+"\n"
}

type tunnelInfo struct {
	BlockID string `json:"block_id"`
	Flavor  string `json:"flavor"`
	Owner   string `json:"owner"`
}

func tunnelOf(t *testing.T, c *clientcore.Conn, sid string) tunnelInfo {
	t.Helper()
	var bl struct {
		Blocks []tunnelInfo `json:"blocks"`
	}
	ghCall(t, c, "session.list_blocks", map[string]any{"session_id": sid}, &bl)
	for _, b := range bl.Blocks {
		if strings.Contains(b.Flavor, "tunnel") {
			return b
		}
	}
	t.Fatal("no tunnel block")
	return tunnelInfo{}
}

func tunnelOwner(t *testing.T, c *clientcore.Conn, sid string) string {
	return tunnelOf(t, c, sid).Owner
}
func tunnelBlock(t *testing.T, c *clientcore.Conn, sid string) string {
	return tunnelOf(t, c, sid).BlockID
}

// When its connection drops, forward new connects again, takes its client
// back, and its forwards go on carrying.
//
// covers: FWD-CLI-NEW-003
func TestForwardReconnects(t *testing.T) {
	var sock string
	g, c := ghosttyServerWith(t, func(dir string, cfg *server.Config) { sock = cfg.Listen })
	sid, _ := ghSession(t, c)
	p, psock := newCutProxy(t, sock)
	g.server = psock
	echo := echoServer(t)
	_, port, _ := net.SplitHostPort(echo)
	spec, err := parseForward("0:127.0.0.1:"+port, false)
	if err != nil {
		t.Fatal(err)
	}
	addrs := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- runForwards(context.Background(), g, sid, []*fwdSpec{spec}, func(_ *forwarder, a string) { addrs <- a })
	}()
	var addr string
	select {
	case addr = <-addrs:
	case err := <-done:
		t.Fatalf("forward new ended: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the forward never listened")
	}
	if !roundTrip(addr, "one") {
		t.Fatal("no echo through the forward")
	}
	owner := tunnelOwner(t, c, sid)
	if owner == "" {
		t.Fatal("the tunnel block has no owner")
	}

	p.cut()
	deadline := time.Now().Add(10 * time.Second)
	for !roundTrip(addr, "two") {
		if time.Now().After(deadline) {
			t.Fatal("the forward did not carry again after the connection dropped")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The same client came back: the block's owner has not changed.
	if got := tunnelOwner(t, c, sid); got != owner {
		t.Errorf("the tunnel block's owner went from %q to %q", owner, got)
	}
	tunnel := tunnelBlock(t, c, sid)
	// Closing its last forward ends the run.
	ghCall(t, c, "block.close", map[string]any{"session_id": sid, "block_id": tunnel}, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("forward new: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("forward new did not end after its block closed")
	}
}
