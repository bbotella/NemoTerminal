// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"fmt"
	"io"
	"strings"
)

// The rule report of `config check` (RESUME-RULE-065).

// WriteText writes the "resume rules:" section of `config check`.
// incomplete adds a note that the file stopped before its end.
func (a *Applied) WriteText(w io.Writer, incomplete bool) {
	fmt.Fprintf(w, "resume rules: %d\n", len(a.Info))
	if incomplete {
		fmt.Fprintln(w, "  The file ended early with an error. Until it loads in full, none of these rules is applied.")
	}
	for _, ri := range a.Info {
		writeRule(w, ri)
	}
	if len(a.Omitted) == 0 {
		return
	}
	fmt.Fprintln(w, "  not in force:")
	var off []string
	for _, o := range a.Omitted {
		switch o.Reason {
		case OmitRemoved:
			fmt.Fprintf(w, "    %s removed at %s\n", o.Name, o.Source)
		case OmitMistake:
			fmt.Fprintf(w, "    %s left out for a mistake, see the warning for %s\n", o.Name, o.Source)
		case OmitDefaultsOff:
			off = append(off, o.Name)
		}
	}
	if len(off) > 0 {
		fmt.Fprintf(w, "    %s off because resume.defaults is false at %s\n", andList(off), a.DefaultsSource)
	}
}

// andList joins words as "a, b and c".
func andList(ws []string) string {
	if len(ws) == 1 {
		return ws[0]
	}
	return strings.Join(ws[:len(ws)-1], ", ") + " and " + ws[len(ws)-1]
}

func at(src string) string {
	if src == "" {
		return ""
	}
	return " (" + src + ")"
}

func writeRule(w io.Writer, ri RuleInfo) {
	r := ri.Rule
	origin := "built in"
	if !ri.BuiltIn {
		origin = ri.Source
	}
	fmt.Fprintf(w, "  %s (%s)\n", r.Name, origin)
	fmt.Fprintf(w, "    command: %s%s\n", r.CommandString(), at(ri.PartSource("command")))
	if src := ri.PartSource("dir"); len(r.Dir) > 0 {
		fmt.Fprintf(w, "    dir: %s%s\n", strings.Join(r.Dir, ", "), at(src))
	} else if src != "" {
		fmt.Fprintf(w, "    dir: any directory%s\n", at(src))
	}
	if src := ri.PartSource("except"); len(r.Except) > 0 {
		fmt.Fprintf(w, "    except: %s%s\n", strings.Join(r.Except, ", "), at(src))
	} else if src != "" {
		fmt.Fprintf(w, "    except: none%s\n", at(src))
	}
	kept, dropped := r.FlagCounts()
	if src := ri.PartSource("flags"); r.Flags != nil {
		fmt.Fprintf(w, "    flags: %s%s\n", flagSummary(kept, dropped), at(src))
	} else if src != "" {
		fmt.Fprintf(w, "    flags: no table, only the command itself%s\n", at(src))
	}
	if src := ri.PartSource("env"); len(r.Env) > 0 {
		fmt.Fprintf(w, "    env: keeps %s%s\n", strings.Join(r.Env, ", "), at(src))
	}
	if r.Detect {
		cond := ""
		if kept+dropped == 0 {
			cond = ", if started with no flags"
		}
		fmt.Fprintf(w, "    detect: resumes without a report%s%s\n", cond, at(ri.PartSource("detect")))
	}
	if len(r.Run) > 0 {
		q := make([]string, len(r.Run))
		for i, x := range r.Run {
			q[i] = quoteWord(x)
		}
		fmt.Fprintf(w, "    run: %s%s\n", strings.Join(q, " "), at(ri.PartSource("run")))
	}
	for _, c := range ri.FlagChanges() {
		fmt.Fprintf(w, "      %s %s%s\n", c.Flag, describeFlagChange(c), at(c.Source))
	}
}

func flagSummary(kept, dropped int) string {
	switch {
	case kept > 0 && dropped > 0:
		return fmt.Sprintf("%d kept, %d dropped", kept, dropped)
	case kept > 0:
		return fmt.Sprintf("%d kept", kept)
	case dropped > 0:
		return fmt.Sprintf("%d dropped", dropped)
	}
	return "none may be given"
}

func describeFlagChange(c Change) string {
	if c.Removed {
		return "removed"
	}
	var s string
	switch c.Disposition.Action {
	case Keep:
		s = "kept"
	case Drop:
		s = "dropped"
	default:
		return "refused"
	}
	switch c.Disposition.Values {
	case ValuesOne:
		s += ", takes 1 value"
	case ValuesOptional:
		s += ", takes an optional value"
	case ValuesMany:
		s += ", takes any number of values"
	}
	return s
}

// RuleReport is one rule in force in `config check --json`.
type RuleReport struct {
	Name    string         `json:"name"`
	BuiltIn bool           `json:"built_in,omitempty"`
	Source  string         `json:"source"`
	Rule    map[string]any `json:"rule"`
	KeptEnv []string       `json:"kept_env,omitempty"`
	Changes []Change       `json:"changes,omitempty"`
}

// Reports returns the rules in force for `config check --json`; a built-in
// rule has the source "default".
func (a *Applied) Reports() []RuleReport {
	out := []RuleReport{}
	for _, ri := range a.Info {
		rr := RuleReport{Name: ri.Rule.Name, BuiltIn: ri.BuiltIn, Source: ri.Source, Rule: ri.Rule.Doc(),
			KeptEnv: ri.Rule.Env}
		if ri.BuiltIn {
			rr.Source = "default"
		}
		rr.Changes = append(ri.FlagChanges(), nonFlagChanges(ri.Changes)...)
		out = append(out, rr)
	}
	return out
}

func nonFlagChanges(cs []Change) []Change {
	var out []Change
	for _, c := range cs {
		if c.Flag == "" {
			out = append(out, c)
		}
	}
	return out
}
