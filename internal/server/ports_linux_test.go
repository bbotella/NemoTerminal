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

// The descriptor read: a refusal is tried once more (a process in the middle
// of exec refuses for a moment), and a process that is gone or has ended
// leaves nothing out.
//
// covers: TERM-PORTS-001
func TestReadFDsRetry(t *testing.T) {
	one := []os.DirEntry{nil}
	cases := []struct {
		name   string
		errs   []error // what each read returns, then success
		ended  bool
		wantOK bool
		wantN  int // entries returned
		reads  int
	}{
		{"first read works", nil, false, true, 1, 1},
		{"refused once, then works", []error{os.ErrPermission}, false, true, 1, 2},
		{"refused twice", []error{os.ErrPermission, os.ErrPermission}, false, false, 0, 2},
		{"refused, process ended", []error{os.ErrPermission, os.ErrPermission}, true, true, 0, 1},
		{"gone", []error{os.ErrNotExist}, false, true, 0, 1},
	}
	for _, c := range cases {
		reads := 0
		read := func(string) ([]os.DirEntry, error) {
			reads++
			if reads <= len(c.errs) {
				return nil, c.errs[reads-1]
			}
			return one, nil
		}
		ents, ok := readFDsWith("/proc/1/fd", read, func() bool { return c.ended })
		if ok != c.wantOK || len(ents) != c.wantN || reads != c.reads {
			t.Errorf("%s: ok %v, %d entries, %d reads; want %v, %d, %d", c.name, ok, len(ents), reads, c.wantOK, c.wantN, c.reads)
		}
	}
}

// End to end: a process that has ended but is not yet reaped is seen as
// ended, and the scan does not call itself partial for it. (Recent kernels
// show a zombie's descriptors as an empty list, so this passes there
// without the ended test; TestReadFDsRetry covers that path.)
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
