// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build networktest

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"tailscale.com/types/key"
)

// covers: NET-PAIR-003, NET-LOCAL-001, DATA-GUEST-001, DATA-GUEST-002
func TestDirectGuestTraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	parent := ""
	if runtime.GOOS != "windows" {
		parent = "/tmp"
	}
	dir, e := os.MkdirTemp(parent, "ng-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	relays := relayFixture(t, dir)
	_, relay := personal(t, ctx, filepath.Join(dir, "host"), relays)
	visitorDir := filepath.Join(dir, "visitor")
	visitor, _ := personal(t, ctx, visitorDir, relays)
	sid, bid := newTerminal(t, ctx, relay)
	client := proto.NewID("client")
	device := key.NewNode()
	admission := object{"device_id": device.Public()}
	raw, _, e := relay.CallForClient(ctx, client, "server.pairing.admit", admission)
	if e != nil {
		t.Fatal("admission", e)
	}
	var offer struct{ Address string }
	if json.Unmarshal(raw, &offer) != nil || offer.Address == "" {
		t.Fatal("host supplied no address")
	}
	// A test client presents its own fresh device identity to its local
	// broker. No enrollment, trust list entry or invitation was created.
	ref := strings.Repeat("x", 32)
	file := filepath.Join(visitorDir, "state", "network", "peers", ref+".json")
	if e := privatefile.Write(file, object{"address": offer.Address, "key": device}); e != nil {
		t.Fatal(e)
	}
	ep, e := clientcore.ParseEndpoint("pair://" + ref)
	if e != nil {
		t.Fatal(e)
	}
	ep.NetworkSocket = visitor.Endpoint().Address
	if c, e := clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo("guest")); e == nil {
		c.Close()
		t.Fatal("guest opened control")
	}
	payload := object{"session_id": sid, "block_id": bid, "data_ref_id": proto.DataRefTerminal, "subprotocol": proto.DataTerminalNemo}
	issue := func(id string) string {
		_, tickets, e := relay.CallForClient(ctx, id, "data.connect", payload)
		if e != nil || len(tickets) != 1 {
			t.Fatal("expected one terminal grant", e)
		}
		return tickets[0].Ticket
	}
	open := func(token string) (*clientcore.DataConn, error) {
		return clientcore.DialData(ctx, ep, token, proto.DataTerminalNemo)
	}
	if dc, e := open(issue(proto.NewID("client"))); e == nil {
		dc.Close()
		t.Fatal("a different forwarded client was accepted")
	}
	token := issue(client)
	if _, _, e := relay.CallForClient(ctx, client, "server.pairing.admit", admission); e != nil {
		t.Fatal(e)
	}
	dc, e := open(token)
	if e != nil {
		t.Fatal("guest stream", e)
	}
	defer dc.Close()
	if data, e := dc.ReadRaw(ctx); e != nil || len(data) == 0 {
		t.Fatal("missing snapshot", e)
	}
	if again, e := open(token); e == nil {
		again.Close()
		t.Fatal("reused ticket")
	}
	if e := relay.Call(ctx, "session.detach", object{"session_id": sid}, nil); e != nil {
		t.Fatal(e)
	}
	deadline, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	for {
		if _, e := dc.ReadRaw(deadline); e != nil {
			if deadline.Err() != nil {
				t.Fatal("guest survived detach")
			}
			break
		}
	}
	var current proto.PairReply
	if e := relay.Call(ctx, "server.status", nil, &current); e != nil || len(current.Status.Devices) != 0 || len(current.Status.Guests) != 0 {
		t.Fatal("guest grant survived detach")
	}
}
