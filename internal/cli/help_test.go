// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func helpOf(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	g := &globals{stdout: &out, stderr: &out}
	root := newRoot(g)
	root.SetOut(&out)
	root.SetArgs(append(args, "--help"))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v --help: %v", args, err)
	}
	return out.String()
}

// covers: CLI-HELP-001
func TestHelpLayout(t *testing.T) {
	h := helpOf(t, "window", "ls")
	for _, want := range []string{
		"Usage:\n  nemo window ls [flags]\n\nOptions:\n  -s, --session SESSION",
		"  -h, --help             help for ls\n\nGlobal options:\n  -S, --server SERVER",
		"--timeout DURATION", "(default 10s)", "--color WHEN", "(default auto)", "-v, --verbose count",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("window ls help lacks %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "Flags:") || strings.Contains(h, "for more information about a command") || strings.Contains(h, `"auto"`) {
		t.Errorf("window ls help keeps cobra's layout:\n%s", h)
	}
	g := strings.Index(h, "Global options:")
	order := []string{"--server", "--client", "--autostart", "--timeout", "--color", "--verbose"}
	last := g
	for _, f := range order {
		i := strings.Index(h[g:], f) + g
		if i < last {
			t.Errorf("global %s out of order:\n%s", f, h[g:])
		}
		last = i
	}

	root := helpOf(t)
	for _, want := range []string{"Common commands:\n  new ", "  ls, list ", "\n\nLayout:\n", "\n\nResources:\n", "\n\nAutomation:\n", "\n\nServer:\n", "\n\nOther:\n"} {
		if !strings.Contains(root, want) {
			t.Errorf("root help lacks %q:\n%s", want, root)
		}
	}
	if b := helpOf(t, "block"); strings.Contains(b, "--session") {
		t.Errorf("block group help offers -s:\n%s", b)
	}
	if r := helpOf(t, "run"); !strings.Contains(r, "--split DIRECTION") || !strings.Contains(r, "-w, --window WINDOW") || !strings.Contains(r, "--shell SHELL") {
		t.Errorf("run help:\n%s", r)
	}
}

// covers: CLI-HELP-001, CLI-SHELL-001, CLI-COLOR-001
func TestUsageErrorsBeforeConnecting(t *testing.T) {
	clearNemoEnv(t)
	none := filepath.Join(tmpShort(t), "none.sock")
	for _, args := range [][]string{
		{"block", "types", "-s", "x"},
		{"block", "new", "-s", "x", "f", "[]"},
		{"block", "stream", "-s", "x", "b"},
		{"new", "--interactive"},
		{"new", "--shell", "zsh", "x"},
		{"window", "new", "--shell", "zsh"},
		{"run", "--shell", "none", "--interactive", "--", "true"},
		{"run", "-w", "1", "--", "true"},
		{"run", "--ratio", "30", "--", "true"},
		{"split", "--interactive"},
		{"--color", "bogus", "ls"},
	} {
		if code := Main(append([]string{"-S", none}, args...)); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

// covers: CLI-COLOR-001
func TestErrorColor(t *testing.T) {
	var buf bytes.Buffer
	g := &globals{stderr: &buf}
	for _, tc := range []struct {
		mode    colorMode
		noColor string
		want    string
	}{
		{colorAuto, "", "Error:"}, // a buffer is not a terminal
		{colorNever, "", "Error:"},
		{colorAlways, "", "\x1b[1;31mError:\x1b[0m"},
		{colorAlways, "1", "\x1b[1;31mError:\x1b[0m"},
	} {
		t.Setenv("NO_COLOR", tc.noColor)
		g.color = tc.mode
		if got := g.errorPrefix(); got != tc.want {
			t.Errorf("%s NO_COLOR=%q: %q, want %q", tc.mode, tc.noColor, got, tc.want)
		}
	}
	var m colorMode
	if err := m.Set("sometimes"); err == nil {
		t.Error("color mode sometimes accepted")
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	t.Setenv("NO_COLOR", "")
	if colorAuto.useColor(f) {
		t.Error("auto colors a file that is not a terminal")
	}
}

// covers: CLI-API-003
func TestAPIListTable(t *testing.T) {
	raw := []byte(`{"methods":[{"name":"session.list","description":"List them."},{"name":"block.close","description":"Close one."}],
	"block_types":[{"creator":"com.x.term","methods":[{"name":"write","description":"Type.","invoke":{"method":"com.x.term.write"}},
	{"name":"clear","description":"Wipe.","invoke":{"method":"com.x.term.clear"}}]}]}`)
	var out bytes.Buffer
	printAPIList(&out, raw, false)
	want := `METHOD        DESCRIPTION
block.close   Close one.
session.list  List them.

Block methods:
CREATOR     METHOD            DESCRIPTION
com.x.term  com.x.term.clear  Wipe.
com.x.term  com.x.term.write  Type.
`
	if out.String() != want {
		t.Errorf("api list =\n%s\nwant\n%s", out.String(), want)
	}
	out.Reset()
	printAPIList(&out, raw, true)
	if got := out.String(); got != "block.close\nsession.list\ncom.x.term.clear\ncom.x.term.write\n" {
		t.Errorf("api list -q = %q", got)
	}
}

// covers: CLI-TARGET-ERR-001
func TestTargetFailureCandidates(t *testing.T) {
	r := resolveResult{Query: "dup", Status: "ambiguous", Candidates: []target{
		{Kind: "session", SessionID: "session:0000-aaaaaa", Label: "dup"},
		{Kind: "session", SessionID: "session:0000-bbbbbb", Label: "dup"},
	}}
	want := "session target \"dup\" is ambiguous\n  dup  …aaaaaa\n  dup  …bbbbbb"
	if got := r.failure("session").Error(); got != want {
		t.Errorf("failure = %q, want %q", got, want)
	}
	mixed := candidateLines([]target{
		{Kind: "block", BlockID: "block:1-ee8206", Label: "shell", Where: "window 1"},
		{Kind: "window", WindowID: "window:1-839073", Label: "shell"},
	})
	if want := "  block   shell  …ee8206  window 1\n  window  shell  …839073"; mixed != want {
		t.Errorf("mixed = %q, want %q", mixed, want)
	}
	nf := resolveResult{Query: "", Status: "not_found", Reason: "session has no windows"}
	if got := nf.failure("block").Error(); got != "block target default not found: session has no windows" {
		t.Errorf("not found = %q", got)
	}
}
