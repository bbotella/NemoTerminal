// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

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

// covers: TERM-PORTS-001
func TestStatState(t *testing.T) {
	for in, want := range map[string]byte{
		"123 (sleep) S 1 123": 'S',
		"123 (a) b) Z 1 123":  'Z',
		"123 (x (y)) X 1":     'X',
		"123 (truncated":      0,
		"123 (cut)":           0,
	} {
		if got := statState([]byte(in)); got != want {
			t.Errorf("statState(%q) = %q, want %q", in, got, want)
		}
	}
}

// A process that has ended but is not yet reaped is seen as ended, and the
// scan does not call itself partial for it.
//
// covers: TERM-PORTS-001
func TestListListenersZombie(t *testing.T) {
	cmd := exec.Command("/bin/true")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer cmd.Wait()
	pid := cmd.Process.Pid
	deadline := time.Now().Add(5 * time.Second)
	for !procEnded(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d did not end", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, partial := listListeners([]int{pid}); partial {
		t.Errorf("a zombie made the scan partial")
	}
	if _, partial := listListeners([]int{os.Getpid()}); partial {
		t.Errorf("scanning this process was partial")
	}
}
