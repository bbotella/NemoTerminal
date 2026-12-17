// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"slices"
	"testing"
)

func TestDetect(t *testing.T) {
	ssh := Rule{
		Name:    "ssh",
		Command: []Matcher{Exact("ssh"), Any()},
		Flags:   map[string]Flag{"-A": keep0, "-p": keep1, "-v": drop0, "-o": {Drop, ValuesOne}},
		Detect:  true,
	}
	hosts := Rule{Name: "hosts", Command: []Matcher{Exact("ssh"), OneOf("devbox", "build1")}, Detect: true}
	htop := Rule{Name: "htop", Command: []Matcher{Exact("htop")}, Detect: true}
	nvim := Rule{Name: "nvim", Command: []Matcher{Exact("nvim"), Under("~/code")}, Detect: true}
	dev := Rule{Name: "dev", Command: []Matcher{Exact("npm run dev")}, Run: []string{"npm", "run", "dev"}, Dir: []string{"~/code"}, Detect: true}
	django := Rule{Name: "django", Command: []Matcher{Exact("Python"), Exact("manage.py"), Exact("runserver")}, Detect: true, Run: []string{"python3", "manage.py", "runserver"}}
	sleep := Rule{Name: "sleep", Command: []Matcher{Exact("sleep")}, Detect: true}
	tool := Rule{Name: "tool", Command: []Matcher{Exact("tool"), Any()}, Flags: map[string]Flag{"-q": keep0}, Except: []string{"rm"}, Detect: true}
	abs := Rule{Name: "abs", Command: []Matcher{Exact("/usr/bin/top")}, Detect: true}
	report := Rule{Name: "notdetect", Command: []Matcher{Exact("vim")}}

	cases := []struct {
		name    string
		rules   []Rule
		in      Input
		named   bool
		trusted bool
		rule    string
		reason  string
		command []string
	}{
		// covers: RESUME-RULE-050
		{name: "words match", rules: []Rule{hosts}, in: Input{Launch: w("ssh devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, trusted: true, rule: "hosts", command: w("ssh devbox")},
		// covers: RESUME-RULE-050
		{name: "other host", rules: []Rule{hosts}, in: Input{Launch: w("ssh prod"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "hosts", reason: ReasonNoRule, command: w("ssh")},
		// covers: RESUME-RULE-050
		{name: "extra word", rules: []Rule{hosts}, in: Input{Launch: w("ssh devbox ls"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "hosts", reason: ReasonExtraArgument, command: w("ssh")},
		// covers: RESUME-RULE-051
		{name: "no flags table allows no flags", rules: []Rule{hosts}, in: Input{Launch: w("ssh -A devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "hosts", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-051
		{name: "listed flags anywhere, kept in order", rules: []Rule{ssh}, in: Input{Launch: w("ssh -p 2200 -A devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, trusted: true, rule: "ssh", command: w("ssh -p 2200 -A devbox")},
		// covers: RESUME-RULE-051
		{name: "flag after the word", rules: []Rule{ssh}, in: Input{Launch: w("ssh devbox -A"), ProgramPath: "/usr/bin/ssh"},
			named: true, trusted: true, rule: "ssh", command: w("ssh devbox -A")},
		// covers: RESUME-RULE-051
		{name: "dropped flags leave", rules: []Rule{ssh}, in: Input{Launch: w("ssh -v -o StrictHostKeyChecking=no devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, trusted: true, rule: "ssh", command: w("ssh devbox")},
		// covers: RESUME-RULE-051
		{name: "unlisted flag", rules: []Rule{ssh}, in: Input{Launch: w("ssh -X devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "ssh", reason: ReasonFlagNotListed, command: w("ssh")},
		// covers: RESUME-RULE-051
		{name: "attached short value", rules: []Rule{ssh}, in: Input{Launch: w("ssh -p2200 devbox"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "ssh", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-050
		{name: "command after host", rules: []Rule{ssh}, in: Input{Launch: w("ssh devbox ls"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "ssh", reason: ReasonExtraArgument},
		// covers: RESUME-RULE-050
		{name: "missing word", rules: []Rule{ssh}, in: Input{Launch: w("ssh -A"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "ssh", reason: ReasonNoRule},
		// covers: RESUME-RULE-050
		{name: "any refuses a dash word after --", rules: []Rule{ssh}, in: Input{Launch: w("ssh -- -x"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "ssh", reason: ReasonNoRule},
		// covers: RESUME-RULE-050
		{name: "bare program", rules: []Rule{htop}, in: Input{Launch: w("htop"), ProgramPath: "/opt/homebrew/bin/htop"},
			named: true, trusted: true, rule: "htop", command: w("htop")},
		// covers: RESUME-RULE-051
		{name: "bare program with a flag", rules: []Rule{htop}, in: Input{Launch: w("htop -d 10"), ProgramPath: "/opt/homebrew/bin/htop"},
			named: true, rule: "htop", reason: ReasonFlagNotListed, command: w("htop")},
		// covers: RESUME-RULE-054
		{name: "reported under the rule's program word", rules: []Rule{htop}, in: Input{Launch: w("/opt/homebrew/bin/htop"), ProgramPath: "/opt/homebrew/bin/htop"},
			named: true, trusted: true, rule: "htop", command: w("htop")},
		// covers: RESUME-RULE-054
		{name: "path rule keeps its path", rules: []Rule{abs}, in: Input{Launch: w("top"), ProgramPath: "/usr/bin/top"},
			named: true, trusted: true, rule: "abs", command: w("/usr/bin/top")},
		// covers: RESUME-RULE-004
		{name: "relative path under the dir", rules: []Rule{nvim}, in: Input{Launch: w("nvim main.go"), ProgramPath: "/usr/bin/nvim", Cwd: home + "/code/rex"},
			named: true, trusted: true, rule: "nvim", command: w("nvim main.go")},
		// covers: RESUME-RULE-004
		{name: "relative path outside the dir", rules: []Rule{nvim}, in: Input{Launch: w("nvim main.go"), ProgramPath: "/usr/bin/nvim", Cwd: home},
			named: true, rule: "nvim", reason: ReasonNoRule},
		// covers: RESUME-RULE-004
		{name: "dot-dot escape", rules: []Rule{nvim}, in: Input{Launch: w("nvim ../../.ssh/id_ed25519"), ProgramPath: "/usr/bin/nvim", Cwd: home + "/code/rex"},
			named: true, rule: "nvim", reason: ReasonNoRule},
		// covers: RESUME-RULE-053
		{name: "run with trailing empty args", rules: []Rule{dev}, in: Input{Launch: []string{"npm run dev", "", "", ""}, ProgramPath: "/opt/homebrew/bin/node", Cwd: home + "/code/web"},
			named: true, trusted: true, rule: "dev", command: w("npm run dev")},
		// covers: RESUME-RULE-005
		{name: "run outside dir", rules: []Rule{dev}, in: Input{Launch: []string{"npm run dev"}, ProgramPath: "/opt/homebrew/bin/node", Cwd: "/tmp"},
			named: true, rule: "dev", reason: ReasonDirNotAllowed, command: []string{"npm run dev"}},
		// covers: RESUME-RULE-053
		{name: "run replaces the matched line", rules: []Rule{django}, in: Input{Launch: w("Python manage.py runserver"), ProgramPath: "/x/Python"},
			named: true, trusted: true, rule: "django", command: w("python3 manage.py runserver")},
		// covers: RESUME-RULE-052
		{name: "no rule names the program", rules: []Rule{htop, ssh}, in: Input{Launch: w("sleep 100"), ProgramPath: "/bin/sleep"}},
		// covers: RESUME-RULE-052
		{name: "named but rejected lists only the program", rules: []Rule{sleep}, in: Input{Launch: w("sleep 100"), ProgramPath: "/bin/sleep"},
			named: true, rule: "sleep", reason: ReasonExtraArgument, command: w("sleep")},
		// covers: RESUME-RULE-001
		{name: "report rules do not detect", rules: []Rule{report}, in: Input{Launch: w("vim"), ProgramPath: "/usr/bin/vim"}},
		// covers: RESUME-RULE-007
		{name: "wrapped", rules: []Rule{htop}, in: Input{Launch: w("htop"), ProgramPath: "/usr/bin/htop", Wrapped: true},
			named: true, rule: "htop", reason: ReasonWrapped, command: w("htop")},
		// covers: RESUME-RULE-052
		{name: "launch unreadable", rules: []Rule{htop}, in: Input{ProgramPath: "/usr/bin/htop"},
			named: true, rule: "htop", reason: ReasonLaunchUnreadable, command: w("htop")},
		// covers: RESUME-RULE-014
		{name: "except in detect", rules: []Rule{tool}, in: Input{Launch: w("tool -q rm"), ProgramPath: "/bin/tool"},
			named: true, rule: "tool", reason: ReasonWordExcepted},
		// covers: RESUME-RULE-051
		{name: "flag value check", rules: []Rule{tool}, in: Input{Launch: w("tool --x=1 a"), ProgramPath: "/bin/tool"},
			named: true, rule: "tool", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-050
		{name: "first trusted rule wins", rules: []Rule{hosts, ssh}, in: Input{Launch: w("ssh -A prod"), ProgramPath: "/usr/bin/ssh"},
			named: true, trusted: true, rule: "ssh", command: w("ssh -A prod")},
		// covers: RESUME-RULE-050
		{name: "first failure reported", rules: []Rule{hosts, ssh}, in: Input{Launch: w("ssh -X prod"), ProgramPath: "/usr/bin/ssh"},
			named: true, rule: "hosts", reason: ReasonFlagNotListed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.Home = home
			d, ok := New(tc.rules...).Detect(in)
			if ok != tc.named {
				t.Fatalf("named = %v, want %v (%+v)", ok, tc.named, d)
			}
			if !ok {
				return
			}
			if d.Trusted != tc.trusted || d.Rule != tc.rule || d.UntrustedReason != tc.reason {
				t.Fatalf("got %+v, want trusted=%v rule=%q reason=%q", d, tc.trusted, tc.rule, tc.reason)
			}
			if tc.command != nil && !slices.Equal(d.Command, tc.command) {
				t.Fatalf("command = %q, want %q", d.Command, tc.command)
			}
			if len(d.Command) == 0 {
				t.Fatal("empty command")
			}
		})
	}
}

// Built-in rules have no detect rules, so ordinary programs get no record.
//
// covers: RESUME-RULE-052
func TestBuiltinDetectsNothing(t *testing.T) {
	for _, l := range [][]string{w("claude"), w("htop"), w("ssh devbox")} {
		if d, ok := Builtin().Detect(Input{Launch: l, ProgramPath: "/usr/bin/" + l[0]}); ok {
			t.Fatalf("%q detected: %+v", l, d)
		}
	}
}
