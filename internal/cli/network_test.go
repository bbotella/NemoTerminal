// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/bbotella/NemoTerminal/internal/mesh"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: NET-TAIL-001, NET-TAIL-003, NET-PROCESS-001
func TestNetworkStart(t *testing.T) {
	n := new(networkFlags)
	c := newServerStartCmd(&globals{})
	args := []string{"--tailscale", "--tailscale-hostname=desk", "--tailscale-auth-key-file=-", "--tailscale-allow-tailnet-members", "--tailscale-advertise-tag=tag:first", "--tailscale-advertise-tag=tag:second", "--extra-listen=tailnet://:7297", "--extra-listen=tailnet://:7298", "--pair-helper=native"}
	if e := c.ParseFlags(args); e != nil {
		t.Fatal(e)
	}
	c = &cobra.Command{}
	n.bind(c, true)
	if e := c.ParseFlags(args); e != nil {
		t.Fatal(e)
	}
	result, stdin, e := n.background(strings.NewReader("fake-fixture-only\n"))
	if e != nil {
		t.Fatal(e)
	}
	var run networkFlags
	c = &cobra.Command{}
	run.bind(c, true)
	if e := c.ParseFlags(result); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(strings.Join(result, " "), "fake-fixture-only") {
		t.Fatal("credential in command arguments")
	}
	opts, e := run.settings(stdin)
	if e != nil || opts.AuthKey != "fake-fixture-only" || len(opts.AdvertiseTags) != 2 || len(run.host.Listen) != 2 || !opts.AllowMembers || run.pairHelper != "native" {
		t.Fatal("lost network startup options")
	}
	for _, bad := range []string{"", "first\nsecond\n", strings.Repeat("x", 70000)} {
		if _, e := keyInput(strings.NewReader(bad), "-"); e == nil {
			t.Fatal("invalid key accepted")
		}
	}
	if e := qr(io.Discard, "https://desk.test.example"); e != nil {
		t.Fatal(e)
	}
}

// covers: NET-PAIR-001, NET-PAIR-002
func TestPairingSelectors(t *testing.T) {
	a := "nodekey:" + strings.Repeat("1", 64)
	b := "nodekey:" + strings.Repeat("2", 64)
	p := proto.PairingStatus{Devices: []proto.PairDevice{{ID: a, Name: "test"}, {ID: b, Name: "test"}}, Request: &proto.PairRequest{DeviceID: a, Code: "001234"}}
	if id, e := deviceID(p, "confirm", "001 234"); e != nil || id != a {
		t.Fatal("leading zeros not preserved")
	}
	if _, e := deviceID(p, "reject", "1234"); e == nil {
		t.Fatal("partial code")
	}
	if _, e := deviceID(p, "remove", "test"); e == nil {
		t.Fatal("ambiguous device")
	}
	if id, e := deviceID(p, "remove", "22222"); e != nil || id != b {
		t.Fatal("prefix")
	}
}

// covers: NET-TAIL-001, NET-TAIL-003, NET-PROCESS-001
func TestNetworkStartValidation(t *testing.T) {
	opts := networkFlags{pairHelper: "native", relayURL: "https://relay.example/map", host: mesh.HostOptions{Listen: []string{"tailnet://:7297", "tailnet://:7298"}}}
	if e := opts.validate(); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []networkFlags{
		{enabled: true, options: proto.TailscaleOptions{Hostname: "two labels"}},
		{pairHelper: "./rex-net-pair"}, {relayURL: "http://relay.example"},
		{options: proto.TailscaleOptions{ControlURL: "http://controller.example"}},
		{host: mesh.HostOptions{Listen: []string{"tailnet://:7297", "tailnet://:07297"}}},
		{host: mesh.HostOptions{Listen: []string{"tailnet://:7297", "tailnet://:99999"}}},
	} {
		if _, _, e := bad.background(strings.NewReader("")); e == nil {
			t.Fatal("invalid options accepted for a background server")
		}
	}
}
