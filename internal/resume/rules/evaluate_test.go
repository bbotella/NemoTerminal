// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"slices"
	"strings"
	"testing"
)

const (
	u1   = "015d3962-6f9e-45c3-92bc-c7cef5068215"
	home = "/Users/you"
	bin  = "/opt/homebrew/bin/claude"
	real = "/opt/homebrew/Caskroom/claude-code/2.1.345/claude"
)

// links stands in for symbolic links: Resolve maps a path through it.
var links = map[string]string{
	bin:                       real,
	"/opt/homebrew/bin/codex": "/opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js",
	"/usr/local/bin/codex":    "/opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js",
}

func resolve(p string) string {
	if t, ok := links[p]; ok {
		return t
	}
	return p
}

func w(s string) []string { return strings.Fields(s) }

type evalCase struct {
	name     string
	rules    *Rules
	in       Input
	trusted  bool
	rule     string
	reason   string
	command  []string
	reported []string // expected ReportedCommand; nil means unset
}

func runEval(t *testing.T, cases []evalCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := tc.rules
			if rs == nil {
				rs = Builtin()
			}
			in := tc.in
			if in.Home == "" {
				in.Home = home
			}
			if in.Resolve == nil {
				in.Resolve = resolve
			}
			d := rs.Evaluate(in)
			if d.Trusted != tc.trusted || d.UntrustedReason != tc.reason || d.Rule != tc.rule {
				t.Fatalf("got trusted=%v rule=%q reason=%q, want trusted=%v rule=%q reason=%q (command %q)",
					d.Trusted, d.Rule, d.UntrustedReason, tc.trusted, tc.rule, tc.reason, d.Command)
			}
			if tc.command != nil && !slices.Equal(d.Command, tc.command) {
				t.Fatalf("command = %q, want %q", d.Command, tc.command)
			}
			if !slices.Equal(d.ReportedCommand, tc.reported) {
				t.Fatalf("reported_command = %q, want %q", d.ReportedCommand, tc.reported)
			}
			if d.Trusted && d.UntrustedReason != "" || !d.Trusted && !slices.Contains(Reasons, d.UntrustedReason) {
				t.Fatalf("bad reason %q for trusted=%v", d.UntrustedReason, d.Trusted)
			}
			if !d.Trusted && len(d.Command) == 0 && len(in.Reported) > 0 {
				t.Fatalf("untrusted decision without a command")
			}
		})
	}
}

// claudeIn is a report from claude launched with the given command line.
func claudeIn(launch string) Input {
	return Input{
		Reported:    []string{"claude", "--resume", u1},
		Launch:      w(launch),
		ProgramPath: real,
		Cwd:         home + "/code/app",
	}
}

func TestEvaluateClaude(t *testing.T) {
	rep := []string{"claude", "--resume", u1}
	runEval(t, []evalCase{
		// covers: RESUME-RULE-012
		{name: "plain launch", in: claudeIn("claude"), trusted: true, rule: "claude", command: rep},
		// covers: RESUME-RULE-012
		{name: "kept flags in typed order, prompt and -c gone",
			in:      claudeIn("claude --dangerously-skip-permissions --model sonnet -c fix-the-build"),
			trusted: true, rule: "claude",
			command:  []string{"claude", "--resume", u1, "--dangerously-skip-permissions", "--model", "sonnet"},
			reported: rep},
		// covers: RESUME-RULE-012
		{name: "order follows the launch line",
			in:      claudeIn("claude --model opus --permission-mode plan --dangerously-skip-permissions"),
			trusted: true, rule: "claude",
			command:  []string{"claude", "--resume", u1, "--model", "opus", "--permission-mode", "plan", "--dangerously-skip-permissions"},
			reported: rep},
		// covers: RESUME-RULE-011
		{name: "attached long value kept as typed",
			in:      claudeIn("claude --model=opus"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model=opus"}, reported: rep},
		// covers: RESUME-RULE-011
		{name: "value that looks like a flag", in: claudeIn("claude --system-prompt -x"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--system-prompt", "-x"}, reported: rep},
		// covers: RESUME-RULE-011
		{name: "many values", in: claudeIn("claude --add-dir a b --model opus hello"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--add-dir", "a", "b", "--model", "opus"}, reported: rep},
		// covers: RESUME-RULE-011
		{name: "optional value taken", in: claudeIn("claude --debug hooks"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--debug", "hooks"}, reported: rep},
		// covers: RESUME-RULE-011
		{name: "optional value absent", in: claudeIn("claude --debug --verbose"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--debug", "--verbose"}, reported: rep},
		// covers: RESUME-RULE-012
		{name: "nothing after --", in: claudeIn("claude --model opus -- --dangerously-skip-permissions"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: rep},
		// covers: RESUME-RULE-012
		{name: "unlisted flag after -- is harmless", in: claudeIn("claude -- --no-such-flag"),
			trusted: true, rule: "claude", command: rep},
		// covers: RESUME-RULE-012
		{name: "dropped resume with value", in: claudeIn("claude -r " + u1 + " --model opus"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: rep},
		// covers: RESUME-RULE-013
		{name: "launch line starting with the rule's command",
			in:      claudeIn("claude --resume " + u1 + " --model opus"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: rep},
		// covers: RESUME-RULE-013
		{name: "bare --resume picker is a dropped flag", in: claudeIn("claude --resume --model opus"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: rep},
		// covers: RESUME-RULE-012
		{name: "unlisted flag", in: claudeIn("claude --no-such-flag"),
			rule: "claude", reason: ReasonFlagNotListed, command: rep},
		// covers: RESUME-RULE-012
		{name: "print refused", in: claudeIn("claude -p hello"),
			rule: "claude", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-012
		{name: "attached short value not supported", in: claudeIn("claude -nfoo"),
			rule: "claude", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-011
		{name: "value for a no-value flag", in: claudeIn("claude --dangerously-skip-permissions=yes"),
			rule: "claude", reason: ReasonFlagValue},
		// covers: RESUME-RULE-011
		{name: "missing value", in: claudeIn("claude --model"),
			rule: "claude", reason: ReasonFlagValue},
		// covers: RESUME-RULE-011
		{name: "many with no value", in: claudeIn("claude --add-dir --model opus"),
			rule: "claude", reason: ReasonFlagValue},
		// covers: RESUME-RULE-014
		{name: "except word", in: claudeIn("claude mcp serve"),
			rule: "claude", reason: ReasonWordExcepted},
		// covers: RESUME-RULE-014
		{name: "except word after a kept flag", in: claudeIn("claude --model opus agents"),
			rule: "claude", reason: ReasonWordExcepted},
		// covers: RESUME-RULE-014
		{name: "except word as a flag value", in: claudeIn("claude --agent agents"),
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--agent", "agents"}, reported: rep},
		// covers: RESUME-RULE-014
		{name: "except word only as first plain argument", in: claudeIn("claude hello mcp"),
			trusted: true, rule: "claude", command: rep},
		// covers: RESUME-RULE-014
		{name: "except word is case-sensitive", in: claudeIn("claude MCP"),
			trusted: true, rule: "claude", command: rep},
		// covers: RESUME-RULE-014
		{name: "except word after --", in: claudeIn("claude -- mcp"),
			trusted: true, rule: "claude", command: rep},
		// covers: RESUME-RULE-012
		{name: "launch unreadable",
			in:   Input{Reported: rep, ProgramPath: real, Cwd: home},
			rule: "claude", reason: ReasonLaunchUnreadable, command: rep},
		// covers: RESUME-RULE-007
		{name: "wrapped", in: func() Input { in := claudeIn("claude"); in.Wrapped = true; return in }(),
			rule: "claude", reason: ReasonWrapped},
		// covers: RESUME-RULE-003
		{name: "not a uuid", in: Input{Reported: w("claude --resume abc"), Launch: w("claude"), ProgramPath: real},
			reason: ReasonNoRule, command: w("claude --resume abc")},
		// covers: RESUME-RULE-003
		{name: "report shorter than the rule", in: Input{Reported: w("claude --resume"), Launch: w("claude"), ProgramPath: real},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-012
		{name: "extra reported words are not used",
			in:      Input{Reported: []string{"claude", "--resume", u1, "--print"}, Launch: w("claude --model opus"), ProgramPath: real},
			trusted: true, rule: "claude",
			command:  []string{"claude", "--resume", u1, "--model", "opus"},
			reported: []string{"claude", "--resume", u1, "--print"}},
	})
}

func TestEvaluateIdentity(t *testing.T) {
	codex := []string{"codex", "resume", u1}
	runEval(t, []evalCase{
		// covers: RESUME-RULE-006
		{name: "bare name, process by path", in: Input{Reported: codex, Launch: w("codex"), ProgramPath: "/opt/homebrew/bin/codex"},
			rule: "codex", trusted: true, command: codex},
		// covers: RESUME-RULE-006
		{name: "process with an odd executable name but argv0 claude",
			in:      Input{Reported: []string{"claude", "--resume", u1}, Launch: w("claude"), ProgramPath: home + "/.local/share/claude/versions/2.1.332"},
			trusted: true, rule: "claude", command: []string{"claude", "--resume", u1}},
		// covers: RESUME-RULE-006
		{name: "npm launcher counts as the program",
			in:      Input{Reported: []string{"claude", "--resume", u1}, Launch: []string{"node", bin, "--model", "opus"}, ProgramPath: "/opt/homebrew/Cellar/node/25.0.0/bin/node"},
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: []string{"claude", "--resume", u1}},
		// covers: RESUME-RULE-006
		{name: "npm launcher with interpreter options",
			in:      Input{Reported: []string{"claude", "--resume", u1}, Launch: []string{"node", "--no-warnings", bin, "--model", "opus"}, ProgramPath: "/usr/bin/node"},
			trusted: true, rule: "claude",
			command: []string{"claude", "--resume", u1, "--model", "opus"}, reported: []string{"claude", "--resume", u1}},
		// covers: RESUME-RULE-006
		{name: "absolute report through a symlink",
			in:      Input{Reported: []string{bin, "--resume", u1}, Launch: w("claude"), ProgramPath: real},
			trusted: true, rule: "claude", command: []string{bin, "--resume", u1}},
		// covers: RESUME-RULE-006
		{name: "absolute report of an npm script",
			in:      Input{Reported: []string{"/opt/homebrew/bin/codex", "resume", u1}, Launch: []string{"node", "/usr/local/bin/codex"}, ProgramPath: "/usr/bin/node"},
			trusted: true, rule: "codex", command: []string{"/opt/homebrew/bin/codex", "resume", u1}},
		// covers: RESUME-RULE-006
		{name: "path merely ending in the name",
			in:   Input{Reported: []string{"/tmp/x/codex", "resume", u1}, Launch: w("codex"), ProgramPath: "/opt/homebrew/bin/codex"},
			rule: "codex", reason: ReasonProgramDiffers},
		// covers: RESUME-RULE-006
		{name: "argv0 does not vouch for a path when the executable is known",
			in:   Input{Reported: []string{"/tmp/x/codex", "resume", u1}, Launch: w("/tmp/x/codex"), ProgramPath: "/opt/homebrew/bin/codex"},
			rule: "codex", reason: ReasonProgramDiffers},
		// covers: RESUME-RULE-006
		{name: "argv0 path used when the executable is unknown",
			in:      Input{Reported: []string{"/tmp/x/codex", "resume", u1}, Launch: w("/tmp/x/codex")},
			trusted: true, rule: "codex", command: []string{"/tmp/x/codex", "resume", u1}},
		// covers: RESUME-RULE-006
		{name: "relative report never matched by name",
			in:     Input{Reported: []string{"./codex", "resume", u1}, Launch: w("./codex"), ProgramPath: "/opt/homebrew/bin/codex"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-006
		{name: "another program reports codex",
			in:   Input{Reported: codex, Launch: w("bash x.sh"), ProgramPath: "/bin/bash"},
			rule: "codex", reason: ReasonProgramDiffers},
		// covers: RESUME-RULE-006
		{name: "nothing known about the process",
			in:   Input{Reported: codex},
			rule: "codex", reason: ReasonLaunchUnreadable},
		// covers: RESUME-RULE-006
		{name: "unknown program", in: Input{Reported: w("vim -S x"), Launch: w("vim"), ProgramPath: "/usr/bin/vim"},
			reason: ReasonNoRule, command: w("vim -S x")},
		// covers: RESUME-RULE-006
		{name: "name is case-sensitive", in: Input{Reported: []string{"Codex", "resume", u1}, Launch: w("Codex"), ProgramPath: "/x/Codex"},
			reason: ReasonNoRule},
	})
}

func TestEvaluateNoFlags(t *testing.T) {
	runEval(t, []evalCase{
		// covers: RESUME-RULE-010
		{name: "launch line not read", in: Input{Reported: []string{"codex", "resume", u1}, Launch: w("codex --anything goes here"), ProgramPath: "/opt/homebrew/bin/codex"},
			trusted: true, rule: "codex", command: []string{"codex", "resume", u1}},
		// covers: RESUME-RULE-010
		{name: "launch unreadable is fine without flags", in: Input{Reported: []string{"codex", "resume", u1}, ProgramPath: "/opt/homebrew/bin/codex"},
			trusted: true, rule: "codex", command: []string{"codex", "resume", u1}},
		// covers: RESUME-RULE-010
		{name: "report goes on past the command", in: Input{Reported: []string{"codex", "resume", u1, "--yolo"}, Launch: w("codex"), ProgramPath: "/opt/homebrew/bin/codex"},
			rule: "codex", reason: ReasonFlagsDiffer},
		// covers: RESUME-RULE-003
		{name: "opencode id", in: Input{Reported: w("opencode --session ses_01ABC"), Launch: w("opencode"), ProgramPath: "/usr/local/bin/opencode"},
			trusted: true, rule: "opencode", command: w("opencode --session ses_01ABC")},
		// covers: RESUME-RULE-003
		{name: "opencode id with a dash", in: Input{Reported: w("opencode --session ses-01"), Launch: w("opencode"), ProgramPath: "/usr/local/bin/opencode"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-003
		{name: "pi", in: Input{Reported: []string{"pi", "--session", u1}, Launch: w("pi --model x"), ProgramPath: "/usr/local/bin/pi"},
			trusted: true, rule: "pi", command: []string{"pi", "--session", u1}},
	})
}

func TestEvaluateCustomRules(t *testing.T) {
	nvim := New(Rule{Name: "nvim", Command: []Matcher{Exact("nvim"), Exact("-S"), Under("~/.local/state/nvim/sessions")}})
	sess := home + "/.local/state/nvim/sessions/a.vim"
	amp := New(Rule{Name: "amp", Command: []Matcher{Exact("amp"), Exact("threads"), Exact("continue"), UUID("T-")}})
	cursor := New(Rule{Name: "cursor", Command: []Matcher{OneOf("agent", "cursor-agent"), OneOf("--resume", "-r"), UUID("")}})
	dirRule := New(Rule{Name: "claude", Command: []Matcher{Exact("claude"), Exact("--resume"), UUID("")}, Flags: map[string]Flag{}, Dir: []string{"~/code", "/srv"}})
	pathRule := New(
		Rule{Name: "byname", Command: []Matcher{Exact("tool"), ID("")}},
		Rule{Name: "bypath", Command: []Matcher{Exact("/opt/tool"), ID("")}},
	)
	crush := Builtin()
	runEval(t, []evalCase{
		// covers: RESUME-RULE-004
		{name: "under", rules: nvim, in: Input{Reported: []string{"nvim", "-S", sess}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim"},
			trusted: true, rule: "nvim", command: []string{"nvim", "-S", sess}},
		// covers: RESUME-RULE-004
		{name: "under: the dir itself", rules: nvim, in: Input{Reported: []string{"nvim", "-S", home + "/.local/state/nvim/sessions"}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-004
		{name: "under: dot-dot", rules: nvim, in: Input{Reported: []string{"nvim", "-S", home + "/.local/state/nvim/sessions/../../x"}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-004
		{name: "under: relative path in a report", rules: nvim, in: Input{Reported: []string{"nvim", "-S", "a.vim"}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim", Cwd: home + "/.local/state/nvim/sessions"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-004
		{name: "under: sibling with the same prefix", rules: nvim, in: Input{Reported: []string{"nvim", "-S", home + "/.local/state/nvim/sessions2/a"}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-004
		{name: "under: unknown home", rules: nvim, in: Input{Home: "/", Reported: []string{"nvim", "-S", "/.local/state/nvim/sessions/a"}, Launch: w("nvim"), ProgramPath: "/usr/bin/nvim"},
			trusted: true, rule: "nvim"},
		// covers: RESUME-RULE-003
		{name: "uuid with prefix", rules: amp, in: Input{Reported: []string{"amp", "threads", "continue", "T-" + u1}, Launch: w("amp"), ProgramPath: "/x/amp"},
			trusted: true, rule: "amp"},
		// covers: RESUME-RULE-003
		{name: "uuid without its prefix", rules: amp, in: Input{Reported: []string{"amp", "threads", "continue", u1}, Launch: w("amp"), ProgramPath: "/x/amp"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-003
		{name: "prefix is case-sensitive", rules: amp, in: Input{Reported: []string{"amp", "threads", "continue", "t-" + u1}, Launch: w("amp"), ProgramPath: "/x/amp"},
			reason: ReasonNoRule},
		// covers: RESUME-RULE-003
		{name: "one of: program and flag", rules: cursor, in: Input{Reported: []string{"cursor-agent", "-r", u1}, Launch: w("cursor-agent"), ProgramPath: "/x/cursor-agent"},
			trusted: true, rule: "cursor"},
		// covers: RESUME-RULE-005
		{name: "dir allowed", rules: dirRule, in: func() Input { in := claudeIn("claude"); return in }(),
			trusted: true, rule: "claude"},
		// covers: RESUME-RULE-005
		{name: "dir itself allowed", rules: dirRule, in: func() Input { in := claudeIn("claude"); in.Cwd = home + "/code"; return in }(),
			trusted: true, rule: "claude"},
		// covers: RESUME-RULE-005
		{name: "second dir", rules: dirRule, in: func() Input { in := claudeIn("claude"); in.Cwd = "/srv/x"; return in }(),
			trusted: true, rule: "claude"},
		// covers: RESUME-RULE-005
		{name: "dir not allowed", rules: dirRule, in: func() Input { in := claudeIn("claude"); in.Cwd = home + "/codex"; return in }(),
			rule: "claude", reason: ReasonDirNotAllowed},
		// covers: RESUME-RULE-005
		{name: "dir is case-sensitive", rules: dirRule, in: func() Input { in := claudeIn("claude"); in.Cwd = home + "/Code/x"; return in }(),
			rule: "claude", reason: ReasonDirNotAllowed},
		// covers: RESUME-RULE-005
		{name: "no cwd with dir", rules: dirRule, in: func() Input { in := claudeIn("claude"); in.Cwd = ""; return in }(),
			rule: "claude", reason: ReasonDirNotAllowed},
		// covers: RESUME-RULE-012
		{name: "empty flags table refuses any flag", rules: dirRule, in: claudeIn("claude --model opus"),
			rule: "claude", reason: ReasonFlagNotListed},
		// covers: RESUME-RULE-006
		{name: "exact path rule first", rules: pathRule, in: Input{Reported: w("/opt/tool abc"), Launch: w("tool"), ProgramPath: "/opt/tool"},
			trusted: true, rule: "bypath", command: w("/opt/tool abc")},
		// covers: RESUME-RULE-006
		{name: "bare report with a path rule runs the path", rules: New(Rule{Name: "p", Command: []Matcher{Exact("/opt/tool"), ID("")}}),
			in:      Input{Reported: w("tool abc"), Launch: w("tool"), ProgramPath: "/opt/tool"},
			trusted: true, rule: "p", command: w("/opt/tool abc"), reported: w("tool abc")},
		// covers: RESUME-RULE-006
		{name: "path rule, other file", rules: New(Rule{Name: "p", Command: []Matcher{Exact("/opt/tool"), ID("")}}),
			in:   Input{Reported: w("tool abc"), Launch: w("tool"), ProgramPath: "/usr/bin/tool"},
			rule: "p", reason: ReasonProgramDiffers},
		// covers: RESUME-RULE-014
		{name: "crush -c value is not a word", rules: crush, in: Input{Reported: []string{"crush", "--session", u1}, Launch: w("crush -c run"), ProgramPath: "/x/crush"},
			trusted: true, rule: "crush", command: []string{"crush", "--session", u1}},
		// covers: RESUME-RULE-014
		{name: "crush run", rules: crush, in: Input{Reported: []string{"crush", "--session", u1}, Launch: w("crush run hi"), ProgramPath: "/x/crush"},
			rule: "crush", reason: ReasonWordExcepted},
		// covers: RESUME-RULE-014
		{name: "crush -y run", rules: crush, in: Input{Reported: []string{"crush", "--session", u1}, Launch: w("crush -y run"), ProgramPath: "/x/crush"},
			rule: "crush", reason: ReasonWordExcepted},
		// covers: RESUME-RULE-014
		{name: "crush prompt starting with the word", rules: crush, in: Input{Reported: []string{"crush", "--session", u1}, Launch: []string{"crush", "run the tests"}, ProgramPath: "/x/crush"},
			trusted: true, rule: "crush"},
		// covers: RESUME-RULE-014
		{name: "crush -- run", rules: crush, in: Input{Reported: []string{"crush", "--session", u1}, Launch: w("crush -- run"), ProgramPath: "/x/crush"},
			trusted: true, rule: "crush"},
		// covers: RESUME-RULE-001
		{name: "detect rules never judge a report", rules: New(Rule{Name: "x", Command: []Matcher{Exact("x"), Any()}, Detect: true}),
			in:     Input{Reported: w("x y"), Launch: w("x y"), ProgramPath: "/bin/x"},
			reason: ReasonNoRule},
	})
}

// covers: RESUME-RULE-031
func TestIncomplete(t *testing.T) {
	for _, rs := range []*Rules{nil, Incomplete(), {}} {
		d := rs.Evaluate(claudeIn("claude"))
		if d.Trusted || d.UntrustedReason != ReasonConfigIncomplete || len(d.Command) == 0 {
			t.Fatalf("Evaluate = %+v", d)
		}
		d = rs.Recheck(Input{Reported: []string{"claude", "--resume", u1}})
		if d.Trusted || d.UntrustedReason != ReasonConfigIncomplete {
			t.Fatalf("Recheck = %+v", d)
		}
		if _, ok := rs.Detect(Input{Launch: w("htop"), ProgramPath: "/usr/bin/htop"}); ok {
			t.Fatal("Detect named a program with no rules loaded")
		}
		if rs.Complete() || rs.List() != nil && len(rs.List()) != 0 {
			t.Fatal("incomplete rules look complete")
		}
	}
	if !New().Complete() {
		t.Fatal("New() is not complete")
	}
	// An empty but complete rule set trusts nothing for want of a rule.
	if d := New().Evaluate(claudeIn("claude")); d.UntrustedReason != ReasonNoRule {
		t.Fatalf("empty rules: %+v", d)
	}
}

// covers: RESUME-RULE-030
func TestEmptyReport(t *testing.T) {
	d := Builtin().Evaluate(Input{})
	if d.Trusted || d.UntrustedReason != ReasonNoRule {
		t.Fatalf("%+v", d)
	}
}

// covers: RESUME-RULE-015
func TestRecheck(t *testing.T) {
	saved := []string{"claude", "--resume", u1, "--model", "opus", "--dangerously-skip-permissions"}
	cases := []struct {
		name   string
		rules  *Rules
		cmd    []string
		cwd    string
		reason string
	}{
		{"still trusted", Builtin(), saved, home, ""},
		{"no flags at all", Builtin(), saved[:3], home, ""},
		{"flag now dropped", func() *Rules {
			r := Builtin().List()
			r[0].Flags["--dangerously-skip-permissions"] = drop0
			return New(r...)
		}(), saved, home, ReasonFlagsDiffer},
		{"flag now refused", func() *Rules {
			r := Builtin().List()
			r[0].Flags["--dangerously-skip-permissions"] = refuse0
			return New(r...)
		}(), saved, home, ReasonFlagNotListed},
		{"flag now unlisted", func() *Rules {
			r := Builtin().List()
			delete(r[0].Flags, "--model")
			return New(r...)
		}(), saved, home, ReasonFlagNotListed},
		{"rule removed", func() *Rules {
			r := Builtin().List()
			return New(r[1:]...)
		}(), saved, home, ReasonNoRule},
		{"dir added", func() *Rules {
			r := Builtin().List()
			r[0].Dir = []string{"~/code"}
			return New(r...)
		}(), saved, home, ReasonDirNotAllowed},
		{"plain word in a saved command", Builtin(), append(saved[:3:3], "hello"), home, ReasonFlagsDiffer},
		{"flagless rule with extra", Builtin(), []string{"codex", "resume", u1, "x"}, home, ReasonFlagsDiffer},
		{"flagless rule", Builtin(), []string{"codex", "resume", u1}, home, ""},
		{"missing value", Builtin(), []string{"claude", "--resume", u1, "--model"}, home, ReasonFlagValue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.rules.Recheck(Input{Reported: tc.cmd, Cwd: tc.cwd, Home: home})
			if d.UntrustedReason != tc.reason || d.Trusted != (tc.reason == "") {
				t.Fatalf("got %+v, want reason %q", d, tc.reason)
			}
			if d.Trusted && !slices.Equal(d.Command, tc.cmd) {
				t.Fatalf("command %q, want %q", d.Command, tc.cmd)
			}
		})
	}
}

// The decision must not alias the input.
//
// covers: RESUME-RULE-033
func TestNoAliasing(t *testing.T) {
	in := claudeIn("claude --model opus")
	d := Builtin().Evaluate(in)
	d.Command[0] = "x"
	d.ReportedCommand[0] = "y"
	if in.Reported[0] != "claude" {
		t.Fatal("decision aliases the report")
	}
	rs := Builtin()
	l := rs.List()
	l[0].Flags["--model"] = refuse0
	if d := rs.Evaluate(claudeIn("claude --model opus")); !d.Trusted {
		t.Fatal("List aliases the rule set")
	}
}
