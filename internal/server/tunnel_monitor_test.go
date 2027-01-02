// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net"
	"strings"
	"testing"
	"time"
)

// covers: FWD-PANEL-001
func TestTunnelMonitor(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	t0 := time.Now()
	r := &relay{nc: a, started: t0}
	tun := &tunnelBlock{target: "127.0.0.1:8080", dial: &DialOptions{ClientAddress: "localhost:5000"}, relays: map[*relay]bool{r: true}}
	panel := &tunnelPanel{tun: tun}
	panel.sample(t0)
	tun.count(r, 2048, 1024)
	panel.sample(t0.Add(2 * time.Second))
	got := strings.Join(panel.Draw(90, 22), "\n")
	for _, want := range []string{"localhost:5000", "127.0.0.1:8080", "download", "upload", "1.0 KB/s", "512 B/s", "1 connection", "pipe"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	delete(tun.relays, r)
	for i := 3; i <= 500; i++ {
		tun.count(r, 0, 1)
		panel.sample(t0.Add(time.Duration(i) * time.Second))
	}
	if len(panel.down.history) > 120 || panel.down.peak != 1024 || panel.up.peak != 512 {
		t.Fatal("unbounded history or wrong peak")
	}
	if !strings.Contains(strings.Join(panel.Draw(80, 20), "\n"), "total 2.0 KB") {
		t.Fatal("lost totals")
	}
	_ = panel.Draw(1, 1)
}
