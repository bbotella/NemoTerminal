// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/bbotella/NemoTerminal/internal/devicepolicy"
)

// covers: CLI-POLICY-001
func TestStatusPolicyFallback(t *testing.T) {
	for _, rev := range []float64{0, 31, 77} {
		status := map[string]any{"api_revision": rev}
		fillStatusPolicy(status)
		p, ok := status["device_policy"].(devicepolicy.Policy)
		if rev <= 31 {
			if _, exists := status["device_policy"]; exists {
				t.Fatal("invented a policy for an old server")
			}
		} else if !ok || p.Managed || !p.Remote.Allowed || !p.NetworkPlugins.Allowed || !p.Origins.Any {
			t.Fatalf("missing unmanaged policy: %+v", p)
		}
		custom := &devicepolicy.Policy{Managed: true, Untrusted: true}
		status["device_policy"] = custom
		fillStatusPolicy(status)
		if status["device_policy"] != custom {
			t.Fatal("overrode an explicit policy")
		}
	}
}
