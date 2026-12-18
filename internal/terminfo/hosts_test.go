// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package terminfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDestHost(t *testing.T) {
	for in, want := range map[string]string{
		"build":                        "build",
		"alice@build":                  "build",
		"ssh://alice@build.example:22": "build.example",
		"ssh://build":                  "build",
		"ssh://[::1]:2222":             "::1",
		"fe80::1":                      "fe80::1",
	} {
		if got := DestHost(in); got != want {
			t.Errorf("DestHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckHost(t *testing.T) {
	for _, ok := range []string{"a", "build.example.com", "fe80::1", "a_b-c"} {
		if err := CheckHost(ok); err != nil {
			t.Errorf("CheckHost(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "bad host", "a,b", "*", "!a", `a"`} {
		if CheckHost(bad) == nil {
			t.Errorf("CheckHost(%q) succeeded", bad)
		}
	}
}

func TestRecordForget(t *testing.T) {
	dir := t.TempDir()
	e := Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg")}
	if err := os.MkdirAll(e.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.HostsPath(), []byte("# mine\nAlpha\n\nbad host"), 0o644); err != nil {
		t.Fatal(err)
	}
	if added, err := e.Record("alpha"); err != nil || added {
		t.Fatalf("Record(alpha) = %v, %v; want already there", added, err)
	}
	if added, err := e.Record("beta"); err != nil || !added {
		t.Fatalf("Record(beta) = %v, %v", added, err)
	}
	if got := strings.Join(e.ListedHosts(), ","); got != "Alpha,bad host,beta" {
		t.Errorf("listed %q", got)
	}
	if found, err := e.Forget("ALPHA"); err != nil || !found {
		t.Fatalf("Forget(ALPHA) = %v, %v", found, err)
	}
	b, _ := os.ReadFile(e.HostsPath())
	if string(b) != "# mine\n\nbad host\nbeta\n" {
		t.Errorf("file is %q", b)
	}
	if st, _ := os.Stat(e.HostsPath()); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	if found, _ := e.Forget("gamma"); found {
		t.Error("forgot a host never listed")
	}
	// A guard that exists follows the list.
	if err := os.WriteFile(e.GuardPath(), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Record("gamma"); err != nil {
		t.Fatal(err)
	}
	g, _ := os.ReadFile(e.GuardPath())
	if !strings.Contains(string(g), "Match host !beta,!gamma,* ") {
		t.Errorf("guard not rewritten:\n%s", g)
	}
}
