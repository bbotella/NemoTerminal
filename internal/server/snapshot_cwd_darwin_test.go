// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// covers: PERSIST-SAVE-001
func TestSnapshotCwdFields(t *testing.T) {
	dirs := map[int]string{19: "", 20: "", 21: "", 22: ""}
	parseSnapshotCwds([]byte("p20\x00\nfcwd\x00n/tmp/a b\nc\x00\np19\x00\nfcwd\x00n/tmp/d\x00\n"+
		"p99\x00\nfcwd\x00n/other\x00\np21\x00\nftxt\x00n/binary\x00\np22\x00\nfcwd\x00n/truncated"), dirs)
	if len(dirs) != 4 || dirs[20] != "/tmp/a b\nc" || dirs[19] != "/tmp/d" || dirs[21] != "" || dirs[22] != "" {
		t.Fatalf("bad PID mapping: %v", dirs)
	}
}

// covers: PERSIST-SAVE-001
func TestSnapshotCwdProcesses(t *testing.T) {
	dirs, want := map[int]string{}, map[int]string{}
	var pids []int
	for _, base := range []string{"left éxample", "right, with space"} {
		d := filepath.Join(t.TempDir(), base)
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
		path, err := filepath.EvalSymlinks(d)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sleep", "60")
		cmd.Dir = path
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		pid := cmd.Process.Pid
		dirs[pid], want[pid] = "", path
		pids = append(pids, pid)
	}
	readSnapshotCwds(pids, dirs)
	for pid, path := range want {
		if got := dirs[pid]; got != path {
			t.Errorf("%d: directory %q, want %q", pid, got, path)
		}
	}
}
