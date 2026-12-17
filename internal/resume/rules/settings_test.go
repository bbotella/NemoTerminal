// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// set builds a setting at line n of init.lua.
func set(n int, key string, v any) Setting {
	return Setting{Key: key, Value: v, Source: "init.lua:" + itoa(n)}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// lua mimics what rex.set hands over for a few common Lua values.
func list(xs ...any) []any { return xs }
func tbl(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

var uuidM = tbl("match", "uuid")

func names(a *Applied) []string {
	var out []string
	for _, r := range a.Rules.List() {
		out = append(out, r.Name)
	}
	return out
}

func omitted(a *Applied) []string {
	var out []string
	for _, o := range a.Omitted {
		out = append(out, o.Name+" "+o.Reason+" "+o.Source)
	}
	return out
}

func warnings(a *Applied) []string {
	var out []string
	for _, w := range a.Warnings {
		out = append(out, w.Source+": "+w.Message)
	}
	return out
}

func info(t *testing.T, a *Applied, name string) RuleInfo {
	t.Helper()
	for _, ri := range a.Info {
		if ri.Rule.Name == name {
			return ri
		}
	}
	t.Fatalf("no rule %q in force (in force: %v, omitted: %v, warnings: %v)", name, names(a), omitted(a), warnings(a))
	return RuleInfo{}
}

func hasWarning(a *Applied, src, part string) bool {
	for _, w := range a.Warnings {
		if w.Source == src && strings.Contains(w.Message, part) {
			return true
		}
	}
	return false
}

var allBuiltins = []string{"claude", "codex", "copilot", "crush", "gemini", "opencode", "pi", "vibe"}

// covers: RESUME-RULE-060
func TestApplyNoSettings(t *testing.T) {
	a := Apply(nil)
	if !reflect.DeepEqual(names(a), allBuiltins) || len(a.Omitted) != 0 || len(a.Warnings) != 0 {
		t.Fatalf("rules %v, omitted %v, warnings %v", names(a), omitted(a), warnings(a))
	}
	if !a.Rules.Complete() {
		t.Error("rules from settings must be complete")
	}
	for i, r := range Builtin().List() {
		if !reflect.DeepEqual(a.Rules.List()[i], r) {
			t.Errorf("built-in %s changed", r.Name)
		}
		if !info(t, a, r.Name).BuiltIn {
			t.Errorf("%s is not marked built in", r.Name)
		}
	}
}

// covers: RESUME-RULE-067
func TestDocRoundTrip(t *testing.T) {
	rs := append(Builtin().List(), Rule{
		Name:    "ssh",
		Command: []Matcher{OneOf("ssh", "/usr/bin/ssh"), Any(), Name("x-"), Under("~/code"), ID("")},
		Flags:   map[string]Flag{"-A": keep0, "-p": keep1, "-L": dropN, "-o": keepOpt, "-x": refuse0},
		Dir:     []string{"~/a", "/b"},
		Except:  []string{"w"},
		Detect:  true,
		Run:     []string{"ssh", "h"},
		Env:     []string{"A", "B"},
	})
	for _, r := range rs {
		// Through JSON, as the values would come from Lua.
		b, _ := json.Marshal(r.Doc())
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			t.Fatal(err)
		}
		got, m := parseRule(r.Name, doc)
		if m != nil {
			t.Fatalf("%s: %s", r.Name, m.msg)
		}
		if !reflect.DeepEqual(got, r) {
			t.Errorf("%s: round trip\n got %+v\nwant %+v", r.Name, got, r)
		}
	}
}

// covers: RESUME-RULE-061, RESUME-RULE-063, RESUME-RULE-064
func TestApplyDocumentedExample(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.trust.codex", false),
		set(2, "resume.trust.claude.dir", "~/code"),
		set(3, "resume.trust.claude.flags.--dangerously-skip-permissions", false),
		set(4, "resume.trust.nvim", tbl("command", list("nvim", "-S", tbl("match", "under", "dir", "~/.local/state/nvim/sessions")))),
	})
	want := []string{"claude", "copilot", "crush", "gemini", "nvim", "opencode", "pi", "vibe"}
	if !reflect.DeepEqual(names(a), want) {
		t.Fatalf("rules %v", names(a))
	}
	if got := omitted(a); !reflect.DeepEqual(got, []string{"codex removed init.lua:1"}) {
		t.Errorf("omitted %v", got)
	}
	if !reflect.DeepEqual(a.Removed, []Removal{{"resume.trust.codex", "init.lua:1"}}) {
		t.Errorf("removed %v", a.Removed)
	}
	c := info(t, a, "claude")
	if !c.BuiltIn || c.PartSource("dir") != "init.lua:2" || !reflect.DeepEqual(c.Rule.Dir, []string{"~/code"}) {
		t.Errorf("claude info %+v", c)
	}
	if _, ok := c.Rule.Flags["--dangerously-skip-permissions"]; ok {
		t.Error("the flag set to false is still listed")
	}
	if k, d := c.Rule.FlagCounts(); k != 43 || d != 12 {
		t.Errorf("claude flags %d kept, %d dropped", k, d)
	}
	if fc := c.FlagChanges(); len(fc) != 1 || !fc[0].Removed || fc[0].Source != "init.lua:3" {
		t.Errorf("flag changes %+v", fc)
	}
	n := info(t, a, "nvim")
	if n.BuiltIn || n.Source != "init.lua:4" || n.Rule.CommandString() != "nvim -S <path under ~/.local/state/nvim/sessions>" {
		t.Errorf("nvim info %+v", n)
	}
	if len(a.Warnings) != 0 {
		t.Errorf("warnings %v", warnings(a))
	}
	// The rules decide as configured.
	d := a.Rules.Evaluate(Input{Reported: w("claude --resume " + u1), Launch: w("claude --resume " + u1),
		ProgramPath: real, Cwd: home + "/elsewhere", Home: home, Resolve: resolve})
	if d.Trusted || d.UntrustedReason != ReasonDirNotAllowed {
		t.Errorf("claude outside ~/code: %+v", d)
	}
	d = a.Rules.Evaluate(Input{Reported: w("claude --resume " + u1), Launch: w("claude --dangerously-skip-permissions"),
		ProgramPath: real, Cwd: home + "/code/x", Home: home, Resolve: resolve})
	if d.Trusted || d.UntrustedReason != ReasonFlagNotListed {
		t.Errorf("claude with the removed flag: %+v", d)
	}
	d = a.Rules.Evaluate(Input{Reported: w("codex resume " + u1), Launch: w("codex"), ProgramPath: "/opt/homebrew/bin/codex",
		Cwd: home, Home: home, Resolve: resolve})
	if d.Trusted || d.UntrustedReason != ReasonNoRule {
		t.Errorf("codex after removal: %+v", d)
	}
}

// covers: RESUME-RULE-063, RESUME-RULE-064
func TestApplyDefaultsOff(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.defaults", false),
		set(2, "resume.trust.claude.dir", "~/code"),
		set(3, "resume.trust.codex", tbl("command", list("codex", "resume", uuidM))),
		set(4, "resume.trust.gemini.flags.--model", "drop"),
		set(5, "resume.trust.pi", false),
	})
	if got := names(a); !reflect.DeepEqual(got, []string{"codex"}) {
		t.Fatalf("rules %v", got)
	}
	if c := info(t, a, "codex"); c.BuiltIn || c.Source != "init.lua:3" {
		t.Errorf("codex info %+v", c)
	}
	want := []string{"claude defaults_off init.lua:1", "copilot defaults_off init.lua:1", "crush defaults_off init.lua:1",
		"gemini defaults_off init.lua:1", "opencode defaults_off init.lua:1", "pi removed init.lua:5", "vibe defaults_off init.lua:1"}
	if got := omitted(a); !reflect.DeepEqual(got, want) {
		t.Errorf("omitted\n got %v\nwant %v", got, want)
	}
	if len(a.Warnings) != 2 || !hasWarning(a, "init.lua:2", "resume.trust.claude.dir") || !hasWarning(a, "init.lua:4", "resume.trust.gemini.flags.--model") {
		t.Errorf("warnings %v", warnings(a))
	}
	// Setting it back to true restores the built-ins.
	a = Apply([]Setting{set(1, "resume.defaults", false), set(2, "resume.defaults", true)})
	if !reflect.DeepEqual(names(a), allBuiltins) {
		t.Errorf("rules %v", names(a))
	}
}

// covers: RESUME-RULE-061, RESUME-RULE-062
func TestApplyParts(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.trust.claude.flags.--model", "drop"),
		set(2, "resume.trust.claude.flags.--verbose", list("drop")),
		set(3, "resume.trust.claude.flags.--newflag", tbl("1", "keep", "values", "many")),
		set(4, "resume.trust.claude.flags.--other", "keep"),
		set(5, "resume.trust.claude.flags.--nothere", false),
		set(6, "resume.trust.claude.flags.--print", "refuse"),
		set(7, "resume.trust.claude.except", false),
		set(8, "resume.trust.claude.dir", false),
		set(9, "resume.trust.crush.except", "run"),
		set(10, "resume.trust.gemini.dir", list("~/a", "/b")),
	})
	c := info(t, a, "claude")
	if c.Rule.Flags["--model"] != (Flag{Drop, ValuesOne}) {
		t.Errorf("--model %+v: a drop change keeps the value count", c.Rule.Flags["--model"])
	}
	if c.Rule.Flags["--newflag"] != (Flag{Keep, ValuesMany}) || c.Rule.Flags["--print"] != (Flag{Refuse, ValuesNone}) {
		t.Errorf("flags %+v %+v", c.Rule.Flags["--newflag"], c.Rule.Flags["--print"])
	}
	if k, d := c.Rule.FlagCounts(); k != 44 || d != 14 {
		t.Errorf("claude %d kept, %d dropped", k, d)
	}
	if c.Rule.Except != nil || c.Rule.Dir != nil || c.PartSource("except") != "init.lua:7" || c.PartSource("dir") != "init.lua:8" {
		t.Errorf("claude except %v dir %v", c.Rule.Except, c.Rule.Dir)
	}
	var order []string
	for _, fc := range c.FlagChanges() {
		order = append(order, fc.Flag)
	}
	if want := []string{"--nothere", "--model", "--verbose", "--newflag", "--other", "--print"}; !reflect.DeepEqual(order, want) {
		t.Errorf("flag change order %v, want %v", order, want)
	}
	if got := info(t, a, "crush").Rule.Except; !reflect.DeepEqual(got, []string{"run"}) {
		t.Errorf("crush except %v", got)
	}
	if got := info(t, a, "gemini").Rule.Dir; !reflect.DeepEqual(got, []string{"~/a", "/b"}) {
		t.Errorf("gemini dir %v", got)
	}
	if len(a.Warnings) != 0 {
		t.Errorf("warnings %v", warnings(a))
	}
}

// covers: RESUME-RULE-061
func TestApplyOrder(t *testing.T) {
	// A whole rule set after a part replaces that part too.
	a := Apply([]Setting{
		set(1, "resume.trust.claude.dir", "~/code"),
		set(2, "resume.trust.claude", tbl("command", list("claude", "--resume", uuidM), "flags", tbl("--model", tbl("1", "keep", "values", json.Number("1"))))),
	})
	c := info(t, a, "claude")
	if c.BuiltIn || c.Source != "init.lua:2" || c.Rule.Dir != nil || len(c.Rule.Flags) != 1 || len(c.Changes) != 0 {
		t.Errorf("claude %+v", c)
	}
	// A part set after a whole rule applies on top of it.
	a = Apply([]Setting{
		set(1, "resume.trust.x", tbl("command", list("x"))),
		set(2, "resume.trust.x.dir", "~/code"),
		set(3, "resume.trust.x", false),
		set(4, "resume.trust.x", tbl("command", list("y"))),
	})
	if x := info(t, a, "x"); x.Rule.Dir != nil || x.Rule.CommandString() != "y" || x.Source != "init.lua:4" {
		t.Errorf("x %+v", x)
	}
	// A table under resume.trust sets each rule in it.
	a = Apply([]Setting{set(1, "resume.trust", tbl("codex", false, "a", tbl("command", list("a"))))})
	if !reflect.DeepEqual(names(a), []string{"a", "claude", "copilot", "crush", "gemini", "opencode", "pi", "vibe"}) {
		t.Errorf("rules %v", names(a))
	}
	// Removing a rule the file made itself is not reported.
	a = Apply([]Setting{set(1, "resume.trust.g", tbl("command", list("g"))), set(2, "resume.trust.g", false), set(3, "resume.trust.never", false)})
	if len(a.Omitted) != 0 || len(a.Removed) != 0 {
		t.Errorf("omitted %v removed %v", a.Omitted, a.Removed)
	}
}

// covers: RESUME-RULE-064, RESUME-RULE-066
func TestApplyMistakes(t *testing.T) {
	cases := []struct {
		name    string
		s       []Setting
		out     string // rule left out
		src     string // line blamed
		message string // part of the warning
	}{
		{"misspelt action on a built-in", []Setting{set(1, "resume.trust.codex", false), set(2, "resume.trust.claude.dir", "~/code"),
			set(3, "resume.trust.claude.flags.--dangerously-skip-permissions", "keeep")},
			"claude", "init.lua:3", `flags: "--dangerously-skip-permissions": unknown action "keeep" (did you mean "keep"?), so this rule is ignored`},
		{"unknown member by key", []Setting{set(1, "resume.trust.codex.dirs", "~/code")},
			"codex", "init.lua:1", `unknown member "dirs" (did you mean "dir"?)`},
		{"unknown member in a rule", []Setting{set(1, "resume.trust.w", tbl("cmd", list("x")))},
			"w", "init.lua:1", `setting: resume.trust.w: unknown member "cmd" (did you mean "command"?), so this rule is ignored`},
		{"dotted name", []Setting{set(4, "resume.trust.my.tool", tbl("command", list("x")))},
			"my", "init.lua:4", `"my.tool" cannot be a rule name`},
		{"whole built-in without command", []Setting{set(1, "resume.trust.claude", tbl("dir", "~/code"))},
			"claude", "init.lua:1", "resume.trust.claude.dir or resume.trust.claude.flags.<flag>"},
		{"parts only", []Setting{set(11, "resume.trust.foo.dir", "~/code")},
			"foo", "init.lua:11", "Only parts of the rule are set"},
		{"parts after removal", []Setting{set(1, "resume.trust.codex", false), set(2, "resume.trust.codex.dir", "~/code")},
			"codex", "init.lua:2", "An earlier line set resume.trust.codex to false"},
		{"values as a string", []Setting{set(5, "resume.trust.a", tbl("command", list("a"), "flags", tbl("--m", tbl("1", "keep", "values", "1"))))},
			"a", "init.lua:5", `"--m": values "1" is a string`},
		{"values zero", []Setting{set(6, "resume.trust.b", tbl("command", list("b"), "flags", tbl("--m", tbl("1", "keep", "values", json.Number("0")))))},
			"b", "init.lua:6", `"none"`},
		{"value for values", []Setting{set(7, "resume.trust.c", tbl("command", list("c"), "flags", tbl("--m", tbl("1", "keep", "value", json.Number("1")))))},
			"c", "init.lua:7", `unknown member "value" (did you mean "values"?)`},
		{"flag table without action", []Setting{set(4, "resume.trust.claude", tbl("command", list("claude"), "flags", tbl("--model", tbl("values", json.Number("1")))))},
			"claude", "init.lua:4", "needs an action"},
		{"relative dir", []Setting{set(10, "resume.trust.f", tbl("command", list("f"), "dir", "code"))},
			"f", "init.lua:10", `dir: "code"`},
		{"any without detect", []Setting{set(11, "resume.trust.g", tbl("command", list("g", tbl("match", "any"))))},
			"g", "init.lua:11", "command element 2"},
		{"run without detect", []Setting{set(12, "resume.trust.h", tbl("command", list("h"), "run", list("x")))},
			"h", "init.lua:12", "run needs detect"},
		{"command not a list", []Setting{set(15, "resume.trust.k", tbl("command", "k"))},
			"k", "init.lua:15", "command: must be a list"},
		{"empty command", []Setting{set(16, "resume.trust.l", tbl("command", tbl()))},
			"l", "init.lua:16", "command: must be a list"},
		{"detect not a boolean", []Setting{set(17, "resume.trust.m", tbl("command", list("m"), "detect", "yes"))},
			"m", "init.lua:17", "detect: must be true or false"},
		{"flags a list", []Setting{set(18, "resume.trust.n", tbl("command", list("n"), "flags", list("x")))},
			"n", "init.lua:18", "flags: must be a table"},
		{"flag without dash", []Setting{set(19, "resume.trust.o", tbl("command", list("o"), "flags", tbl("m", "keep")))},
			"o", "init.lua:19", `flags: "m"`},
		{"except word is a flag", []Setting{set(20, "resume.trust.p", tbl("command", list("p"), "flags", tbl(), "except", list("-x")))},
			"p", "init.lua:20", `except: "-x" is a flag`},
		{"except without flags", []Setting{set(8, "resume.trust.pi.except", "x")},
			"pi", "init.lua:8", "except needs flags"},
		{"element of a wrong type", []Setting{set(21, "resume.trust.q", tbl("command", list("q", json.Number("5"))))},
			"q", "init.lua:21", "command element 2"},
		{"unknown matcher", []Setting{set(22, "resume.trust.r", tbl("command", list("r", tbl("match", "bogus"))))},
			"r", "init.lua:22", `no matcher "bogus"`},
		{"matcher option", []Setting{set(23, "resume.trust.s", tbl("command", list("s", tbl("match", "uuid", "prefx", "T-"))))},
			"s", "init.lua:23", `no option "prefx"`},
		{"rule not a table", []Setting{set(24, "resume.trust.t", "x")},
			"t", "init.lua:24", "must be a table or false"},
		{"env action", []Setting{set(25, "resume.trust.u", tbl("command", list("u"), "env", tbl("X", "drop")))},
			"u", "init.lua:25", `env: "X"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := Apply(tc.s)
			for _, n := range names(a) {
				if n == tc.out {
					t.Fatalf("%s is in force", n)
				}
			}
			found := false
			for _, o := range a.Omitted {
				if o.Name == tc.out {
					found = true
					if o.Reason != OmitMistake || o.Source != tc.src {
						t.Errorf("omitted %+v", o)
					}
				}
			}
			if !found {
				t.Errorf("%s not listed as omitted: %v", tc.out, omitted(a))
			}
			if !hasWarning(a, tc.src, tc.message) {
				t.Errorf("no warning at %s with %q: %v", tc.src, tc.message, warnings(a))
			}
			// The other built-ins stay.
			if len(a.Rules.List())+len(a.Omitted) < len(allBuiltins) {
				t.Errorf("rules %v omitted %v", names(a), omitted(a))
			}
		})
	}
}

// covers: RESUME-RULE-066
func TestApplyNotes(t *testing.T) {
	a := Apply([]Setting{
		set(6, "resume.trust.copilot.flags", tbl("--model", tbl("1", "keep", "values", json.Number("1")))),
		set(7, "resume.trust.y", tbl("command", list("~/bin/y"))),
		set(8, "resume.trust.z", tbl("command", list("./z"))),
		set(9, "resume.trust.ssh", tbl("command", list("ssh", tbl("match", "any")), "detect", true, "run", list("ssh", "host"))),
	})
	cp := info(t, a, "copilot")
	if len(cp.Rule.Flags) != 1 || cp.PartSource("flags") != "init.lua:6" {
		t.Errorf("copilot %+v", cp)
	}
	n := len(Builtin().List()[2].Flags)
	if !hasWarning(a, "init.lua:6", "all "+itoa(n)+" flags") || !hasWarning(a, "init.lua:6", "now knows 1 flag,") {
		t.Errorf("warnings %v", warnings(a))
	}
	if !hasWarning(a, "init.lua:7", `"~/bin/y" begins with ~`) || !hasWarning(a, "init.lua:8", `"./z" is a relative path`) {
		t.Errorf("warnings %v", warnings(a))
	}
	if !hasWarning(a, "init.lua:9", "command element 2 (<any argument>)") {
		t.Errorf("warnings %v", warnings(a))
	}
	for _, r := range []string{"y", "z", "ssh"} {
		info(t, a, r) // still in force
	}
	// The flags-table note comes after the rules' own warnings.
	if last := a.Warnings[len(a.Warnings)-1]; last.Source != "init.lua:6" {
		t.Errorf("last warning %+v", last)
	}
}

// covers: RESUME-RULE-065
func TestWriteText(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.defaults", false),
		set(2, "resume.trust.ssh", tbl("command", list(list("ssh", "/usr/bin/ssh"), tbl("match", "name")),
			"flags", tbl("-A", "keep", "-p", tbl("1", "keep", "values", json.Number("1"))), "detect", true)),
		set(3, "resume.trust.dev", tbl("command", list("npm run dev"), "run", list("npm", "run", "dev"), "dir", "~/code", "detect", true)),
		set(4, "resume.trust.amp", tbl("command", list("amp", "threads", tbl("match", "uuid", "prefix", "T-")), "flags", tbl(),
			"except", list("login"), "env", tbl("AMP_HOME", "keep"))),
		set(5, "resume.trust.ssh.dir", "~/code"),
		set(6, "resume.trust.ssh.flags.-p", "drop"),
		set(7, "resume.trust.ssh.flags.-A", false),
		set(8, "resume.trust.amp.except", false),
		set(9, "resume.trust.w", tbl("cmd", list("x"))),
		set(10, "resume.trust.pi", false),
	})
	var b bytes.Buffer
	a.WriteText(&b, false)
	want := `resume rules: 3
  amp (init.lua:4)
    command: amp threads T-<uuid>
    except: none (init.lua:8)
    flags: none may be given
    env: keeps AMP_HOME
  dev (init.lua:3)
    command: "npm run dev"
    dir: ~/code
    detect: resumes without a report, if started with no flags
    run: npm run dev
  ssh (init.lua:2)
    command: <one of ssh, /usr/bin/ssh> <name>
    dir: ~/code (init.lua:5)
    flags: 1 dropped
    detect: resumes without a report
      -p dropped, takes 1 value (init.lua:6)
      -A removed (init.lua:7)
  not in force:
    pi removed at init.lua:10
    w left out for a mistake, see the warning for init.lua:9
    claude, codex, copilot, crush, gemini, opencode and vibe off because resume.defaults is false at init.lua:1
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
	b.Reset()
	Apply(nil).WriteText(&b, true)
	if !strings.Contains(b.String(), "resume rules: 8\n  The file ended early") {
		t.Errorf("incomplete note missing:\n%s", b.String())
	}
}

// covers: RESUME-RULE-065, RESUME-RULE-067
func TestReports(t *testing.T) {
	a := Apply([]Setting{
		set(2, "resume.trust.claude.dir", "~/code"),
		set(3, "resume.trust.claude.flags.--dangerously-skip-permissions", false),
	})
	rs := a.Reports()
	if len(rs) != 8 {
		t.Fatalf("%d reports", len(rs))
	}
	b, _ := json.Marshal(rs[0])
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got["name"] != "claude" || got["built_in"] != true || got["source"] != "default" {
		t.Errorf("report %s", b)
	}
	ch, _ := json.Marshal(got["changes"])
	if string(ch) != `[{"key":"resume.trust.claude.flags.--dangerously-skip-permissions","removed":true,"source":"init.lua:3"},{"key":"resume.trust.claude.dir","source":"init.lua:2"}]` {
		t.Errorf("changes %s", ch)
	}
	rule := got["rule"].(map[string]any)
	if rule["dir"] != "~/code" || rule["env"].(map[string]any)["CLAUDE_CONFIG_DIR"] != "keep" {
		t.Errorf("rule %v", rule)
	}
	if m := rule["flags"].(map[string]any)["--model"].(map[string]any); m["1"] != "keep" || m["values"] != float64(1) {
		t.Errorf("--model %v", m)
	}
	if env, _ := json.Marshal(got["kept_env"]); string(env) != `["CLAUDE_CONFIG_DIR"]` {
		t.Errorf("kept_env %s", env)
	}
}

// covers: RESUME-RULE-060
func TestApplyBadSettingLines(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.defaults", "x"),
		set(2, "resume.trust", "x"),
		set(3, "resume.trust.", tbl()),
		set(4, "resume.other", true),
	})
	if !reflect.DeepEqual(names(a), allBuiltins) || len(a.Warnings) != 4 {
		t.Errorf("rules %v warnings %v", names(a), warnings(a))
	}
}

func TestSuggest(t *testing.T) {
	for in, want := range map[string]string{"dirs": "dir", "cmd": "command", "keeep": "keep", "comand": "command", "tool": "", "flag": "flags"} {
		cands := ruleMembers
		if in == "keeep" {
			cands = actionWords
		}
		if got := suggest(in, cands); got != want {
			t.Errorf("suggest(%q) = %q, want %q", in, got, want)
		}
	}
}

// covers: RESUME-RULE-069
func TestSettingReports(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.defaults", false),
		set(2, "resume.trust.codex.flags.-b", "keep"),
		set(3, "resume.trust.codex.env.CODEX_HOME", false),
		set(4, "resume.trust.codex.dir", "~/x"),
		set(5, "resume.trust.codex.flags.-a", false),
		set(6, "resume.trust.a", tbl("command", list("a"), "env", tbl("X", "keep"))),
		set(7, "resume.trust.a.env.Y", "keep"),
		set(8, "resume.trust.a.dir", "~/x"),
		set(9, "resume.trust.a.dir", "~/y"),
		set(10, "resume.trust.gone", tbl("command", list("g"))),
		set(11, "resume.trust.gone", false),
		set(12, "resume.trust.zz.dir", "~/z"),
		set(13, "resume.trust.zz.except", "w"),
		set(14, "resume.trust.pi", false),
		set(15, "resume.trust.b", tbl("command", list("b"))),
		set(16, "resume.trust.b.x.y", json.Number("1")),
		set(17, "resume.defaults", true),
	})
	type m = map[string]any
	ch := func(key string, line int, removed bool) Change {
		return Change{Key: key, Source: "init.lua:" + itoa(line), Removed: removed}
	}
	want := []struct {
		key, source string
		value       any
		members     []Change
	}{
		{"resume.defaults", "init.lua:17", true, nil},
		{"resume.trust.a", "init.lua:6", m{"command": list("a"), "dir": "~/y", "env": m{"X": "keep", "Y": "keep"}},
			[]Change{ch("resume.trust.a.env.Y", 7, false), ch("resume.trust.a.dir", 9, false)}},
		{"resume.trust.b", "init.lua:15", m{"command": list("b"), "x": m{"y": json.Number("1")}},
			[]Change{ch("resume.trust.b.x.y", 16, false)}},
		// A built-in shows its whole value, from "default"; what was
		// taken out comes first.
		{"resume.trust.codex", "default", m{"command": list("codex", "resume", uuidM), "dir": "~/x",
			"env": m{}, "flags": m{"-b": "keep"}},
			[]Change{ch("resume.trust.codex.env.CODEX_HOME", 3, true), ch("resume.trust.codex.flags.-a", 5, true),
				ch("resume.trust.codex.flags.-b", 2, false), ch("resume.trust.codex.dir", 4, false)}},
		// A rule made only of parts comes from its first line.
		{"resume.trust.zz", "init.lua:12", m{"dir": "~/z", "except": "w"},
			[]Change{ch("resume.trust.zz.dir", 12, false), ch("resume.trust.zz.except", 13, false)}},
	}
	if len(a.Settings) != len(want) {
		t.Fatalf("settings %+v", a.Settings)
	}
	for i, w := range want {
		g := a.Settings[i]
		var members []Change
		for _, c := range g.Members {
			members = append(members, Change{Key: c.Key, Source: c.Source, Removed: c.Removed})
		}
		gv, _ := json.Marshal(g.Value)
		wv, _ := json.Marshal(w.value)
		if g.Key != w.key || g.Source != w.source || string(gv) != string(wv) || !reflect.DeepEqual(members, w.members) {
			t.Errorf("setting %d:\n got  %s %s %s %+v\n want %s %s %s %+v", i, g.Key, g.Source, gv, members, w.key, w.source, wv, w.members)
		}
	}
	if len(a.Removed) != 1 || a.Removed[0].Key != "resume.trust.pi" {
		t.Errorf("removed %+v", a.Removed)
	}
	// The members are also the rule's changes, and env entries show in the
	// text report like flags.
	c := info(t, a, "codex")
	if len(c.Changes) != 4 || len(c.EntryChanges()) != 3 || len(c.FlagChanges()) != 2 {
		t.Errorf("codex changes %+v", c.Changes)
	}
	var b bytes.Buffer
	writeRule(&b, c)
	if !strings.Contains(b.String(), "      CODEX_HOME removed (init.lua:3)\n      -a removed (init.lua:5)\n      -b kept (init.lua:2)\n") {
		t.Errorf("text report:\n%s", b.String())
	}
}

// covers: RESUME-RULE-062, RESUME-RULE-061
func TestEnvEntriesAndFalseFlags(t *testing.T) {
	a := Apply([]Setting{
		set(1, "resume.defaults", false),
		set(2, "resume.trust.a", tbl("command", list("a"), "env", tbl("X", "keep"))),
		set(3, "resume.trust.a.env.X", false),
		set(4, "resume.trust.a.env.Y", "keep"),
		set(5, "resume.trust.f", tbl("command", list("f"), "flags", false)),
		set(6, "resume.trust.l", tbl("command", list("l"), "env", list("HOME_DIR"))),
	})
	if r := info(t, a, "a").Rule; !reflect.DeepEqual(r.Env, []string{"Y"}) {
		t.Errorf("env %v", r.Env)
	}
	// flags must be a table; false is a mistake, unlike for dir and except.
	if got := omitted(a); !slices.Contains(got, "f mistake init.lua:5") {
		t.Errorf("omitted %v", got)
	}
	// env as a list of names is a mistake too, as in the reference.
	if got := omitted(a); !slices.Contains(got, "l mistake init.lua:6") {
		t.Errorf("omitted %v", got)
	}
}

// covers: CFG-SET-002
func TestBlocked(t *testing.T) {
	prior := []Setting{
		set(1, "resume.trust.a", tbl("command", list("a"), "dir", "~/x", "detect", true, "flags", false,
			"env", tbl("X", "keep"))),
		set(2, "resume.trust.codex", false),
		set(3, "resume.trust.claude.flags", "x"),
	}
	for _, tc := range []struct{ key, at, what string }{
		{"resume.trust.a.dir.y", "resume.trust.a.dir", "a string"},
		{"resume.trust.a.command.x", "resume.trust.a.command", "a list"},
		{"resume.trust.a.detect.x", "resume.trust.a.detect", "a boolean"},
		{"resume.trust.a.flags.-x", "resume.trust.a.flags", "a boolean"},
		{"resume.trust.claude.flags.-x", "resume.trust.claude.flags", "a string"},
		{"resume.trust.a.env.Y", "", ""},
		{"resume.trust.a.new.y.z", "", ""},
		{"resume.trust.a.dir", "", ""},
		{"resume.trust.codex.dir.x", "", ""}, // removed: a new rule starts
		{"resume.trust.nope.dir.x", "", ""},
		{"resume.defaults", "", ""},
	} {
		at, what := Blocked(prior, tc.key)
		if at != tc.at || what != tc.what {
			t.Errorf("%s: blocked at %q (%q), want %q (%q)", tc.key, at, what, tc.at, tc.what)
		}
	}
}
