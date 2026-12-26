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
func TestSnapshotCwdEscaping(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirs, want := map[int]string{}, map[int]string{}
	var pids []int
	// Both the actual and printed spellings exist. Checking that a path
	// exists cannot distinguish them. Include both meanings of "^A".
	for _, name := range []string{
		"plain", "Photos\\2026", "Photos\\\\2026", "line\nbreak", "line\\nbreak",
		"tab\tstop", "tab\\tstop", "last\\", "dir^A", "dir\x01", "del\x7f",
		"mix\x1c\\x7f", "ctl\b\f\r", "literal^B\\n", "utf8 東京",
	} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sleep", "60")
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		pid := cmd.Process.Pid
		dirs[pid], want[pid] = "", dir
		pids = append(pids, pid)
	}
	readSnapshotCwds(pids, dirs)
	for _, pid := range pids {
		if got := dirs[pid]; got != want[pid] {
			t.Errorf("batch: got %q, want %q", got, want[pid])
		}
		if got := darwinCwd(pid); got != want[pid] {
			t.Errorf("single: got %q, want %q", got, want[pid])
		}
	}
}

// covers: PERSIST-SAVE-001
func TestSnapshotCwdEscapedFields(t *testing.T) {
	dirs := map[int]string{10: "", 11: "", 12: "", 13: ""}
	parseSnapshotCwds([]byte("p10\x00\nfcwd\x00n/tmp/caf\\xc3\\xa9\x00\n"+
		"p11\x00\nfcwd\x00n/tmp/line\\\\nbreak\x00\n"+
		"p12\x00\nfcwd\x00n/tmp/bad\\x0\x00\n"+
		"p13\x00\nfcwd\x00n/tmp/dir^A\x00\n"), dirs)
	if dirs[10] != "/tmp/café" || dirs[11] != "/tmp/line\\nbreak" ||
		dirs[12] != "" || dirs[13] != "" {
		t.Fatalf("bad or unconfirmed directory: %v", dirs)
	}
}
