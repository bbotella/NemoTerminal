// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build networktest

package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// Run each TLS client fixture in its own test process. The fallback root
// is process-wide and must never affect another test or production code.
// covers: NET-TAIL-001, NET-TAIL-002, NET-LOCAL-001, NET-PROCESS-001
func TestTailnetSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	if os.Getenv("NEMO_TEST_SESSION_CHILD") != "yes" {
		exe, e := os.Executable()
		if e != nil {
			t.Fatal(e)
		}
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTailnetSession$", "-test.timeout=60s")
		cmd.Env = append(os.Environ(), "NEMO_TEST_SESSION_CHILD=yes", "GODEBUG=x509usefallbackroots=1")
		if result, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("session test failed %v %.1100s", e, result)
		}
		return
	}
	if buildfeatures.HasLogTail || buildfeatures.HasNetLog {
		t.Fatal("requires release tags")
	}
	netns.SetEnabled(false)
	parent := ""
	if runtime.GOOS != "windows" {
		parent = "/tmp"
	}
	dir, e := os.MkdirTemp(parent, "nt-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	x509.SetFallbackRoots(fixtureCert(t, dir))
	t.Setenv("NEMO_TEST_NETWORK_CHILD", dir)
	ctl := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: domain, Logf: logger.Discard}
	ctl.HTTPTestServer = httptest.NewUnstartedServer(ctl)
	ctl.HTTPTestServer.Start()
	t.Cleanup(ctl.HTTPTestServer.Close)
	_, host := personal(t, ctx, filepath.Join(dir, "s"), "")
	local, guest := personal(t, ctx, filepath.Join(dir, "c"), "")
	start := func(c *clientcore.Conn, name string, out bool) {
		t.Helper()
		if e := c.Call(ctx, "session.attach_all", object{"event_scope": "session"}, nil); e != nil {
			t.Fatal(e)
		}
		settings := proto.TailscaleOptions{Hostname: name, ControlURL: ctl.HTTPTestServer.URL, AllowMembers: true, Outbound: out}
		if e := c.Call(ctx, "server.tailscale.enable", settings, nil); e != nil {
			t.Fatal(e)
		}
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				t.Fatal("no HTTPS status event for", name)
			case event, ok := <-c.Events():
				if !ok {
					t.Fatal("lost the local connection")
				}
				var m struct {
					Type    string
					Payload proto.TailnetReply
				}
				if json.Unmarshal(event.Payload, &m) != nil || m.Type != "tailscale_status_changed" {
					continue
				}
				st := m.Payload.Status
				if st.Error != "" {
					t.Fatal("node error", st.Error)
				}
				if st.State == "running" && st.HTTPS != nil && st.HTTPS.URL == "https://"+name+"."+domain {
					return
				}
			}
		}
	}
	start(host, "studio", false)
	start(guest, "tablet", true)
	if ctl.NumNodes() != 2 {
		t.Fatal("unexpected enrollment count")
	}
	ep, e := clientcore.ParseEndpoint("tailscale://" + dns)
	if e != nil {
		t.Fatal(e)
	}
	ep.NetworkSocket = local.Endpoint().Address
	remote, e := clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo("tailnet"))
	if e != nil {
		t.Fatal("encrypted client connection", e)
	}
	defer remote.Close()
	var who struct {
		Principal struct {
			Kind, Node string
			User       string `json:"user_id"`
			UID        *int
		}
	}
	if e := remote.Call(ctx, "server.whoami", nil, &who); e != nil || who.Principal.Kind != "tailscale" || who.Principal.User == "" || who.Principal.UID != nil || !strings.HasPrefix(who.Principal.Node, "tablet.") {
		t.Fatal("tailnet identity", e)
	}
	var status struct {
		Pairing   json.RawMessage
		Tailscale proto.TailscaleStatus
	}
	if e := remote.Call(ctx, "server.status", nil, &status); e != nil || status.Pairing != nil || status.Tailscale.AuthURL != "" || status.Tailscale.State != "running" {
		t.Fatal("bad remote status", e)
	}
	if e := remote.Call(ctx, "server.tailscale.disable", nil, nil); e == nil {
		t.Fatal("remote network management allowed")
	}
	sid, bid := newTerminal(t, ctx, remote)
	stream, e := remote.OpenTerminal(ctx, sid, bid)
	if e != nil {
		t.Fatal("terminal over Tailscale", e)
	}
	defer stream.Close()
	if data, e := stream.ReadRaw(ctx); e != nil || len(data) == 0 {
		t.Fatal("missing terminal snapshot", e)
	}
	if e := host.Call(ctx, "server.tailscale.disable", nil, nil); e != nil {
		t.Fatal(e)
	}
	select {
	case <-remote.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("remote client not disconnected")
	}
	// The control socket and data ticket travel over separate tunnels.
	// Drain any last frames and verify that the data socket also closed.
	end, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	for {
		if _, e := stream.ReadRaw(end); e != nil {
			if end.Err() != nil {
				t.Fatal("remote terminal not disconnected")
			}
			break
		}
	}
	if e := host.Call(ctx, "session.attach", object{"session_id": sid}, nil); e != nil {
		t.Fatal("lost local session", e)
	}
	if e := guest.Call(ctx, "server.tailscale.logout", nil, nil); e != nil {
		t.Fatal("logout", e)
	}
}
