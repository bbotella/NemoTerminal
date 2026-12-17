// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"path/filepath"
	"slices"
	"strings"
)

// Input is what the engine knows about one program.
type Input struct {
	// Reported is the argv the program reported (OSC 7577); empty for
	// detection. For Recheck it is the saved command.
	Reported []string
	// Launch is the process's command line as read from the OS, or nil if
	// it could not be read.
	Launch []string
	// ProgramPath is the absolute path of the process's executable, or "".
	ProgramPath string
	// Cwd is the record's directory (reported cwd, or the process's cwd).
	Cwd string
	// Home is what "~" expands to: the server user's home.
	Home string
	// Wrapped is true when the process's parent is neither a shell nor the
	// program itself (a sandbox, sudo); the caller computes it.
	Wrapped bool
	// Resolve, if set, follows symbolic links in an absolute path. It is
	// used to compare a reported or rule path with the running program.
	// Without it paths are compared as cleaned text. (nemo addition.)
	Resolve func(path string) string
}

// Decision is the engine's verdict.
type Decision struct {
	Trusted bool
	// Rule names the rule that judged the program; for an untrusted
	// decision it is the rule whose command fitted before a later check
	// failed, or "" when none did.
	Rule string
	// Command is the argv a restart would run. For an untrusted decision it
	// is a best effort that holds at least the program.
	Command []string
	// ReportedCommand is the reported argv, set only when it differs from
	// Command.
	ReportedCommand []string
	// UntrustedReason is one of the Reason constants when !Trusted.
	UntrustedReason string
}

// launchers are interpreters that run a program given as a script path,
// which is how npm-installed commands start, e.g. "node /usr/local/bin/claude".
var launchers = map[string]bool{"node": true, "nodejs": true, "bun": true}

// view is one way of reading the process: directly, or as the script that
// a launcher runs.
type view struct {
	names map[string]bool // words the process is known by
	files []string        // absolute files the process is
	args  []string        // the launch arguments that follow the program
}

func (in Input) resolve(p string) string {
	p = filepath.Clean(p)
	if in.Resolve != nil {
		if r := in.Resolve(p); r != "" {
			return filepath.Clean(r)
		}
	}
	return p
}

// views returns the ways of reading the process, direct first, and whether
// anything at all is known about it.
func (in Input) views() ([]view, bool) {
	known := in.ProgramPath != "" || len(in.Launch) > 0
	direct := view{names: map[string]bool{}}
	if in.ProgramPath != "" {
		direct.names[filepath.Base(in.ProgramPath)] = true
		if filepath.IsAbs(in.ProgramPath) {
			direct.files = append(direct.files, in.ProgramPath)
		}
	}
	launcher := in.ProgramPath != "" && launchers[filepath.Base(in.ProgramPath)]
	if len(in.Launch) > 0 {
		a0 := in.Launch[0]
		if a0 != "" {
			direct.names[a0] = true
			direct.names[filepath.Base(a0)] = true
			// argv[0] is chosen by whoever started the process, so it
			// stands for the file only when the executable is unknown.
			if filepath.IsAbs(a0) && in.ProgramPath == "" {
				direct.files = append(direct.files, a0)
			}
		}
		direct.args = in.Launch[1:]
		launcher = launcher || launchers[filepath.Base(a0)]
	}
	out := []view{direct}
	if launcher && len(in.Launch) > 1 {
		for j := 1; j < len(in.Launch); j++ {
			s := in.Launch[j]
			if strings.HasPrefix(s, "-") {
				continue // an interpreter option
			}
			if s != "" {
				v := view{names: map[string]bool{filepath.Base(s): true}, args: in.Launch[j+1:]}
				if filepath.IsAbs(s) {
					v.files = []string{s}
				}
				out = append(out, v)
			}
			break
		}
	}
	return out, known
}

// identify finds the view in which the process is the program word (a bare
// name or an absolute path). It returns the view, or a reason.
func (in Input) identify(word string) (view, string) {
	vs, known := in.views()
	if !known {
		return view{}, ReasonLaunchUnreadable
	}
	for _, v := range vs {
		if filepath.IsAbs(word) {
			w := in.resolve(word)
			for _, f := range v.files {
				if in.resolve(f) == w {
					return v, ""
				}
			}
			continue
		}
		if v.names[word] {
			return v, ""
		}
	}
	return view{}, ReasonProgramDiffers
}

// isBare reports whether w is a bare command name (no '/').
func isBare(w string) bool { return w != "" && !strings.Contains(w, "/") }

// candidate is a rule that names the reported program, with the program
// word a restart would start.
type candidate struct {
	rule *Rule
	word string // the program word the identity check uses
}

// reportCandidates returns the non-detect rules that name prog, the ones
// naming its exact path first (RESUME-RULE-006).
func (r *Rules) reportCandidates(prog string) []candidate {
	var exact, byName []candidate
	switch {
	case filepath.IsAbs(prog):
		base := filepath.Base(prog)
		for i := range r.list {
			ru := &r.list[i]
			if ru.Detect || len(ru.Command) == 0 {
				continue
			}
			for _, w := range ru.Command[0].Words {
				if w == prog {
					exact = append(exact, candidate{ru, prog})
					break
				}
			}
		}
		for i := range r.list {
			ru := &r.list[i]
			if ru.Detect || len(ru.Command) == 0 {
				continue
			}
			if slices.Contains(ru.Command[0].Words, base) {
				byName = append(byName, candidate{ru, prog})
			}
		}
	case isBare(prog):
		for i := range r.list {
			ru := &r.list[i]
			if ru.Detect || len(ru.Command) == 0 {
				continue
			}
			for _, w := range ru.Command[0].Words {
				if w == prog {
					byName = append(byName, candidate{ru, prog})
					break
				}
				if filepath.IsAbs(w) && filepath.Base(w) == prog {
					// A rule that names the full path also trusts a bare
					// report of the same file; the restart uses the path.
					byName = append(byName, candidate{ru, w})
					break
				}
			}
		}
	}
	return append(exact, byName...)
}

// matchTail reports whether args starts with the rule's command elements
// after the program.
func matchTail(ru *Rule, args []string, env matchEnv) bool {
	tail := ru.Command[1:]
	if len(args) < len(tail) {
		return false
	}
	for i, m := range tail {
		if !m.match(args[i], env) {
			return false
		}
	}
	return true
}

// dirAllowed implements RESUME-RULE-005.
func dirAllowed(ru *Rule, cwd, home string) bool {
	if len(ru.Dir) == 0 {
		return true
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return false
	}
	c := filepath.Clean(cwd)
	for _, d := range ru.Dir {
		e := expandHome(d, home)
		if e == "" || !filepath.IsAbs(e) {
			continue
		}
		if within(c, filepath.Clean(e)) {
			return true
		}
	}
	return false
}

func untrusted(rule, reason string, cmd []string) Decision {
	return Decision{Rule: rule, UntrustedReason: reason, Command: cmd}
}

func (r *Rules) incomplete() bool { return r == nil || !r.loaded }

// Evaluate judges a report (RESUME-RULE-001).
func (r *Rules) Evaluate(in Input) Decision {
	reported := slices.Clone(in.Reported)
	if r.incomplete() {
		return untrusted("", ReasonConfigIncomplete, reported)
	}
	if len(reported) == 0 {
		return untrusted("", ReasonNoRule, nil)
	}
	env := matchEnv{home: in.Home, cwd: in.Cwd}
	var c *candidate
	for _, cand := range r.reportCandidates(reported[0]) {
		if matchTail(cand.rule, reported[1:], env) {
			c = &cand
			break
		}
	}
	if c == nil {
		return untrusted("", ReasonNoRule, reported)
	}
	ru := c.rule
	v, reason := in.identify(c.word)
	if reason != "" {
		return untrusted(ru.Name, reason, reported)
	}
	if in.Wrapped {
		return untrusted(ru.Name, ReasonWrapped, reported)
	}
	if !dirAllowed(ru, in.Cwd, in.Home) {
		return untrusted(ru.Name, ReasonDirNotAllowed, reported)
	}
	n := len(ru.Command)
	cmd := slices.Clone(reported[:n])
	cmd[0] = c.word
	if ru.Flags == nil {
		// RESUME-RULE-010: nothing may follow the command, and the launch
		// line is never read.
		if len(reported) > n {
			return untrusted(ru.Name, ReasonFlagsDiffer, reported)
		}
		return decided(ru.Name, cmd, reported)
	}
	if in.Launch == nil {
		return untrusted(ru.Name, ReasonLaunchUnreadable, reported)
	}
	args := v.args
	if matchTail(ru, args, env) {
		args = args[n-1:] // RESUME-RULE-013
	}
	kept, reason := parseLaunch(ru, args)
	if reason != "" {
		return untrusted(ru.Name, reason, reported)
	}
	return decided(ru.Name, append(cmd, kept...), reported)
}

func decided(rule string, cmd, reported []string) Decision {
	d := Decision{Trusted: true, Rule: rule, Command: cmd}
	if !slices.Equal(cmd, reported) {
		d.ReportedCommand = reported
	}
	return d
}

// flagToken splits a flag argument into its name and an attached value.
// Only long flags ("--x=v") take attached values.
func flagToken(tok string) (name, val string, attached bool) {
	if strings.HasPrefix(tok, "--") {
		if i := strings.IndexByte(tok, '='); i > 2 {
			return tok[:i], tok[i+1:], true
		}
	}
	return tok, "", false
}

// isFlag reports whether an argument is a flag: it starts with '-' and is
// neither "-" nor "--".
func isFlag(a string) bool { return len(a) > 1 && a[0] == '-' && a != "--" }

// takeFlag reads the flag at args[i] (RESUME-RULE-011). It returns the
// tokens it spans, the flag, and a reason when it does not fit.
func takeFlag(ru *Rule, args []string, i int) (int, Flag, string) {
	name, _, attached := flagToken(args[i])
	f, ok := ru.Flags[name]
	if !ok || f.Action == Refuse {
		return 0, f, ReasonFlagNotListed
	}
	switch f.Values {
	case ValuesNone:
		if attached {
			return 0, f, ReasonFlagValue
		}
		return 1, f, ""
	case ValuesOne:
		if attached {
			return 1, f, ""
		}
		if i+1 >= len(args) {
			return 0, f, ReasonFlagValue
		}
		return 2, f, ""
	case ValuesOptional:
		if !attached && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			return 2, f, ""
		}
		return 1, f, ""
	case ValuesMany:
		k := 1
		for i+k < len(args) && !strings.HasPrefix(args[i+k], "-") {
			k++
		}
		if k == 1 && !attached {
			return 0, f, ReasonFlagValue
		}
		return k, f, ""
	}
	return 0, f, ReasonFlagValue
}

// parseLaunch reads the flags of a launch line for a rule with flags
// (RESUME-RULE-012). It returns the kept tokens in typed order.
func parseLaunch(ru *Rule, args []string) ([]string, string) {
	var kept []string
	sawPlain := false
	for i := 0; i < len(args); {
		a := args[i]
		if a == "--" {
			break // nothing after "--" comes back
		}
		if !isFlag(a) {
			if !sawPlain && slices.Contains(ru.Except, a) {
				return nil, ReasonWordExcepted
			}
			sawPlain = true // a prompt or subcommand word: never comes back
			i++
			continue
		}
		k, f, reason := takeFlag(ru, args, i)
		if reason != "" {
			return nil, reason
		}
		if f.Action == Keep {
			kept = append(kept, args[i:i+k]...)
		}
		i += k
	}
	return kept, ""
}

// Recheck judges a saved command against the rules in force now
// (RESUME-RULE-015). in.Reported is the saved command; the launch line,
// the process and Wrapped are not consulted. (nemo addition.)
func (r *Rules) Recheck(in Input) Decision {
	saved := slices.Clone(in.Reported)
	if r.incomplete() {
		return untrusted("", ReasonConfigIncomplete, saved)
	}
	if len(saved) == 0 {
		return untrusted("", ReasonNoRule, nil)
	}
	env := matchEnv{home: in.Home, cwd: in.Cwd}
	var c *candidate
	for _, cand := range r.reportCandidates(saved[0]) {
		if matchTail(cand.rule, saved[1:], env) {
			c = &cand
			break
		}
	}
	if c == nil {
		return untrusted("", ReasonNoRule, saved)
	}
	ru := c.rule
	if !dirAllowed(ru, in.Cwd, in.Home) {
		return untrusted(ru.Name, ReasonDirNotAllowed, saved)
	}
	n := len(ru.Command)
	rest := saved[n:]
	if ru.Flags == nil {
		if len(rest) > 0 {
			return untrusted(ru.Name, ReasonFlagsDiffer, saved)
		}
	} else {
		for i := 0; i < len(rest); {
			if !isFlag(rest[i]) {
				return untrusted(ru.Name, ReasonFlagsDiffer, saved)
			}
			k, f, reason := takeFlag(ru, rest, i)
			if reason != "" {
				return untrusted(ru.Name, reason, saved)
			}
			if f.Action != Keep {
				return untrusted(ru.Name, ReasonFlagsDiffer, saved)
			}
			i += k
		}
	}
	cmd := slices.Clone(saved)
	cmd[0] = c.word
	return decided(ru.Name, cmd, saved)
}

// Detect judges a foreground process that reported nothing
// (RESUME-RULE-050). The bool is false when no detect rule names the
// program, in which case there is no record at all.
func (r *Rules) Detect(in Input) (Decision, bool) {
	if r.incomplete() {
		return Decision{}, false
	}
	vs, _ := in.views()
	var first *Decision
	for i := range r.list {
		ru := &r.list[i]
		if !ru.Detect || len(ru.Command) == 0 {
			continue
		}
		word, v, ok := detectWord(in, ru, vs)
		if !ok {
			continue
		}
		d := detectOne(in, ru, word, v)
		if d.Trusted {
			return d, true
		}
		if first == nil {
			first = &d
		}
	}
	if first == nil {
		return Decision{}, false
	}
	return *first, true
}

// detectWord finds the program word of ru that names the process.
func detectWord(in Input, ru *Rule, vs []view) (string, view, bool) {
	for _, v := range vs {
		for _, w := range ru.Command[0].Words {
			if filepath.IsAbs(w) {
				rw := in.resolve(w)
				for _, f := range v.files {
					if in.resolve(f) == rw {
						return w, v, true
					}
				}
				continue
			}
			if v.names[w] {
				return w, v, true
			}
		}
	}
	return "", view{}, false
}

// detectOne judges one detect rule that names the process.
func detectOne(in Input, ru *Rule, word string, v view) Decision {
	bare := []string{word}
	if in.Launch == nil {
		return untrusted(ru.Name, ReasonLaunchUnreadable, bare)
	}
	if in.Wrapped {
		return untrusted(ru.Name, ReasonWrapped, bare)
	}
	if !dirAllowed(ru, in.Cwd, in.Home) {
		return untrusted(ru.Name, ReasonDirNotAllowed, bare)
	}
	args := v.args
	for len(args) > 0 && args[len(args)-1] == "" {
		args = args[:len(args)-1] // RESUME-RULE-053
	}
	env := matchEnv{home: in.Home, cwd: in.Cwd, detect: true}
	tail := ru.Command[1:]
	out := []string{word}
	k := 0
	afterDashes := false
	for i := 0; i < len(args); {
		a := args[i]
		if !afterDashes && a == "--" {
			afterDashes = true
			out = append(out, a)
			i++
			continue
		}
		if afterDashes || !isFlag(a) {
			if k == 0 && !afterDashes && slices.Contains(ru.Except, a) {
				return untrusted(ru.Name, ReasonWordExcepted, bare)
			}
			if k >= len(tail) {
				return untrusted(ru.Name, ReasonExtraArgument, bare)
			}
			if !tail[k].match(a, env) {
				return untrusted(ru.Name, ReasonNoRule, bare)
			}
			k++
			out = append(out, a)
			i++
			continue
		}
		if ru.Flags == nil {
			return untrusted(ru.Name, ReasonFlagNotListed, bare)
		}
		n, f, reason := takeFlag(ru, args, i)
		if reason != "" {
			return untrusted(ru.Name, reason, bare)
		}
		if f.Action == Keep {
			out = append(out, args[i:i+n]...)
		}
		i += n
	}
	if k < len(tail) {
		return untrusted(ru.Name, ReasonNoRule, bare)
	}
	if len(ru.Run) > 0 {
		out = slices.Clone(ru.Run)
	}
	return Decision{Trusted: true, Rule: ru.Name, Command: out}
}
