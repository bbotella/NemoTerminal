// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/resume/rules"
	"github.com/bbotella/NemoTerminal/internal/server"
)

// covers: RESUME-PATH-001
func TestResumeFindLauncherPath(t *testing.T) {
	bin, work := t.TempDir(), t.TempDir()
	script := filepath.Join(bin, "program.mjs")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env node\n"), 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(bin, "demo")
	if err := os.Symlink(script, file); err != nil {
		t.Fatal(err)
	}
	p := newRulesPolicy()
	p.cur.Store(rules.New(
		rules.Rule{Name: "demo", Detect: true, Command: []rules.Matcher{rules.Exact("demo")}},
		rules.Rule{Name: "reported", Command: []rules.Matcher{rules.Exact("demo")}},
		rules.Rule{Name: "override", Detect: true, Command: []rules.Matcher{rules.Exact("task run dev")}, Run: []string{"demo", "run", "dev"}},
	))
	in := server.ResumeInput{
		ProgramPath: "/usr/bin/node",
		Launch:      []string{"node", "--enable-source-maps", file},
		Cwd:         work,
		SearchPath:  []string{"", ".", work, bin},
	}
	check := func(want string) {
		t.Helper()
		d, ok := p.Detect(in)
		if !ok || d.Trusted != (want == "") || d.UntrustedReason != want || d.Trusted && d.RestartPath != file {
			t.Fatalf("detect %v: %+v, want %q", in.Launch, d, want)
		}
	}
	check("")
	in.Reported = []string{"demo"}
	if d := p.Evaluate(in); !d.Trusted || d.RestartPath != file {
		t.Fatalf("reported: %+v", d)
	}
	in.Reported = nil
	in.Launch = []string{"demo"}
	check("")
	in.Cwd = bin
	check("program_in_dir")
	in.Cwd = work
	in.Launch = []string{"task run dev"}
	check("")
	in.SearchPath = []string{".", work}
	check("program_not_found")
	in.SearchPath = []string{bin}
	in.Launch = []string{"node", "--enable-source-maps", filepath.Join(work, "demo")}
	check("program_differs")
}
