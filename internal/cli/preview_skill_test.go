// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// covers: CLI-PREVIEW-001
func TestAreaGuideReadOnly(t *testing.T) {
	home := skillHome(t)
	t.Setenv("NEMO_RUNTIME_DIR", home)
	for _, cmd := range [][]string{
		{"send", "--skill"}, {"kill", "--skill"}, {"skill", "setup", "--skill"},
		{"skill", "remove", "--skill"}, {"server", "stop", "--skill"},
		{"server", "start", "--skill"}, {"cp", "--skill"}, {"--skill"},
	} {
		code, out, err := nemo(t, cmd...)
		if code != 0 || len(out) < 50 {
			t.Fatalf("%v: %d %q %s", cmd, code, out, err)
		}
	}
	if f, _ := os.ReadDir(home); len(f) != 0 {
		t.Fatal("guide caused side effects", f)
	}
	code, all, err := nemo(t, "skill", "show", "--full")
	if code != 0 {
		t.Fatal(err)
	}
	for _, name := range []string{"run", "blocks", "clients", "hosts", "forward", "files", "api", "events"} {
		code, one, err := nemo(t, "skill", "show", name)
		if code != 0 || len(one) < 100 || !strings.Contains(all, one) {
			t.Error(name, err)
		}
	}
	if code, _, _ := nemo(t, "skill", "show", "api", "--full"); code != 2 {
		t.Fatal(code)
	}
	if code, _, _ := nemo(t, "skill", "show", "missing"); code != 2 {
		t.Fatal(code)
	}
}

// covers: CLI-PREVIEW-001
func TestAGYSettings(t *testing.T) {
	dir := skillHome(t)
	hooks := filepath.Join(dir, ".gemini", "config", "hooks.json")
	if e := os.MkdirAll(filepath.Dir(hooks), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(hooks, []byte(`{"untouched":{"a":"b"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	for _, op := range []string{"setup", "setup", "remove"} {
		code, _, err := nemo(t, "skill", op, "--agent", "agy", "--json")
		if code != 0 {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(hooks)
		if !strings.Contains(string(b), "untouched") || strings.Count(string(b), hookMarker) != map[bool]int{true: 1, false: 0}[op == "setup"] {
			t.Fatal(op, string(b))
		}
	}
}
