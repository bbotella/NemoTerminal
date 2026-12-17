// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"strings"
	"testing"
)

// covers: RESUME-RULE-003
func TestMatchers(t *testing.T) {
	env := matchEnv{home: home, cwd: home + "/code/rex"}
	denv := env
	denv.detect = true
	cases := []struct {
		m    Matcher
		arg  string
		env  matchEnv
		want bool
	}{
		{Exact("--resume"), "--resume", env, true},
		{Exact("--resume"), "--Resume", env, false},
		{OneOf("--resume", "-r"), "-r", env, true},
		{OneOf("--resume", "-r"), "-c", env, false},
		{UUID(""), u1, env, true},
		{UUID(""), strings.ToUpper(u1), env, true},
		{UUID(""), u1[:35], env, false},
		{UUID(""), u1 + "0", env, false},
		{UUID(""), strings.Replace(u1, "-", "_", 1), env, false},
		{UUID(""), "g15d3962-6f9e-45c3-92bc-c7cef5068215", env, false},
		{UUID("T-"), "T-" + u1, env, true},
		{UUID("T-"), "T-T-" + u1, env, false},
		{ID(""), "abc_123", env, true},
		{ID(""), strings.Repeat("a", 128), env, true},
		{ID(""), strings.Repeat("a", 129), env, false},
		{ID(""), "", env, false},
		{ID(""), "a-b", env, false},
		{ID(""), "a.b", env, false},
		{ID("ses_"), "ses_x", env, true},
		{ID("ses_"), "ses_", env, false},
		{Name(""), "my-proj", env, true},
		{Name(""), "1234.tty.host", env, true},
		{Name(""), "deploy/web", env, true},
		{Name(""), "-x", env, false},
		{Name(""), "/abs", env, false},
		{Name(""), "a/../b", env, false},
		{Name(""), "a b", env, false},
		{Name(""), "a;b", env, false},
		{Name(""), "", env, false},
		{Any(), "x", env, true},
		{Any(), "-x", env, false},
		{Any(), "", env, false},
		{Under("~/code"), home + "/code/a", env, true},
		{Under("~/code"), home + "/code", env, false},
		{Under("~/code"), home + "/code/", env, false},
		{Under("~/code"), home + "/code/./a", env, true},
		{Under("~/code"), home + "/code/../code/a", env, false},
		{Under("~/code"), home + "/codex/a", env, false},
		{Under("~/code"), "a", env, false},
		{Under("~/code"), "main.go", denv, true},
		{Under("~/code"), "./main.go", denv, true},
		{Under("~/code"), "../x", denv, false},
		{Under("/"), "/x", env, true},
		{Under("/"), "/", env, false},
		{Under("~"), home + "/x", env, true},
		{Under("~/x"), "/x/y", matchEnv{}, false},
		{Under("rel"), "rel/x", denv, false},
	}
	for _, tc := range cases {
		if got := tc.m.match(tc.arg, tc.env); got != tc.want {
			t.Errorf("%v.match(%q, detect=%v) = %v, want %v", tc.m, tc.arg, tc.env.detect, got, tc.want)
		}
	}
}

// Placeholders as the reference's config check prints them.
//
// covers: RESUME-RULE-021
func TestDescribe(t *testing.T) {
	cases := []struct {
		r    Rule
		want string
	}{
		{Rule{Command: []Matcher{Exact("amp"), Exact("threads"), Exact("continue"), UUID("T-")}}, "amp threads continue T-<uuid>"},
		{Rule{Command: []Matcher{OneOf("agent", "cursor-agent"), OneOf("--resume", "-r"), ID("")}}, "<one of agent, cursor-agent> <one of --resume, -r> <id>"},
		{Rule{Command: []Matcher{Exact("tmux"), Exact("attach"), Exact("-t"), Name("")}}, "tmux attach -t <name>"},
		{Rule{Command: []Matcher{Exact("ssh"), Any()}}, "ssh <any argument>"},
		{Rule{Command: []Matcher{Exact("/usr/bin/nvim"), Exact("-S"), Under("~/.cache/nvim-sessions")}}, "/usr/bin/nvim -S <path under ~/.cache/nvim-sessions>"},
		{Rule{Command: []Matcher{Exact("npm run dev")}}, `"npm run dev"`},
		{Rule{Command: []Matcher{Exact("x"), Exact("")}}, `x ""`},
	}
	for _, tc := range cases {
		if got := tc.r.CommandString(); got != tc.want {
			t.Errorf("CommandString = %q, want %q", got, tc.want)
		}
	}
	ssh := Rule{Flags: map[string]Flag{"-A": keep0, "-p": keep1, "-o": dropN, "-q": {Refuse, ValuesOptional}}}
	if k, d := ssh.FlagCounts(); k != 2 || d != 1 {
		t.Errorf("FlagCounts = %d, %d; want 2, 1 (refused flags count in neither)", k, d)
	}
	if got := strings.Join(ssh.FlagNames(), ","); got != "-A,-o,-p,-q" {
		t.Errorf("FlagNames = %s", got)
	}
}

// The mistakes the reference leaves a rule out for.
//
// covers: RESUME-RULE-020, RESUME-RULE-002
func TestValidate(t *testing.T) {
	ok := Rule{Name: "x", Command: []Matcher{Exact("x"), UUID("")}}
	with := func(f func(*Rule)) Rule { r := ok.clone(); f(&r); return r }
	bad := map[string]Rule{
		"no name":            with(func(r *Rule) { r.Name = "" }),
		"dotted name":        with(func(r *Rule) { r.Name = "my.tool" }),
		"empty command":      with(func(r *Rule) { r.Command = nil }),
		"program matcher":    with(func(r *Rule) { r.Command[0] = UUID("") }),
		"empty program":      with(func(r *Rule) { r.Command[0] = Exact("") }),
		"empty one-of":       with(func(r *Rule) { r.Command[1] = OneOf() }),
		"relative under":     with(func(r *Rule) { r.Command[1] = Under("rel") }),
		"any without detect": with(func(r *Rule) { r.Command[1] = Any() }),
		"relative dir":       with(func(r *Rule) { r.Dir = []string{"rel/dir"} }),
		"except w/o flags":   with(func(r *Rule) { r.Except = []string{"y"} }),
		"except flag":        with(func(r *Rule) { r.Flags = map[string]Flag{}; r.Except = []string{"-a"} }),
		"except empty":       with(func(r *Rule) { r.Flags = map[string]Flag{}; r.Except = []string{""} }),
		"except space":       with(func(r *Rule) { r.Flags = map[string]Flag{}; r.Except = []string{"a b"} }),
		"flag without dash":  with(func(r *Rule) { r.Flags = map[string]Flag{"a": keep0} }),
		"flag with =":        with(func(r *Rule) { r.Flags = map[string]Flag{"--a=b": keep0} }),
		"flag --":            with(func(r *Rule) { r.Flags = map[string]Flag{"--": keep0} }),
		"bad action":         with(func(r *Rule) { r.Flags = map[string]Flag{"-a": {Action(9), ValuesNone}} }),
		"bad values":         with(func(r *Rule) { r.Flags = map[string]Flag{"-a": {Keep, Values(-1)}} }),
		"run w/o detect":     with(func(r *Rule) { r.Run = []string{"y"} }),
		"empty run":          with(func(r *Rule) { r.Detect = true; r.Run = []string{} }),
		"run empty program":  with(func(r *Rule) { r.Detect = true; r.Run = []string{""} }),
	}
	for name, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, r)
		}
	}
	good := []Rule{
		ok,
		with(func(r *Rule) { r.Flags = map[string]Flag{}; r.Except = []string{"run"} }),
		with(func(r *Rule) { r.Command[1] = Any(); r.Detect = true }),
		with(func(r *Rule) { r.Detect = true; r.Run = []string{"y"} }),
		with(func(r *Rule) { r.Dir = []string{"~", "~/code", "/srv"} }),
		with(func(r *Rule) { r.Command[0] = OneOf("a", "/usr/bin/b") }),
		with(func(r *Rule) { r.Command = append(r.Command, Exact("")) }),
	}
	for i, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("good[%d]: %v", i, err)
		}
	}
}

func TestStrings(t *testing.T) {
	if Keep.String() != "keep" || Drop.String() != "drop" || Refuse.String() != "refuse" {
		t.Error("action names")
	}
	if ValuesNone.String() != "none" || ValuesOne.String() != "1" || ValuesOptional.String() != "optional" || ValuesMany.String() != "many" {
		t.Error("values names")
	}
}
