// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build networktest

package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/server"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/net/netns"
	"tailscale.com/tstest/integration"
	"tailscale.com/types/logger"
)

func relayFixture(t *testing.T, dir string) string {
	t.Helper()
	if buildfeatures.HasLogTail || buildfeatures.HasNetLog {
		t.Fatal("requires release tags")
	}
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	relays := integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1")
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(relays)
	}))
	t.Cleanup(endpoint.Close)
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoint.Certificate().Raw})
	cert := filepath.Join(dir, "relay.pem")
	if e := os.WriteFile(cert, b, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("SSL_CERT_FILE", cert)
	t.Setenv("NEMO_TEST_NETWORK_CHILD", dir)
	t.Setenv("GODEBUG", "x509usefallbackroots=1")
	return endpoint.URL
}

func personal(t *testing.T, ctx context.Context, dir, relays string) (*server.Server, *clientcore.Conn) {
	t.Helper()
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	cfg := server.Config{Listen: localipc.Address(dir), StateDir: filepath.Join(dir, "state"), NetworkCommand: testCommand(t), PairRelayURL: relays}
	s, e := server.New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Listen(); e != nil {
		t.Fatal(e)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- s.Serve(ctx) }()
	t.Cleanup(func() {
		s.Stop()
		if e := <-stopped; e != nil {
			t.Error(e)
		}
	})
	c, e := clientcore.Dial(ctx, s.Endpoint(), clientcore.DefaultClientInfo("integration"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close() })
	return s, c
}

func newTerminal(t *testing.T, ctx context.Context, c *clientcore.Conn) (sid, bid string) {
	t.Helper()
	argv := []string{"/bin/sh", "-c", "echo transport-ready; sleep 40"}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd.exe", "/d", "/q", "/k", "echo transport-ready"}
	}
	block := object{"flavor": server.TerminalShellFlavor, "options": object{"command": argv}}
	var opened struct {
		SID     string `json:"session_id"`
		Windows []struct {
			IDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	args := object{"label": "pair", "initial_windows": []object{{"layout": object{"block": block}}}}
	if e := c.Call(ctx, "session.create", args, &opened); e != nil {
		t.Fatal(e)
	}
	if len(opened.Windows) != 1 || len(opened.Windows[0].IDs) != 1 {
		t.Fatal("session creation")
	}
	if e := c.Call(ctx, "session.attach", object{"session_id": opened.SID}, nil); e != nil {
		t.Fatal(e)
	}
	return opened.SID, opened.Windows[0].IDs[0]
}

// covers: NET-PAIR-001, NET-PAIR-002, NET-PROCESS-001, NET-LOCAL-001
func TestPairTraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	parent := ""
	if runtime.GOOS != "windows" {
		parent = "/tmp"
	}
	dir, e := os.MkdirTemp(parent, "np-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	relays := relayFixture(t, dir)
	a, owner := personal(t, ctx, filepath.Join(dir, "a"), relays)
	b, client := personal(t, ctx, filepath.Join(dir, "b"), relays)
	var offer proto.PairReply
	if e := owner.Call(ctx, "server.pairing.open", object{"name": "Studio"}, &offer); e != nil {
		t.Fatal("open", e)
	}
	var pending proto.JoinReply
	if e := client.Call(ctx, "nemo.pair.join", object{"link": offer.Link}, &pending); e != nil {
		t.Fatal("join", e)
	}
	var status proto.PairReply
	if e := owner.Call(ctx, "server.status", nil, &status); e != nil {
		t.Fatal(e)
	}
	req := status.Status.Request
	if req == nil || len(req.Code) != 6 || req.Code != pending.Code {
		t.Fatal("pending identity or code mismatch")
	}
	if e := owner.Call(ctx, "server.pairing.confirm", object{"device_id": req.DeviceID}, nil); e != nil {
		t.Fatal(e)
	}
	var joined proto.JoinReply
	if e := client.Call(ctx, "nemo.pair.complete", object{"id": pending.ID}, &joined); e != nil {
		t.Fatal("complete", e)
	}
	if joined.Name != "Studio" || len(joined.Endpoint) != 39 || !strings.HasPrefix(joined.Endpoint, "pair://") {
		t.Fatal("host reference")
	}
	ep, e := clientcore.ParseEndpoint(joined.Endpoint)
	if e != nil {
		t.Fatal(e)
	}
	ep.NetworkSocket = b.Endpoint().Address
	connect := func() *clientcore.Conn {
		c, e := clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo("paired"))
		if e != nil {
			t.Fatal("peer connection", e)
		}
		t.Cleanup(func() { c.Close() })
		var who struct{ Principal struct{ Kind string } }
		if e := c.Call(ctx, "server.whoami", nil, &who); e != nil || who.Principal.Kind != "paired_device" {
			t.Fatal("peer identity", e)
		}
		if e := c.Call(ctx, "server.pairing.open", nil, nil); e == nil {
			t.Fatal("remote administration allowed")
		}
		return c
	}
	first := connect()
	sid, bid := newTerminal(t, ctx, first)
	stream, e := first.OpenTerminal(ctx, sid, bid)
	if e != nil {
		t.Fatal("remote data", e)
	}
	if data, e := stream.ReadRaw(ctx); e != nil || len(data) == 0 {
		t.Fatal("terminal snapshot", e)
	}
	stream.Close()
	first.Close()
	owner.Close()
	client.Close()
	a.Stop()
	b.Stop()
	_, owner = personal(t, ctx, filepath.Join(dir, "a"), relays)
	b, _ = personal(t, ctx, filepath.Join(dir, "b"), relays)
	ep.NetworkSocket = b.Endpoint().Address
	for {
		var current proto.PairReply
		if e := owner.Call(ctx, "server.status", nil, &current); e != nil {
			t.Fatal(e)
		}
		if current.Status.State == "on" {
			break
		}
		if len(current.Status.Devices) != 1 || current.Status.Error != "" {
			t.Fatal("failed to restore authorized peer")
		}
		time.Sleep(100 * time.Millisecond)
	}
	next := connect()
	if e := owner.Call(ctx, "server.pairing.remove", object{"device_id": req.DeviceID}, nil); e != nil {
		t.Fatal(e)
	}
	select {
	case <-next.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("revocation left a stream active")
	}
	if e := owner.Call(ctx, "server.status", nil, nil); e != nil {
		t.Fatal("owner disconnected", e)
	}
}
