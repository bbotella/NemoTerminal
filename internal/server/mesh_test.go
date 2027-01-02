// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: NET-LOCAL-001, NET-TAIL-002, NET-PAIR-003
func TestRemoteAccessRules(t *testing.T) {
	s := new(Server)
	for _, kind := range []string{"tailscale", "paired_device", "guest"} {
		c := &conn{srv: s, principal: Principal{Kind: kind, Display: "Peer", UID: -2, GID: -1}}
		for method := range localMethods {
			if _, e := s.dispatch(c, method, nil); e == nil || e.Code != "refused" {
				t.Fatalf("allowed %s for %s", method, kind)
			}
		}
		b, e := json.Marshal(c.principal)
		if e != nil || strings.Contains(string(b), "uid") || strings.Contains(string(b), "gid") || strings.Contains(string(b), "pid") {
			t.Fatal("internal identity in status")
		}
	}
	local := &conn{srv: s, principal: Principal{Kind: "peer"}}
	if _, e := local.controlRequest(proto.Message{Method: "server.stop", ForwardedFor: "remote"}); e == nil || e.Code != "refused" {
		t.Fatal("forwarded local method")
	}
	r := httptest.NewRequest("GET", "https://studio.example/api/data", nil)
	anyOrigin := devicepolicy.Origins{Any: true}
	if !permittedOrigin(anyOrigin, r) {
		t.Fatal("native client")
	}
	r.Header.Set("Origin", "https://studio.example")
	if !permittedOrigin(anyOrigin, r) {
		t.Fatal("same origin")
	}
	r.Header.Set("Origin", "https://client.example")
	if permittedOrigin(anyOrigin, r) || !permittedOrigin(devicepolicy.Origins{Patterns: []string{"client.example"}}, r) {
		t.Fatal("origin policy")
	}
	r.Header.Add("Origin", "https://studio.example")
	if permittedOrigin(anyOrigin, r) {
		t.Fatal("ambiguous origin")
	}
}
