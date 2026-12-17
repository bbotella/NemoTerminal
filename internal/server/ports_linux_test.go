// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// covers: TERM-PORTS-001
func TestProcNetIP(t *testing.T) {
	for in, want := range map[string]string{
		"0100007F":                         "127.0.0.1",
		"00000000":                         "0.0.0.0",
		"00000000000000000000000001000000": "::1",
		"0000000000000000FFFF00000100007F": "127.0.0.1",
	} {
		ip := procNetIP(in)
		if ip == nil || normalizeAddress(ip.String()) != want {
			t.Errorf("procNetIP(%q) = %v, want %s", in, ip, want)
		}
	}
}
