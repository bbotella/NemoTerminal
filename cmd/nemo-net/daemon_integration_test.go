// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build networktest && linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/mesh"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

// Run a read-only LocalAPI fixture over a Unix socket. A normal test
// user verifies rejection of unprivileged peers. Inside a rootless
// container, UID 0 also exercises the trusted Serve proxy path.
// covers: NET-TAIL-003, NET-LOCAL-001, NET-PROCESS-001
func TestHostDaemonTraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("NEMO_TEST_NETWORK_CHILD", dir)
	api, proxy := filepath.Join(dir, "api.sock"), filepath.Join(dir, "serve.sock")
	ln, e := net.Listen("unix", api)
	if e != nil {
		t.Fatal(e)
	}
	var offline atomic.Bool
	var lookups, unexpected atomic.Int32
	const login = "owner@studio.example"
	service := &http.Server{ReadHeaderTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get("Authorization") == "" {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/localapi/v0/status":
				st := ipnstate.Status{Self: &ipnstate.PeerStatus{ID: "studio", UserID: 10}, BackendState: "Running", TailscaleIPs: []netip.Addr{addr("100.64.10.10")}}
				if offline.Load() {
					st.BackendState = "Stopped"
				}
				_ = json.NewEncoder(w).Encode(st)
				return
			case "/localapi/v0/whois":
				if r.URL.Query().Get("addr") == "100.64.10.11:0" {
					lookups.Add(1)
					_ = json.NewEncoder(w).Encode(apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: "client", User: 10}, UserProfile: &tailcfg.UserProfile{ID: 10, LoginName: login}})
					return
				}
			}
		}
		unexpected.Add(1)
		http.Error(w, "unexpected request", http.StatusForbidden)
	})}
	go service.Serve(ln)
	defer service.Close()
	g := mesh.New(mesh.Config{Command: testCommand(t), Dir: filepath.Join(dir, "mesh"), Policy: mesh.Policy{Tail: true}})
	defer g.Close()
	ep := "tailnet-serve://" + proxy
	if e := g.StartHost(ctx, mesh.HostOptions{Socket: api, Listen: []string{ep}}); e != nil {
		t.Fatal(e)
	}
	check := func(up bool) {
		t.Helper()
		until := time.Now().Add(8 * time.Second)
		for time.Now().Before(until) && ctx.Err() == nil {
			ls := g.Listeners()
			st, e := os.Stat(proxy)
			if up && e == nil && st.Mode()&os.ModeSocket != 0 && st.Mode().Perm() == 0600 && len(ls) == 1 && ls[0].Endpoint == ep && ls[0].Admission == "tailnet_owner" {
				return
			}
			if !up && errors.Is(e, os.ErrNotExist) && len(ls) == 0 {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("host proxy did not reach running=%v", up)
	}
	check(true)
	c, e := net.DialTimeout("unix", proxy, 3*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	_, e = io.WriteString(c, "GET /api/control HTTP/1.1\r\nHost: studio.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nX-Forwarded-For: 100.64.10.11\r\nTailscale-User-Login: "+login+"\r\n\r\n")
	var peer *mesh.Connection
	if os.Geteuid() == 0 {
		if e != nil {
			t.Fatal(e)
		}
		accepted := make(chan net.Conn, 1)
		go func() { c, _ := g.Accept(); accepted <- c }()
		select {
		case remote := <-accepted:
			if remote == nil {
				t.Fatal("proxy connection closed")
			}
			peer = remote.(*mesh.Connection)
		case <-time.After(5 * time.Second):
			t.Fatal("no incoming Serve connection")
		}
		defer peer.Close()
		_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
		id, ok := peer.Identity()
		if !ok || id.Login != login || id.NodeID != "client" || id.UserID != "10" || id.Kind != "tailscale" || lookups.Load() != 1 {
			t.Fatal("wrong Serve identity")
		}
		req, e := http.ReadRequest(bufio.NewReader(peer))
		if e != nil {
			t.Fatal(e)
		}
		req.Body.Close()
		if req.Header.Get("Tailscale-User-Login") != "" || req.Header.Get("X-Forwarded-For") != "" || req.URL.Path != "/api/control" {
			t.Fatal("incorrect forwarded request")
		}
		if _, e := peer.Write([]byte("ok")); e != nil {
			t.Fatal(e)
		}
		var answer [2]byte
		if _, e := io.ReadFull(c, answer[:]); e != nil || string(answer[:]) != "ok" {
			t.Fatal("no return traffic")
		}
		t.Log("verified privileged Serve proxy, daemon identity and response")
	} else {
		var b [1]byte
		if _, err := c.Read(b[:]); err == nil || errors.Is(err, os.ErrDeadlineExceeded) || lookups.Load() != 0 {
			t.Fatal("unprivileged proxy accepted")
		}
		t.Log("verified unprivileged proxy rejection")
	}
	offline.Store(true)
	check(false)
	if peer != nil {
		if _, ok := peer.Identity(); ok {
			t.Fatal("retained offline node")
		}
	}
	offline.Store(false)
	check(true)
	if e := g.Close(); e != nil {
		t.Fatal(e)
	}
	check(false)
	if unexpected.Load() != 0 {
		t.Fatal("unexpected LocalAPI operation")
	}
	if st, e := os.Stat(api); e != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatal("host socket disturbed")
	}
}
