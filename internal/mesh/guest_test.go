// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func TestMeshFixture(t *testing.T) {
	if os.Getenv("NEMO_MESH_FIXTURE") != "1" {
		t.Skip("requires inherited fixture pipes")
	}
	var in, out uintptr
	_, e := fmt.Sscanf(os.Getenv("REX_PLUGIN_PIPES"), "%d,%d", &in, &out)
	if e != nil {
		t.Fatal(e)
	}
	r, w := os.NewFile(in, "input"), os.NewFile(out, "output")
	defer r.Close()
	defer w.Close()
	dec, enc := json.NewDecoder(r), json.NewEncoder(w)
	for {
		var m struct {
			Type string
			ID   uint64
		}
		if dec.Decode(&m) != nil {
			return
		}
		switch m.Type {
		case "hello":
			_ = enc.Encode(map[string]any{"type": "welcome", "api_revision": proto.APIRevision})
			_ = enc.Encode(event{Type: "pair.address", Address: "tcFixture"})
		case "shutdown":
			return
		case "pair.disconnect":
			_ = enc.Encode(map[string]any{"type": "reply", "id": m.ID, "result": struct{}{}})
		}
	}
}
func fixtureGateway(t *testing.T) *Gateway {
	t.Setenv("NEMO_MESH_FIXTURE", "1")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	g := New(Config{Dir: filepath.Join(t.TempDir(), "state"), Policy: Policy{Pair: true, Tail: true}, Command: func(string) []string { return []string{exe, "-test.run=^TestMeshFixture$"} }})
	t.Cleanup(func() { _ = g.Close() })
	return g
}

func peerFor(t *testing.T, g *Gateway, key string) *Connection {
	t.Helper()
	local, other := net.Pipe()
	t.Cleanup(func() { other.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	g.mu.Lock()
	node := g.pair.node
	g.mu.Unlock()
	go g.admit(ctx, node, local, Caller{NodeID: key})
	select {
	case raw := <-g.incoming:
		t.Cleanup(func() { raw.Close() })
		return raw.(*Connection)
	case <-ctx.Done():
		t.Fatal("did not admit peer")
		return nil
	}
}

func permits(c *Connection, path string) bool {
	w := httptest.NewRecorder()
	return c.Filter(w, httptest.NewRequest("GET", path, nil))
}

// covers: NET-PAIR-003, NET-LOCAL-001, NET-PROCESS-001
func TestGuestAuthorization(t *testing.T) {
	g := fixtureGateway(t)
	key := "nodekey:" + strings.Repeat("c", 64)
	replacement := "nodekey:" + strings.Repeat("e", 64)
	guest := Guest{Issuer: "control", Client: "remote-a"}
	if _, e := g.AdmitGuest(t.Context(), key, guest); e != nil {
		t.Fatal(e)
	}
	ref := g.GuestReference(guest)
	if ref == nil {
		t.Fatal("no guest")
	}
	c := peerFor(t, g, key)
	if !permits(c, proto.DataPath) || permits(c, proto.NetworkPath) || permits(c, proto.ControlPath) || permits(c, proto.HelpPath) {
		t.Fatal("a guest may only use the data endpoint")
	}
	if _, e := g.AdmitGuest(t.Context(), key, Guest{"another", "remote-a"}); e == nil {
		t.Fatal("changed the issuer")
	}
	copyOfGuest := guest
	if c.BindGuest(&copyOfGuest) || !c.BindGuest(ref) || c.BindGuest(ref) {
		t.Fatal("invalid binding")
	}
	if _, e := g.AdmitGuest(t.Context(), key, guest); e != nil || g.GuestReference(guest) != ref {
		t.Fatal("renewing changed the binding")
	}
	if _, e := g.AdmitGuest(t.Context(), replacement, guest); e != nil {
		t.Fatal(e)
	}
	if _, ok := c.Identity(); ok {
		t.Fatal("previous guest stream survived replacement")
	}
	next := peerFor(t, g, replacement)
	if next.BindGuest(ref) || !next.BindGuest(g.GuestReference(guest)) {
		t.Fatal("stale authorization")
	}
	next.Close()
	g.mu.Lock()
	entry := g.pair.guests[replacement]
	entry.expires = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if g.GuestReference(guest) != nil {
		t.Fatal("idle guest did not expire")
	}
	if _, e := g.AdmitGuest(t.Context(), key, guest); e != nil {
		t.Fatal(e)
	}
	g.Detach(guest.Issuer)
	if g.GuestReference(guest) != nil {
		t.Fatal("guest outlived its issuer")
	}
}

// covers: NET-PAIR-001, NET-PAIR-002, NET-PROCESS-001
func TestRevocation(t *testing.T) {
	g := fixtureGateway(t)
	key := "nodekey:" + strings.Repeat("d", 64)
	out, e := g.Open(t.Context(), "Studio")
	if e != nil {
		t.Fatal(e)
	}
	_, name, token, ok := invitation(out.Link)
	if !ok || name != "Studio" {
		t.Fatal("invalid invitation")
	}
	for _, bad := range []string{"rex://pair", "other://pair", out.Link + "&t=x", out.Link + "#fragment", strings.Replace(out.Link, "tcFixture", "invalid", 1)} {
		if _, _, _, valid := invitation(bad); valid {
			t.Fatal("unexpected invitation accepted")
		}
	}
	c := peerFor(t, g, key)
	if permits(c, proto.ControlPath) || permits(c, proto.DataPath) {
		t.Fatal("no approval")
	}
	if status, _ := request(t, g, key, token); status != 200 {
		t.Fatal("no request")
	}
	if _, e := g.Decide("confirm", key); e != nil {
		t.Fatal(e)
	}
	if !permits(c, proto.ControlPath) || !permits(c, proto.DataPath) || permits(c, proto.NetworkPath) {
		t.Fatal("unexpected endpoint permissions")
	}
	if _, e := g.Decide("remove", key); e != nil {
		t.Fatal(e)
	}
	if _, ok := c.Identity(); ok {
		t.Fatal("removed device still active")
	}
	before := c.namespace
	if _, e := g.Open(t.Context(), "Again"); e != nil {
		t.Fatal(e)
	}
	c = peerFor(t, g, key)
	if c.namespace == before || permits(c, proto.ControlPath) {
		t.Fatal("old credentials restored")
	}
	g.SetPolicy(Policy{})
	if g.PairStatus(true).OpenUntil != "" {
		t.Fatal("disabled policy left window open")
	}
}
