// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// covers: SRV-UNIX-001
func TestStatusOwnerExecutable(t *testing.T) {
	real, err := filepath.EvalSymlinks("/bin/sleep")
	if err != nil {
		t.Skip(err)
	}
	alias := filepath.Join(t.TempDir(), "wait-link")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(alias, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if got, want := procName(cmd.Process.Pid), filepath.Base(real); got != want {
		t.Fatalf("status owner %q, want %q", got, want)
	}
}
