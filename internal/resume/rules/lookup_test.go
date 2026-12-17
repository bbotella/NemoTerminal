// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeFS: exec lists executable files; same maps a path to its file
// identity.
type fakeFS struct {
	exec map[string]bool
	same map[string]string
}

func (f fakeFS) Executable(p string) bool { return f.exec[p] }
func (f fakeFS) SameFile(a, b string) bool {
	id := func(p string) string {
		if t, ok := f.same[p]; ok {
			return t
		}
		return p
	}
	return f.exec[a] && f.exec[b] && id(a) == id(b)
}

// covers: RESUME-RULE-032
func TestLookup(t *testing.T) {
	fs := fakeFS{
		exec: map[string]bool{
			"/opt/homebrew/bin/claude": true,
			real:                       true,
			"/usr/bin/claude":          true,
			home + "/proj/bin/codex":   true,
			"/usr/local/bin/codex":     true,
			home + "/proj/bin/evil":    true,
		},
		same: map[string]string{"/opt/homebrew/bin/claude": real},
	}
	path := []string{"", ".", "bin", "/usr/bin", "/opt/homebrew/bin"}
	cases := []struct {
		name, prog string
		path       []string
		cwd        string
		running    []string
		want, why  string
	}{
		{"skips earlier file that is not the program", "claude", path, home, []string{real}, "/opt/homebrew/bin/claude", ""},
		{"first that is the program", "claude", []string{"/usr/bin"}, home, []string{"/usr/bin/claude"}, "/usr/bin/claude", ""},
		{"not found", "pi", path, home, []string{"/x/pi"}, "", ReasonProgramNotFound},
		{"relative entries never searched", "codex", []string{"bin", "./bin"}, home + "/proj", nil, "", ReasonProgramNotFound},
		{"only in the program's dir", "evil", []string{home + "/proj/bin"}, home + "/proj", []string{"/usr/bin/evil"}, "", ReasonProgramInDir},
		{"in dir and is the program", "codex", []string{home + "/proj/bin"}, home + "/proj", []string{home + "/proj/bin/codex"}, home + "/proj/bin/codex", ""},
		{"elsewhere but another file", "codex", []string{"/usr/local/bin"}, home, []string{"/opt/x/codex"}, "", ReasonProgramDiffers},
		{"running unknown: outside dir", "codex", []string{home + "/proj/bin", "/usr/local/bin"}, home + "/proj", nil, "/usr/local/bin/codex", ""},
		{"running unknown: only in dir", "codex", []string{home + "/proj/bin"}, home + "/proj", nil, "", ReasonProgramInDir},
		{"absolute, same file", "/opt/homebrew/bin/claude", nil, home, []string{real}, "/opt/homebrew/bin/claude", ""},
		{"absolute, other file", "/usr/bin/claude", nil, home, []string{real}, "", ReasonProgramDiffers},
		{"absolute, missing", "/nope/claude", nil, home, []string{real}, "", ReasonProgramNotFound},
		{"relative program", "./claude", path, home, nil, "", ReasonProgramNotFound},
	}
	for _, tc := range cases {
		got, why := Lookup(tc.prog, tc.path, tc.cwd, tc.running, fs)
		if got != tc.want || why != tc.why {
			t.Errorf("%s: Lookup = %q, %q; want %q, %q", tc.name, got, why, tc.want, tc.why)
		}
	}
}

func TestOSFS(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "tool")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "data")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	var fs OSFS
	if !fs.Executable(exe) || fs.Executable(plain) || fs.Executable(dir) || fs.Executable(filepath.Join(dir, "nope")) {
		t.Error("Executable")
	}
	if !fs.SameFile(link, exe) || fs.SameFile(plain, exe) || fs.SameFile(filepath.Join(dir, "nope"), exe) {
		t.Error("SameFile")
	}
	got, why := Lookup("tool", []string{dir}, "/", []string{link}, fs)
	if got != exe || why != "" {
		t.Errorf("Lookup = %q %q", got, why)
	}
}
