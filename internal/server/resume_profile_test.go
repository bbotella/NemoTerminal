// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// covers: TERM-LOGIN-001
func TestResumeBashAsShProfile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("resume disabled for root")
	}
	if !isExecutable("/bin/bash") {
		t.Skip("requires bash")
	}
	dir := shortDir(t)
	shell := filepath.Join(dir, "sh")
	if err := os.Symlink("/bin/bash", shell); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", shell)
	setProfile := func(value string) {
		t.Helper()
		err := os.WriteFile(filepath.Join(dir, ".profile"), []byte("set -a\nNEMO_TEST_START="+value+"\n"), 0600)
		if err != nil {
			t.Fatal(err)
		}
	}
	setProfile("original")
	prog, marker := resumeFixture(t, dir)
	src, err := os.ReadFile(prog)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(prog, []byte(strings.Replace(string(src), "start $*", "$NEMO_TEST_START $*", 1)), 0755)
	if err != nil {
		t.Fatal(err)
	}
	first, stop := runResumeServer(t, dir)
	c := dial(t, first)
	cr := c.createSession("profile", &layout{Block: &blockSpec{Options: map[string]any{"cwd": dir}}})
	s, id := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.attach(s)
	c.bm(s, id, "write", map[string]any{"data": prog + " begin\r"}, nil)
	c.until(8*time.Second, isBlockEvent("program_resume_changed"))
	stop()
	setProfile("restored")
	runResumeServer(t, dir)
	waitFor(t, 8*time.Second, "second start", func() bool {
		b, _ := os.ReadFile(marker)
		return strings.Contains(string(b), "session-42")
	})
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "original begin\nrestored session-42\n" {
		t.Fatalf("profile inheritance %q: %v", data, err)
	}
}
