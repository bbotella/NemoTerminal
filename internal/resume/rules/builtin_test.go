// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"slices"
	"strings"
	"testing"
)

// The built-in rule set as the reference's config check lists it (Rex
// 1.0.1): names, commands, except words and flag counts.
//
// covers: RESUME-RULE-040, RESUME-RULE-041
func TestBuiltinSet(t *testing.T) {
	want := []struct {
		name, command, except string
		kept, dropped         int
		exact                 bool
		flags                 bool
	}{
		{"claude", "claude --resume <uuid>", "mcp, ultrareview, attach, agents", 44, 12, true, true},
		{"codex", "codex resume <uuid>", "", 0, 0, true, false},
		{"copilot", "copilot --resume <uuid>", "init, workflow", 57, 10, true, true},
		{"crush", "crush --session <uuid>", "run, server", 8, 6, true, true},
		{"gemini", "gemini --resume <uuid>", "", 20, 8, true, true},
		{"opencode", "opencode --session <id>", "", 0, 0, true, false},
		{"pi", "pi --session <uuid>", "", 0, 0, true, false},
		{"vibe", "vibe --resume <uuid>", "", 9, 7, true, true},
	}
	got := Builtin().List()
	if len(got) != len(want) {
		t.Fatalf("%d rules, want %d", len(got), len(want))
	}
	for i, wnt := range want {
		r := got[i]
		if r.Name != wnt.name {
			t.Fatalf("rule %d is %q, want %q", i, r.Name, wnt.name)
		}
		if err := r.Validate(); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
		if c := r.CommandString(); c != wnt.command {
			t.Errorf("%s: command %q, want %q", r.Name, c, wnt.command)
		}
		if e := strings.Join(r.Except, ", "); e != wnt.except {
			t.Errorf("%s: except %q, want %q", r.Name, e, wnt.except)
		}
		if (r.Flags != nil) != wnt.flags {
			t.Errorf("%s: has flags = %v", r.Name, r.Flags != nil)
		}
		if r.Detect || len(r.Dir) > 0 || len(r.Run) > 0 {
			t.Errorf("%s: built-in rules are reporting rules for any directory", r.Name)
		}
		k, d := r.FlagCounts()
		if wnt.exact && (k != wnt.kept || d != wnt.dropped) || !wnt.exact && (k > wnt.kept || d > wnt.dropped) {
			t.Errorf("%s: %d kept, %d dropped; reference %d kept, %d dropped", r.Name, k, d, wnt.kept, wnt.dropped)
		}
	}
	// Builtin returns a fresh copy each time.
	a := Builtin().List()
	a[0].Flags["--model"] = refuse0
	if f, _ := Builtin().Get("claude"); f.Flags["--model"] != keep1 {
		t.Error("Builtin shares its flag table")
	}
}

// The claude flag table: dispositions and value counts as the reference
// reports them (config check names each flag's value count).
//
// covers: RESUME-RULE-040, RESUME-RULE-041
func TestBuiltinClaudeFlags(t *testing.T) {
	r, _ := Builtin().Get("claude")
	check := func(action Action, values Values, names string) {
		t.Helper()
		for _, n := range strings.Fields(names) {
			f, ok := r.Flags[n]
			if !ok {
				t.Errorf("%s missing", n)
				continue
			}
			if f != (Flag{action, values}) {
				t.Errorf("%s = %v/%v, want %v/%v", n, f.Action, f.Values, action, values)
			}
		}
	}
	check(Keep, ValuesNone, "--dangerously-skip-permissions --allow-dangerously-skip-permissions --bare --brief --chrome --no-chrome --ide --verbose --restricted --safe-mode --strict-mcp-config --disable-slash-commands --ax-screen-reader --exclude-dynamic-system-prompt-sections")
	check(Keep, ValuesOne, "--model --permission-mode --effort --fallback-model --agent --agents --append-system-prompt --system-prompt --system-prompt-snapshot --settings --setting-sources --debug-file --plugin-dir --plugin-url -n --name --autocompact --remote-control-session-name-prefix")
	check(Keep, ValuesOptional, "-d --debug --prompt-suggestions --remote-control")
	check(Keep, ValuesMany, "--add-dir --allowedTools --allowed-tools --disallowedTools --disallowed-tools --betas --mcp-config --tools")
	check(Drop, ValuesNone, "-c --continue --fork-session --tmux")
	check(Drop, ValuesOne, "--session-id")
	check(Drop, ValuesOptional, "-r --resume --from-pr --teleport -w --worktree")
	check(Drop, ValuesMany, "--file")
	// Print mode, background sessions, help and version are refused by
	// being left out, as in the reference's table (RESUME-RULE-041).
	for _, n := range strings.Fields("-p --print --bg --background -h --help -v --version --output-format --input-format --json-schema --max-budget-usd --cloud --desktop --environment --no-session-persistence") {
		if _, ok := r.Flags[n]; ok {
			t.Errorf("%s should not be listed", n)
		}
	}
	if len(r.Flags) != 56 {
		t.Errorf("claude lists %d flags, the reference 56", len(r.Flags))
	}
	if !slices.Equal(r.Env, []string{"CLAUDE_CONFIG_DIR"}) {
		t.Errorf("env %v", r.Env)
	}
}

// Every built-in flag name is a valid flag, and short flags are a dash and
// one character.
func TestBuiltinFlagNames(t *testing.T) {
	for _, r := range Builtin().List() {
		for n := range r.Flags {
			if !strings.HasPrefix(n, "--") && len(n) != 2 && n != "-yy" { // crush has -yy
				t.Errorf("%s: odd flag %q", r.Name, n)
			}
		}
	}
}
