// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build networktest

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/mesh"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

const domain = "test.nemo.example"
const dns = "studio." + domain

// The child uses the same service and stream protocol, with a temporary
// certificate in place of public ACME. Neither the test issuer nor its
// environment variable exists in a shipped helper.
func TestNetworkChild(t *testing.T) {
	if os.Getenv("NEMO_TEST_NETWORK_CHILD") == "" {
		t.Skip("requires inherited fixture pipes")
	}
	var in, out uintptr
	if _, e := fmt.Sscanf(os.Getenv("REX_PLUGIN_PIPES"), "%d,%d", &in, &out); e != nil {
		t.Fatal(e)
	}
	r, w := os.NewFile(in, "input"), os.NewFile(out, "output")
	defer r.Close()
	defer w.Close()
	dir := os.Getenv("NEMO_TEST_NETWORK_CHILD")
	netns.SetEnabled(false)
	if b, err := os.ReadFile(filepath.Join(dir, "relay.pem")); err == nil {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(b) {
			t.Fatal("relay trust")
		}
		x509.SetFallbackRoots(roots)
	}
	if e := serve(r, w, func(name string) service {
		if name == "tailscale" {
			cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert"), filepath.Join(dir, "key"))
			if err != nil {
				t.Fatal(err)
			}
			return &embedded{certificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
		}
		return serviceFor(name)
	}); e != nil {
		t.Fatal(e)
	}
}

func fixtureCert(t *testing.T, dir string) *x509.CertPool {
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(17), DNSNames: []string{dns}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	k, e := x509.MarshalPKCS8PrivateKey(priv)
	if e != nil {
		t.Fatal(e)
	}
	write := func(name, typ string, data []byte) []byte {
		b := pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: data})
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
		return b
	}
	write("key", "PRIVATE KEY", k)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(write("cert", "CERTIFICATE", der)) {
		t.Fatal("fixture certificate")
	}
	return roots
}

func testCommand(t *testing.T) func(string) []string {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return func(string) []string { return []string{exe, "-test.run=^TestNetworkChild$"} }
}
func tailState(t *testing.T, g *mesh.Gateway, wait func(proto.TailscaleStatus) bool) proto.TailscaleStatus {
	t.Helper()
	until := time.Now().Add(25 * time.Second)
	for {
		s := g.TailStatus(true)
		if wait(s) {
			return s
		}
		if time.Now().After(until) || s.Error != "" {
			t.Fatalf("node state %s DNS %s HTTPS %v error %s", s.State, s.DNSName, s.HTTPS, s.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// covers: NET-PROCESS-001, NET-LOCAL-001, NET-TAIL-001, NET-TAIL-002
func TestTailnetTraffic(t *testing.T) {
	if buildfeatures.HasLogTail || buildfeatures.HasNetLog {
		t.Fatal("run with the networking release tags")
	}
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	dir := t.TempDir()
	roots := fixtureCert(t, dir)
	t.Setenv("NEMO_TEST_NETWORK_CHILD", dir)
	ctl := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: domain, Logf: logger.Discard}
	ctl.HTTPTestServer = httptest.NewUnstartedServer(ctl)
	ctl.HTTPTestServer.Start()
	defer ctl.HTTPTestServer.Close()
	url := ctl.HTTPTestServer.URL
	g := mesh.New(mesh.Config{Policy: mesh.Policy{Tail: true}, Command: testCommand(t), Dir: filepath.Join(dir, "network"), ControlURL: url})
	defer g.Close()
	other := &tsnet.Server{Dir: filepath.Join(dir, "other"), Hostname: "remote", ControlURL: url, Logf: logger.Discard, UserLogf: logger.Discard}
	defer other.Close()
	s := proto.TailscaleOptions{Hostname: "studio", AllowMembers: true, Outbound: true}
	if _, e := g.Tailscale(ctx, "enable", s); e != nil {
		t.Fatal(e)
	}
	if _, e := other.Up(ctx); e != nil {
		t.Fatal("client enrollment", e)
	}
	loaded := func(s proto.TailscaleStatus) bool {
		return s.State == "running" && s.HTTPS != nil && s.HTTPS.URL == "https://"+dns
	}
	tailState(t, g, loaded)
	if ctl.NumNodes() != 2 {
		t.Fatal("expected exactly two test nodes")
	}
	var target string
	for _, n := range ctl.AllNodes() {
		if strings.TrimSuffix(n.Name, ".") == dns {
			target = net.JoinHostPort(n.Addresses[0].Addr().String(), "443")
		}
	}
	if target == "" {
		t.Fatal("missing server address")
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, e := g.Accept()
		if e == nil {
			accepted <- c
		}
	}()
	raw, e := other.Dial(ctx, "tcp", target)
	if e != nil {
		t.Fatal("tailnet connection", e)
	}
	defer raw.Close()
	tlsConn := tls.Client(raw, &tls.Config{ServerName: dns, RootCAs: roots, MinVersion: tls.VersionTLS12})
	_ = tlsConn.SetDeadline(time.Now().Add(15 * time.Second))
	if e := tlsConn.HandshakeContext(ctx); e != nil {
		t.Fatal("server TLS", e)
	}
	defer tlsConn.Close()
	var incoming net.Conn
	select {
	case incoming = <-accepted:
	case <-ctx.Done():
		t.Fatal("no incoming stream")
	}
	defer incoming.Close()
	id, ok := incoming.(*mesh.Connection).Identity()
	if !ok || id.Kind != "tailscale" || id.UserID == "" || id.NodeID == "" || id.Namespace >= -1 {
		t.Fatal("missing transport identity")
	}
	if _, e := tlsConn.Write([]byte("inside")); e != nil {
		t.Fatal(e)
	}
	_ = incoming.SetReadDeadline(time.Now().Add(5 * time.Second))
	var data [6]byte
	if _, e = io.ReadFull(incoming, data[:]); e != nil || string(data[:]) != "inside" {
		t.Fatal("incoming transfer", e)
	}
	ln, e := other.Listen("tcp", ":7297")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	go func() {
		if conn, e := ln.Accept(); e == nil {
			defer conn.Close()
			_, _ = conn.Write([]byte("return"))
		}
	}()
	conn, e := g.DialTail(ctx, "remote."+domain+":7297")
	if e != nil {
		t.Fatal("outbound", e)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, e = io.ReadFull(conn, data[:]); e != nil || string(data[:]) != "return" {
		t.Fatal("outgoing transfer", e)
	}
	conn.Close()
	// Testcontrol assigns each server a distinct user. Switching to
	// owner-only must revoke the second user's established connection.
	if _, e := g.Tailscale(ctx, "enable", proto.TailscaleOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, ok := incoming.(*mesh.Connection).Identity(); ok {
		t.Fatal("old user retained access")
	}
	if _, e = g.DialTail(ctx, "remote."+domain+":7297"); e == nil {
		t.Fatal("outbound connection enabled")
	}
	if _, e := g.Tailscale(ctx, "disable", s); e != nil {
		t.Fatal(e)
	}
	// Logout while disabled has no active node and preserves its login.
	if _, e := g.Tailscale(ctx, "logout", proto.TailscaleOptions{}); e != nil || g.TailStatus(true).State != "disabled" {
		t.Fatal("logout while disabled", e)
	}
	if _, e := g.Tailscale(ctx, "enable", proto.TailscaleOptions{}); e != nil {
		t.Fatal(e)
	}
	tailState(t, g, loaded)
	if ctl.NumNodes() != 2 {
		t.Fatal("disable lost the saved login")
	}
	if _, e := g.Tailscale(ctx, "rename", proto.TailscaleOptions{Hostname: "renamed"}); e != nil {
		t.Fatal(e)
	}
	// Testcontrol records a hostname update but assigns the MagicDNS
	// FQDN only at registration. First verify the real update reached the
	// controller. Then publish its corresponding DNS record explicitly.
	changed := false
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until) && !changed; {
		for _, n := range ctl.AllNodes() {
			if n.Hostinfo.Valid() && n.Hostinfo.Hostname() == "renamed" {
				changed = true
				x := n.Clone()
				x.Name = "renamed." + domain + "."
				ctl.UpdateNode(x)
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !changed {
		t.Fatal("hostname was not submitted to the coordination server")
	}
	tailState(t, g, func(s proto.TailscaleStatus) bool {
		return s.DNSName == "renamed."+domain && s.HTTPS != nil && s.HTTPS.URL == "https://renamed."+domain
	})
	if _, e := g.Tailscale(ctx, "logout", s); e != nil {
		t.Fatal(e)
	}
	if g.TailStatus(true).State != "disabled" {
		t.Fatal("logout did not stop the node")
	}
}
