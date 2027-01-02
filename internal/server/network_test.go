// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

func TestNetworkProgram(t *testing.T) {
	far := os.Getenv("TEST_DEMO_SOCKET")
	if testPluginPipes != "3,4" || far == "" {
		return
	}
	in := json.NewDecoder(os.NewFile(3, "input"))
	out := json.NewEncoder(os.NewFile(4, "output"))
	var ep string
	for {
		var r struct {
			Type, Address, Token string
			ID                   int
			Endpoint             string `json:"data_endpoint"`
		}
		if in.Decode(&r) != nil {
			return
		}
		switch r.Type {
		case "hello":
			ep = r.Endpoint
			_ = out.Encode(o("type", "welcome", "api_revision", 77, "version", "test"))
			if far == "login" {
				_ = out.Encode(o("type", "net.status", "state", "needs_login", "auth_url", "https://example.invalid/login"))
			} else {
				_ = out.Encode(o("type", "net.status", "state", "running"))
			}
		case "net.dial":
			if r.Address != "demo://studio" {
				os.Exit(3)
			}
			c, err := net.Dial("unix", ep)
			if err != nil {
				os.Exit(4)
			}
			srv, err := net.Dial("unix", far)
			if err != nil {
				os.Exit(5)
			}
			key, _ := base64.RawURLEncoding.DecodeString(r.Token)
			_, _ = c.Write(append([]byte{1}, key...))
			_ = out.Encode(o("type", "reply", "id", r.ID, "result", o()))
			go func() { defer srv.Close(); _, _ = io.Copy(srv, c) }()
			go func() { defer c.Close(); _, _ = io.Copy(c, srv) }()
		case "shutdown":
			return
		}
	}
}

func networkFixture(t *testing.T, target string) (*testServer, clientcore.Endpoint) {
	t.Helper()
	bin, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	// CI and desktop sessions can set this independently of HOME.
	// Keep both discovery and installation inside this test's directory.
	config := filepath.Join(home, ".config")
	t.Setenv("XDG_CONFIG_HOME", config)
	path := filepath.Join(config, "rex", "net", "rex-net-demo")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	script := fmt.Sprintf("#!/bin/sh\nexport TEST_DEMO_SOCKET=%q GORACE=atexit_sleep_ms=0\nexec %q -test.run=^TestNetworkProgram$\n", target, bin)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	local := startServer(t, nil)
	ep, err := clientcore.ParseEndpoint("demo://studio")
	if err != nil {
		t.Fatal(err)
	}
	ep.NetworkSocket = local.ep.Address
	return local, ep
}

// covers: NET-HELPER-001
func TestNetworkPlugin(t *testing.T) {
	far := startServer(t, nil)
	local, ep := networkFixture(t, far.ep.Address)
	c := dial(t, local)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	peer, err := clientcore.Dial(ctx, ep, testInfo())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	var remote struct {
		ID string `json:"host_id"`
	}
	if e := peer.Call(ctx, "server.status", nil, &remote); e != nil || remote.ID != far.srv.hostID {
		t.Fatalf("destination %s, %v", remote.ID, e)
	}
	var status struct {
		Plugins []struct{ Network, State string } `json:"network_plugins"`
	}
	c.call("server.status", o(), &status)
	if len(status.Plugins) != 1 || status.Plugins[0].Network != "demo" || status.Plugins[0].State != "running" {
		t.Fatal(status)
	}
	local.srv.mu.Lock()
	policy := local.srv.devicePolicy
	local.srv.mu.Unlock()
	policy.NetworkPlugins.Allowed = false
	local.srv.applyDevicePolicy(policy)
	select {
	case <-peer.Done():
	case <-ctx.Done():
		t.Fatal("remote session did not close")
	}
	if bad, e := clientcore.Dial(ctx, ep, testInfo()); e == nil {
		bad.Close()
		t.Fatal("policy failed to block custom endpoint")
	}
	c.call("server.version", o(), nil)
}

// covers: NET-HELPER-001
func TestNetworkSignIn(t *testing.T) {
	_, ep := networkFixture(t, "login")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	peer, e := clientcore.Dial(ctx, ep, testInfo())
	if e == nil {
		peer.Close()
		t.Fatal("unexpected success")
	}
	if !strings.Contains(e.Error(), "https://example.invalid/login") {
		t.Fatal(e)
	}
}
