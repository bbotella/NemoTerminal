// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
)

// covers: RESUME-PATH-001
func TestResumeSearchPath(t *testing.T) {
	if os.Getenv("NEMO_TEST_SLEEP") == "yes" {
		time.Sleep(15 * time.Second)
		return
	}
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestResumeSearchPath$")
	cmd.Env = []string{"PATH=.:/bin:" + dir, "MYPATH=/no", "UNRELATED=discard", "NEMO_TEST_SLEEP=yes"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	waitFor(t, 3*time.Second, "program PATH", func() bool {
		argv, path := procLaunch(cmd.Process.Pid)
		return len(argv) == 2 && filepath.Base(argv[0]) == filepath.Base(self) && slices.Equal(path, []string{".", "/bin", dir})
	})
}

// covers: RESUME-PATH-001
func TestResumeUsesPinnedPath(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("resume disabled for root")
	}
	old, other := t.TempDir(), t.TempDir()
	file := filepath.Join(old, "fakeprog")
	for _, dir := range []string{old, other} {
		if err := os.WriteFile(filepath.Join(dir, "fakeprog"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", other)
	s, err := New(Config{Listen: filepath.Join(shortDir(t), "s.sock"), ResumePolicy: fakePolicy{}})
	if err != nil {
		t.Fatal(err)
	}
	r := persist.ResumeRecord{Pid: 5, UID: os.Getuid(), Time: time.Now().Unix(), Command: []string{"fakeprog", "42"}, RestartPath: file}
	choose := func(r persist.ResumeRecord) *pendingResume {
		return s.chooseResume(&termBlock{}, []persist.ResumeRecord{r}, "/bin/sh")
	}
	if p := choose(r); p == nil || !slices.Equal(p.args, []string{file, "42"}) {
		t.Fatalf("restart=%+v", p)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if choose(r) != nil {
		t.Fatal("missing program must leave the user in the shell")
	}
	r.RestartPath = ""
	if choose(r) != nil {
		t.Fatal("ambiguous legacy record must not search the new PATH")
	}
	r.ProgramPath = filepath.Join(other, "fakeprog")
	if choose(r) == nil {
		t.Fatal("legacy snapshot with known executable should still work")
	}
}
