// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

func TestResolveVersion(t *testing.T) {
	for in, want := range map[string]string{"v0.1.0": "0.1.0", "0.1.0": "0.1.0", "v1.2.3-rc.1": "1.2.3-rc.1"} {
		if got := resolveVersion(in); got != want {
			t.Errorf("resolveVersion(%q) = %q, want %q", in, got, want)
		}
	}
	// A test binary records no module version: the default stays.
	if got := resolveVersion("0.0.0-dev"); got != "0.0.0-dev" {
		t.Errorf("resolveVersion(default) = %q", got)
	}
}
