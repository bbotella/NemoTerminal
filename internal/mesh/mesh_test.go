// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func testGateway(t *testing.T) *Gateway {
	t.Helper()
	g := New(Config{Dir: t.TempDir(), Policy: Policy{Tail: true, Pair: true}})
	t.Cleanup(func() { g.Close() })
	return g
}

// covers: NET-LOCAL-001, NET-TAIL-001, NET-TAIL-002
func TestTailnetPolicy(t *testing.T) {
	for _, opt := range []proto.TailscaleOptions{
		{Hostname: "bad host"}, {Hostname: "-bad"}, {Hostname: strings.Repeat("a", 64)},
		{ControlURL: "file:///key"}, {ControlURL: "https://user:pass@example.org"},
		{AdvertiseTags: []string{"tag:server"}}, {AllowMembers: true, AdvertiseTags: []string{"server"}},
	} {
		if ValidateTail(opt) == nil {
			t.Errorf("accepted invalid node option")
		}
	}
	g := testGateway(t)
	if g.TailStatus(true).State != "disabled" {
		t.Fatal("unexpected startup")
	}
	peer := Caller{UserID: "001", NodeID: "device-a"}
	if !ownerAllowed("001", nil, peer, false) || ownerAllowed("002", nil, peer, false) || ownerAllowed("", nil, Caller{}, false) {
		t.Fatal("user admission")
	}
	if ownerAllowed("001", []string{"tag:x"}, peer, false) || !ownerAllowed("001", []string{"tag:x"}, peer, true) {
		t.Fatal("tagged node admission")
	}
	peer.Tags = []string{"tag:peer"}
	if ownerAllowed("001", nil, peer, false) || ownerAllowed("001", nil, Caller{}, true) {
		t.Fatal("unauthenticated or tagged caller")
	}
	g.SetPolicy(Policy{})
	if _, e := g.Tailscale(t.Context(), "enable", proto.TailscaleOptions{}); e == nil || e.Code != "blocked_by_device_policy" {
		t.Fatal(e)
	}
}

func request(t *testing.T, g *Gateway, key, token string) (int, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"name": "Phone", "token": token})
	w := httptest.NewRecorder()
	g.pairHTTP(w, httptest.NewRequest(http.MethodPost, "/pair", strings.NewReader(string(b))), key)
	var v struct{ Code string }
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	return w.Code, v.Code
}

// covers: NET-PAIR-001, NET-PAIR-002, NET-LOCAL-001
func TestInvitation(t *testing.T) {
	g := testGateway(t)
	key := "nodekey:" + strings.Repeat("a", 64)
	other := "nodekey:" + strings.Repeat("b", 64)
	g.mu.Lock()
	g.pair.address = "tcLocalTest"
	old := g.inviteLocked("Office")
	reply := g.inviteLocked("Office")
	g.mu.Unlock()
	extract := func(link string) string {
		u, e := url.Parse(link)
		if e != nil {
			t.Fatal("invalid invitation")
		}
		return u.Query().Get("t")
	}
	token := extract(reply.Link)
	if token == "" {
		t.Fatal("missing invitation")
	}
	if status, _ := request(t, g, key, extract(old.Link)); status == 200 {
		t.Fatal("accepted old invitation")
	}
	status, code := request(t, g, key, token)
	if status != 200 || len(code) != 6 || g.PairStatus(true).Request.Code != code {
		t.Fatal("no verification code")
	}
	if _, err := g.Decide("confirm", other); err == nil {
		t.Fatal("approved a different identity")
	}
	if _, err := g.Decide("reject", key); err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, g, other, token); status != 200 {
		t.Fatal("window closed on rejection")
	}
	if _, err := g.Decide("confirm", other); err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, g, key, token); status == 200 {
		t.Fatal("reused a consumed invitation")
	}
	if len(g.PairStatus(false).Devices) > 0 {
		t.Fatal("device names leaked")
	}
	saved := New(g.cfg)
	defer saved.Close()
	if saved.pair.provider != "pair-native" {
		t.Fatal("native device provider not restored")
	}
	if dev := saved.PairStatus(true).Devices; len(dev) != 1 || dev[0].ID != other {
		t.Fatal("approval not restored")
	}
	if _, err := saved.Decide("remove", other); err != nil {
		t.Fatal(err)
	}
	if len(saved.PairStatus(true).Devices) != 0 || saved.pair.provider != "" {
		t.Fatal("grant or provider still active")
	}
	again := New(g.cfg)
	defer again.Close()
	if again.pair.corrupt || len(again.PairStatus(true).Devices) != 0 || again.pair.provider != "" {
		t.Fatal("removed grant restored after restart")
	}
	g.mu.Lock()
	g.inviteLocked("Test")
	g.pair.until = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if g.PairStatus(true).OpenUntil != "" {
		t.Fatal("expired invitation advertised")
	}
}

// covers: NET-PROCESS-001, NET-LOCAL-001, NET-TAIL-002
func TestDisconnectOnPolicyChange(t *testing.T) {
	g := testGateway(t)
	local, remote := net.Pipe()
	defer remote.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	g.mu.Lock()
	p := &instance{name: "tailscale"}
	g.tail.node = p
	g.tail.owner = "u"
	g.tail.state.State = "running"
	g.mu.Unlock()
	go g.admit(ctx, p, local, Caller{NodeID: "n", UserID: "u"})
	c, err := g.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.(*Connection).Identity(); !ok {
		t.Fatal("no peer")
	}
	g.SetPolicy(Policy{})
	_ = remote.SetDeadline(time.Now().Add(time.Second))
	if _, e := remote.Read(make([]byte, 1)); e == nil {
		t.Fatal("did not revoke")
	} else if ne, ok := e.(net.Error); ok && ne.Timeout() {
		t.Fatal("left stream open")
	}
	if _, ok := c.(*Connection).Identity(); ok {
		t.Fatal("retained revoked credentials")
	}
}

// covers: NET-PAIR-002, NET-PROCESS-001
func TestProviderRestore(t *testing.T) {
	origin := testGateway(t)
	key := "nodekey:" + strings.Repeat("a", 64)
	origin.pair.address = "rxLocalTest"
	if err := origin.saveDevices(map[string]proto.PairDevice{key: {ID: key, Name: "Tablet"}}); err != nil {
		t.Fatal(err)
	}
	var selected []string
	cfg := origin.cfg
	cfg.Command = func(name string) []string { selected = append(selected, name); return nil }
	saved := New(cfg)
	defer saved.Close()
	saved.Restore(t.Context())
	status := saved.PairStatus(true)
	if len(selected) != 1 || selected[0] != "pair-rex" || !strings.Contains(status.Error, "--pair-helper") {
		t.Fatal("missing Rex provider did not produce the recovery instructions")
	}
	if len(status.Devices) != 1 || status.Devices[0].ID != key || saved.PairStatus(false).Error != "" {
		t.Fatal("lost the original grant or shared a local diagnostic")
	}
	if _, e := saved.Decide("remove", key); e != nil {
		t.Fatal(e)
	}
	clean := New(cfg)
	defer clean.Close()
	clean.Restore(t.Context())
	if len(selected) != 1 || clean.pair.provider != "" || clean.PairStatus(true).Error != "" {
		t.Fatal("started a helper without any grants")
	}
}
