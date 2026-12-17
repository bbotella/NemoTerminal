// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// covers: TERM-PORTS-001
func TestParseLsof(t *testing.T) {
	out := "p100\nf5\ntIPv4\nn127.0.0.1:8080\nf6\ntIPv6\nn*:9000\nf7\ntIPv4\nn*:9001\np200\nf3\ntIPv6\nn[::ffff:127.0.0.1]:7000\nf4\ntIPv6\nn[::1]:7001\n"
	got := parseLsof([]byte(out))
	want := []listener{{100, "127.0.0.1", 8080}, {100, "::", 9000}, {100, "0.0.0.0", 9001}, {200, "127.0.0.1", 7000}, {200, "::1", 7001}}
	if len(got) != len(want) {
		t.Fatalf("parseLsof = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// covers: TERM-PORTS-001
func FuzzParseLsof(f *testing.F) {
	f.Add([]byte("p100\nf5\ntIPv4\nn127.0.0.1:8080\n"))
	f.Add([]byte("n[::1]:x\np\nn:\n"))
	f.Fuzz(func(t *testing.T, out []byte) {
		for _, l := range parseLsof(out) {
			if l.port < 0 {
				t.Fatalf("negative port from %q", out)
			}
		}
	})
}
