// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Action says what happens to a flag found on the launch line.
type Action int

const (
	// Keep: the flag (and its values) comes back in the restart command.
	Keep Action = iota
	// Drop: the restart command omits the flag.
	Drop
	// Refuse: a launch line with this flag is not trusted.
	Refuse
)

func (a Action) String() string {
	switch a {
	case Keep:
		return "keep"
	case Drop:
		return "drop"
	case Refuse:
		return "refuse"
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

// Values is how many arguments a flag takes (RESUME-RULE-011).
type Values int

const (
	// ValuesNone: the flag takes no value.
	ValuesNone Values = iota
	// ValuesOne: the next argument, whatever it looks like.
	ValuesOne
	// ValuesOptional: takes the following argument only when it does not
	// begin with '-'.
	ValuesOptional
	// ValuesMany: every following argument up to one that starts with '-'
	// (at least one).
	ValuesMany
)

func (v Values) String() string {
	switch v {
	case ValuesNone:
		return "none"
	case ValuesOne:
		return "1"
	case ValuesOptional:
		return "optional"
	case ValuesMany:
		return "many"
	}
	return fmt.Sprintf("Values(%d)", int(v))
}

// Flag is the disposition of one flag.
type Flag struct {
	Action Action
	Values Values
}

// Rule is one trust rule (RESUME-RULE-002).
type Rule struct {
	// Name identifies the rule; it may not contain '.'.
	Name string
	// Command is the leading part of the command that resumes the program
	// (reporting path) or the whole command line pattern (detect path).
	// Element 0 names the program:
	// an Exact or OneOf matcher whose words are bare names or absolute paths.
	Command []Matcher
	// Flags lists the flags the rule knows. nil means the rule has no flags
	// table: a report must end with Command, and a detected command line may
	// have no flags. A non-nil empty map is a flags table listing nothing.
	Flags map[string]Flag
	// Dir limits the rule to these directory subtrees (absolute or "~").
	// Empty means anywhere.
	Dir []string
	// Except lists words that, as the first plain argument of the launch
	// line, make the rule refuse. Needs Flags.
	Except []string
	// Detect makes this a detect rule: it judges foreground processes that
	// reported nothing, and never a report.
	Detect bool
	// Run, for a detect rule, is the literal command a restart runs instead
	// of the detected command line.
	Run []string
	// Env names environment variables a restart keeps from the program's
	// launch environment (descriptive; the engine does not use it).
	Env []string
}

// Rules is an ordered set of rules, plus whether the configuration that
// produced them loaded in full. The zero value and a nil *Rules hold no
// rules and trust nothing, with reason config_incomplete.
type Rules struct {
	list   []Rule
	loaded bool
}

// New returns a rule set holding rs in order. It does not validate them:
// callers that read rules from configuration should call Validate on each
// and leave out the ones that fail.
func New(rs ...Rule) *Rules {
	out := &Rules{loaded: true, list: make([]Rule, len(rs))}
	for i, r := range rs {
		out.list[i] = r.clone()
	}
	return out
}

// Incomplete returns a rule set for a configuration that never loaded in
// full: every decision is untrusted with reason config_incomplete
// (RESUME-RULE-031).
func Incomplete() *Rules { return &Rules{} }

// Ready reports whether the rules come from a configuration that loaded
// (false for Incomplete).
func (r *Rules) Ready() bool { return !r.incomplete() }

// List returns a copy of the rules, in order.
func (r *Rules) List() []Rule {
	if r == nil {
		return nil
	}
	out := make([]Rule, len(r.list))
	for i, x := range r.list {
		out[i] = x.clone()
	}
	return out
}

// Get returns the rule named name.
func (r *Rules) Get(name string) (Rule, bool) {
	if r == nil {
		return Rule{}, false
	}
	for _, x := range r.list {
		if x.Name == name {
			return x.clone(), true
		}
	}
	return Rule{}, false
}

// Complete reports whether the configuration loaded in full.
func (r *Rules) Complete() bool { return r != nil && r.loaded }

func (r Rule) clone() Rule {
	c := r
	c.Command = make([]Matcher, len(r.Command))
	for i, m := range r.Command {
		m.Words = append([]string(nil), m.Words...)
		c.Command[i] = m
	}
	if r.Flags != nil {
		c.Flags = make(map[string]Flag, len(r.Flags))
		for k, v := range r.Flags {
			c.Flags[k] = v
		}
	}
	c.Dir = append([]string(nil), r.Dir...)
	c.Except = append([]string(nil), r.Except...)
	c.Run = append([]string(nil), r.Run...)
	c.Env = append([]string(nil), r.Env...)
	return c
}

// ProgramWords returns the words of the program element.
func (r Rule) ProgramWords() []string {
	if len(r.Command) == 0 {
		return nil
	}
	return append([]string(nil), r.Command[0].Words...)
}

// FlagCounts returns how many flags the rule keeps and drops (refused
// flags count in neither).
func (r Rule) FlagCounts() (kept, dropped int) {
	for _, f := range r.Flags {
		switch f.Action {
		case Keep:
			kept++
		case Drop:
			dropped++
		}
	}
	return kept, dropped
}

// CommandString describes the rule's command with placeholders, such as
// "claude --resume <uuid>".
func (r Rule) CommandString() string {
	parts := make([]string, len(r.Command))
	for i, m := range r.Command {
		parts[i] = m.String()
	}
	return strings.Join(parts, " ")
}

// FlagNames returns the flag names of the rule, sorted.
func (r Rule) FlagNames() []string {
	names := make([]string, 0, len(r.Flags))
	for n := range r.Flags {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Validate reports the first mistake that makes the rule unusable
// (RESUME-RULE-020). A rule that fails validation must be left out.
func (r Rule) Validate() error {
	if r.Name == "" {
		return errors.New("rule name is empty")
	}
	if strings.Contains(r.Name, ".") {
		return fmt.Errorf("rule name %q contains '.'", r.Name)
	}
	if len(r.Command) == 0 {
		return errors.New("command: must be a list with at least one element")
	}
	p := r.Command[0]
	if p.Kind != KindExact && p.Kind != KindOneOf {
		return errors.New("command element 1: must be a program name, a full path or a list of names")
	}
	if len(p.Words) == 0 || p.Kind == KindExact && len(p.Words) != 1 {
		return errors.New("command element 1: no program")
	}
	for _, w := range p.Words {
		if w == "" {
			return errors.New("command element 1: empty program name")
		}
	}
	for i, m := range r.Command[1:] {
		n := i + 2
		switch m.Kind {
		case KindExact:
			if len(m.Words) != 1 {
				return fmt.Errorf("command element %d: an exact element holds one word", n)
			}
		case KindOneOf:
			if len(m.Words) == 0 {
				return fmt.Errorf("command element %d: empty list of words", n)
			}
		case KindUUID, KindID, KindName:
		case KindUnder:
			d := m.Dir
			if !(d == "~" || strings.HasPrefix(d, "~/") || filepath.IsAbs(d)) {
				return fmt.Errorf("command element %d: under: %q is not absolute and does not begin with ~", n, d)
			}
		case KindAny:
			if !r.Detect {
				return fmt.Errorf("command element %d: any needs detect, because a reporting program could put anything there", n)
			}
		default:
			return fmt.Errorf("command element %d: unknown matcher kind %d", n, int(m.Kind))
		}
	}
	for name, f := range r.Flags {
		if !strings.HasPrefix(name, "-") || name == "-" || name == "--" {
			return fmt.Errorf("flags: %q: a flag must start with \"-\"", name)
		}
		if strings.ContainsAny(name, "= \t") {
			return fmt.Errorf("flags: %q: a flag name can't contain \"=\" or spaces", name)
		}
		if f.Action < Keep || f.Action > Refuse {
			return fmt.Errorf("flags: %q: unknown action %d", name, int(f.Action))
		}
		if f.Values < ValuesNone || f.Values > ValuesMany {
			return fmt.Errorf("flags: %q: unknown values %d", name, int(f.Values))
		}
	}
	for _, d := range r.Dir {
		if !(d == "~" || strings.HasPrefix(d, "~/") || filepath.IsAbs(d)) {
			return fmt.Errorf("dir: %q is not absolute and does not begin with ~", d)
		}
	}
	if len(r.Except) > 0 && r.Flags == nil {
		return errors.New("except needs flags, to know which arguments are flag values")
	}
	for _, w := range r.Except {
		if w == "" || strings.HasPrefix(w, "-") || strings.ContainsAny(w, " \t") {
			return fmt.Errorf("except: %q is not a plain word", w)
		}
	}
	if len(r.Run) > 0 && !r.Detect {
		return errors.New("run needs detect")
	}
	if r.Run != nil && len(r.Run) == 0 {
		return errors.New("run: empty command")
	}
	if len(r.Run) > 0 && r.Run[0] == "" {
		return errors.New("run: empty program")
	}
	return nil
}
