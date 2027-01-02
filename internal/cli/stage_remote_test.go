// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// covers: OPS-STAGE-001
func TestStageRemoteBuild(t *testing.T) {
	home := filepath.Join(t.TempDir(), "with space's")
	dir := filepath.Join(home, ".local", "bin")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	dest := filepath.Join(dir, "nemo")
	if e := os.WriteFile(dest, []byte("original"), 0700); e != nil {
		t.Fatal(e)
	}
	candidate := "#!/bin/sh\nprintf '%s\\n' " + clientShellQuote("nemo v1\nbuilt: today\ncommit: match\nAPI: 77") + "\n"
	run := func(body string, valid bool) {
		t.Helper()
		cmd := exec.Command("sh", "-c", remoteStage("nemo v1\ncommit: match\nAPI: 77"))
		cmd.Env = []string{"HOME=" + home, "PATH=/bin:/usr/bin"}
		cmd.Stdin = strings.NewReader(body)
		out, err := cmd.CombinedOutput()
		if (err == nil) != valid {
			t.Fatalf("validation %v: %s", err, out)
		}
		got, err := os.ReadFile(dest)
		if err != nil || !valid && string(got) != "original" || valid && string(got) != body {
			t.Fatalf("installed %q: %v", got, err)
		}
		if staged, _ := filepath.Glob(filepath.Join(dir, ".nemo.new*")); len(staged) != 0 {
			t.Errorf("leftovers %v", staged)
		}
	}
	run("#!/bin/sh\nexit 127\n", false)
	run(strings.Replace(candidate, "match", "wrong", 1), false)
	run(candidate, true)
	alias := filepath.Join(dir, "nemo-open")
	if target, err := os.Readlink(alias); err != nil || target != "nemo" {
		t.Fatalf("launcher=%q err=%v", target, err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte("mine"), 0700); err != nil {
		t.Fatal(err)
	}
	run(candidate, true)
	if data, _ := os.ReadFile(alias); string(data) != "mine" {
		t.Fatal("overwrote a custom launcher")
	}
}
