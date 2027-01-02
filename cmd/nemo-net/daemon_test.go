// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

// covers: NET-TAIL-003
func TestHostDaemonEndpoints(t *testing.T) {
	ips := []netip.Addr{addr("100.66.10.11"), addr("fd7a:115c:a1e0::3")}
	addresses, serve, e := hostAddresses("tailnet://:7297", ips)
	if e != nil || serve || strings.Join(addresses, ",") != "100.66.10.11:7297,[fd7a:115c:a1e0::3]:7297" {
		t.Fatal(addresses, e)
	}
	for _, bad := range []string{"tailnet://0.0.0.0:7297", "tailnet://host:7297", "tailnet://:0", "tailnet://:65536", "tailnet://:18/path", "tailnet-serve://host/path", "tailnet-serve:///", "tailnet-serve://relative", "tailnet-serve:///path/../path", "tailnet-serve:///tmp/a%00b", "https://:72"} {
		if _, _, e := hostAddresses(bad, ips); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, _, e := hostAddresses("tailnet://:20", []netip.Addr{addr("0.0.0.0")}); e == nil {
		t.Fatal("wildcard listener")
	}
	if a, serve, e := hostAddresses("tailnet-serve:///var/run/nemo/proxy.sock", ips); e != nil || !serve || len(a) != 1 || a[0] != "/var/run/nemo/proxy.sock" {
		t.Fatal(a, e)
	}
}

// covers: NET-LOCAL-001, NET-TAIL-003
func TestServeSocket(t *testing.T) {
	local, other := net.Pipe()
	defer local.Close()
	defer other.Close()
	_ = other.SetDeadline(time.Now().Add(4 * time.Second))
	if trustedProxy(local) {
		t.Fatal("non-Unix peer trusted")
	}
	// The parser runs only after a kernel credentials check in production.
	go func() {
		_, _ = io.WriteString(other, "GET /api/control HTTP/1.1\r\nHost: test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nX-Forwarded-For: 100.64.10.11\r\nTailscale-User-Login: owner@example.org\r\n\r\nnext")
	}()
	c, addr, name, e := proxyRequest(local)
	if e != nil || addr != "100.64.10.11:0" || name != "owner@example.org" {
		t.Fatal("missing proxy information", e)
	}
	reader := bufio.NewReader(c)
	r, e := http.ReadRequest(reader)
	if e != nil || r.URL.Path != "/api/control" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Tailscale-User-Login") != "" {
		t.Fatal("bad proxy request", e)
	}
	r.Body.Close()
	var b [4]byte
	if _, e := io.ReadFull(reader, b[:]); e != nil || string(b[:]) != "next" {
		t.Fatal("lost early bytes", e)
	}
}

// covers: NET-TAIL-002
func TestOutboundNodes(t *testing.T) {
	k := key.NewNode().Public()
	st := &ipnstate.Status{BackendState: "Running", MagicDNSSuffix: "test.example", Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		k: {DNSName: "work.test.example.", TailscaleIPs: []netip.Addr{addr("100.65.6.7")}},
	}}
	for _, s := range []string{"work:443", "work.test.example:443", "100.65.6.7:443"} {
		if dial, ok := tailAddress(st, s); !ok || dial != "100.65.6.7:443" {
			t.Errorf("dial %s", s)
		}
	}
	for _, s := range []string{"work:0", "work:65536", "work:abc", "internet.example:443", "127.0.0.1:80", "100.65.6.8:443"} {
		if _, ok := tailAddress(st, s); ok {
			t.Errorf("accepted %s", s)
		}
	}
	st.Peer[k].Expired = true
	if _, ok := tailAddress(st, "work:443"); ok {
		t.Fatal("expired peer")
	}
}
