// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
)

// covers: CLI-POLICY-001
func TestStatusPolicyVisibility(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	var out struct {
		Policy *devicepolicy.Policy `json:"device_policy"`
	}
	ts.srv.applyDevicePolicy(devicepolicy.Unmanaged())
	c.call("server.status", nil, &out)
	if out.Policy != nil {
		t.Fatal("unmanaged default policy sent on wire")
	}
	p := devicepolicy.Unmanaged()
	p.Managed = true
	p.Pairing.Allowed = false
	ts.srv.applyDevicePolicy(p)
	c.call("server.status", nil, &out)
	if out.Policy == nil || !out.Policy.Managed || out.Policy.Pairing.Allowed {
		t.Fatalf("managed policy not reported: %+v", out.Policy)
	}
}
