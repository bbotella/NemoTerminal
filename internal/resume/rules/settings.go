// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Settings from init.lua (RESUME-RULE-060..069). The file changes the
// built-in rules with rex.set calls under resume.: resume.defaults turns
// the built-ins off, resume.trust.NAME sets or removes a whole rule, and
// resume.trust.NAME.MEMBER changes one part of a rule. Apply replays the
// calls in order and then reads each resulting rule, leaving out the ones
// with a mistake.

// Setting is one rex.set call under "resume.", in file order.
type Setting struct {
	Key    string
	Value  any // as converted from Lua: bool, string, json.Number, []any, map[string]any
	Source string
}

// Warning is a problem in the settings, reported at the line that caused it.
type Warning struct {
	Source  string
	Message string
}

// Reasons a rule is not in force (RESUME-RULE-064).
const (
	OmitRemoved     = "removed"      // the file set it to false
	OmitDefaultsOff = "defaults_off" // a built-in, and resume.defaults is false
	OmitMistake     = "mistake"      // the rule has a mistake
)

// Omitted is a rule that is not in force.
type Omitted struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Source string `json:"source"`
}

// Removal is a resume.trust.NAME = false setting still in effect at the end.
type Removal struct {
	Key    string `json:"key"`
	Source string `json:"source"`
}

// Change is one setting that changed part of a rule (RESUME-RULE-065).
type Change struct {
	Key    string `json:"key"`
	Source string `json:"source"`
	// Removed is set for a flag or variable the change took out of the
	// rule.
	Removed bool `json:"removed,omitempty"`
	// Member is the part changed: command, flags, dir, except, detect, run
	// or env. Flag names the flag for a change of one flag, Var the
	// variable for a change of one env entry, and Path the rest of a key
	// that reaches below any other member.
	Member string `json:"-"`
	Flag   string `json:"-"`
	Var    string `json:"-"`
	Path   string `json:"-"`
	// Disposition is the flag's new disposition (for a flag that was not
	// removed).
	Disposition Flag `json:"-"`
}

// RuleInfo describes a rule in force: where it came from and what the file
// changed in it.
type RuleInfo struct {
	Rule Rule
	// BuiltIn is set for a rule nemo ships, possibly changed in part.
	BuiltIn bool
	// Source is where the file set the whole rule ("" for a built-in).
	Source string
	// Changes are the settings that changed parts of the rule, the latest
	// for each part, in file order except that a built-in rule lists the
	// entries taken out first.
	Changes []Change
}

// PartSource returns where the file last set member as a whole ("" when
// it did not).
func (ri RuleInfo) PartSource(member string) string {
	src := ""
	for _, c := range ri.Changes {
		if c.Member == member && c.whole() {
			src = c.Source
		}
	}
	return src
}

// whole reports whether the change set a member as a whole.
func (c Change) whole() bool { return c.Flag == "" && c.Var == "" && c.Path == "" }

// FlagChanges returns the changes of single flags in file order; for a
// built-in rule, the flags taken out come first.
func (ri RuleInfo) FlagChanges() []Change {
	return ri.entryChanges(func(c Change) bool { return c.Flag != "" })
}

// EntryChanges returns the changes of single flags and env variables in
// the same order as FlagChanges.
func (ri RuleInfo) EntryChanges() []Change {
	return ri.entryChanges(func(c Change) bool { return c.Flag != "" || c.Var != "" })
}

func (ri RuleInfo) entryChanges(keep func(Change) bool) []Change {
	var removed, other []Change
	for _, c := range ri.Changes {
		if !keep(c) {
			continue
		}
		if c.Removed && ri.BuiltIn {
			removed = append(removed, c)
		} else {
			other = append(other, c)
		}
	}
	return append(removed, other...)
}

// Applied is the outcome of Apply.
type Applied struct {
	// Rules holds the rules in force, in name order.
	Rules *Rules
	// Info describes the rules in force, in the same order.
	Info []RuleInfo
	// Omitted lists the rules not in force, in name order.
	Omitted []Omitted
	// Removed lists the rules the file set to false.
	Removed []Removal
	// Defaults is false when the file turned the built-in rules off, at
	// DefaultsSource.
	Defaults       bool
	DefaultsSource string
	// Warnings are the problems found, defaults warnings first, then each
	// rule's in name order, then the notes on replaced flag tables.
	Warnings []Warning
	// Settings are the settings that result from the file, in key order
	// (RESUME-RULE-069).
	Settings []SettingReport
}

// SettingReport is one resulting setting in `config check --json`: the
// value after every change the file made, where the whole value came from
// ("default" for a built-in rule) and the lines that changed a part of it.
type SettingReport struct {
	Key     string   `json:"key"`
	Value   any      `json:"value"`
	Source  string   `json:"source"`
	Members []Change `json:"members,omitempty"`
}

// The members a rule may have.
var ruleMembers = []string{"command", "flags", "dir", "except", "detect", "run", "env"}

type entryState int

const (
	stBuiltin      entryState = iota // the built-in rule, maybe changed in part
	stWhole                          // set in full by the file
	stPartial                        // a new name with only partial settings
	stAfterRemoval                   // partial settings after the rule was removed
	stRemoved                        // set to false
)

type entry struct {
	name      string
	st        entryState
	builtin   *Rule // the built-in of this name, if any
	doc       map[string]any
	wholeSrc  string
	firstSrc  string // the first partial line since the rule last started over
	removedAt string
	changes   []Change
	byKey     map[string]bool // members set through a dotted key
	partials  []Change        // every partial setting since the last whole set, for defaults warnings
}

// replay applies settings in order on top of the built-in rules and
// returns the state of each rule name, the defaults setting in a, and the
// problems with the setting lines themselves.
func replay(a *Applied, settings []Setting) (map[string]*entry, []Warning) {
	builtins := map[string]Rule{}
	for _, r := range Builtin().List() {
		builtins[r.Name] = r
	}
	entries := map[string]*entry{}
	get := func(name string) *entry {
		if e, ok := entries[name]; ok {
			return e
		}
		e := &entry{name: name, byKey: map[string]bool{}}
		if b, ok := builtins[name]; ok {
			b := b
			e.builtin = &b
			e.st = stBuiltin
			e.doc = b.Doc()
		} else {
			e.st = stPartial
			e.doc = map[string]any{}
		}
		entries[name] = e
		return e
	}
	for name := range builtins {
		get(name)
	}
	var early []Warning // problems with a setting line itself
	var apply func(s Setting)
	apply = func(s Setting) {
		warn := func(msg string) { early = append(early, Warning{s.Source, "setting: " + s.Key + ": " + msg}) }
		switch {
		case s.Key == "resume.defaults":
			b, ok := s.Value.(bool)
			if !ok {
				warn("must be true or false; this line is ignored")
				return
			}
			a.Defaults, a.DefaultsSource = b, s.Source
		case s.Key == "resume.trust":
			m, ok := s.Value.(map[string]any)
			if !ok {
				warn("must be a table of rules keyed by name; this line is ignored")
				return
			}
			names := make([]string, 0, len(m))
			for n := range m {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				apply(Setting{Key: "resume.trust." + n, Value: m[n], Source: s.Source})
			}
		case strings.HasPrefix(s.Key, "resume.trust."):
			rest := strings.TrimPrefix(s.Key, "resume.trust.")
			name, member, _ := strings.Cut(rest, ".")
			if name == "" {
				warn("the rule name is empty; this line is ignored")
				return
			}
			e := get(name)
			if member == "" {
				e.setWhole(s)
				return
			}
			e.setPart(s, member)
		default:
			warn("nemo knows no such resume setting; this line is ignored")
		}
	}
	for _, s := range settings {
		apply(s)
	}
	return entries, early
}

// Apply replays settings on top of the built-in rules (RESUME-RULE-060).
// It never fails: a mistake leaves out the rule concerned, with a warning.
func Apply(settings []Setting) *Applied {
	a := &Applied{Defaults: true}
	entries, early := replay(a, settings)
	if a.DefaultsSource != "" {
		a.Settings = append(a.Settings, SettingReport{Key: "resume.defaults", Value: a.Defaults, Source: a.DefaultsSource})
	}
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	var defaultsWarn, ruleWarn, flagsWarn []Warning
	var list []Rule
	for _, n := range names {
		e := entries[n]
		if rep, ok := e.report(); ok {
			a.Settings = append(a.Settings, rep)
		}
		switch {
		case e.st == stRemoved && e.builtin == nil:
			// Removing a rule the file made itself (or no rule) leaves
			// nothing to report.
			continue
		case e.st == stRemoved:
			a.Omitted = append(a.Omitted, Omitted{n, OmitRemoved, e.removedAt})
			a.Removed = append(a.Removed, Removal{"resume.trust." + n, e.removedAt})
			continue
		case e.st == stBuiltin && !a.Defaults:
			a.Omitted = append(a.Omitted, Omitted{n, OmitDefaultsOff, a.DefaultsSource})
			for _, c := range e.partials {
				defaultsWarn = append(defaultsWarn, Warning{c.Source, fmt.Sprintf(
					"setting: %s changes a built-in rule, but resume.defaults is false (%s), which turns that rule off. To keep it, give the rule in full",
					c.Key, a.DefaultsSource)})
			}
			continue
		}
		r, m := parseRule(n, e.doc)
		if m == nil {
			if err := r.Validate(); err != nil {
				m = &mistake{path: pathOfError(err.Error()), msg: err.Error()}
			}
		}
		if m != nil {
			src := e.sourceFor(m.path)
			a.Omitted = append(a.Omitted, Omitted{n, OmitMistake, src})
			ruleWarn = append(ruleWarn, Warning{src, e.mistakeMessage(m)})
			continue
		}
		ruleWarn = append(ruleWarn, e.notes(r)...)
		if e.st == stBuiltin && e.builtin.Flags != nil {
			if src := (RuleInfo{Changes: e.changes}).PartSource("flags"); src != "" {
				before, after := len(e.builtin.Flags), len(r.Flags)
				flagsWarn = append(flagsWarn, Warning{src, fmt.Sprintf(
					"setting: resume.trust.%s.flags takes the place of all %d flags of the built-in rule, which now knows %s, so a launch line with any other flag is not trusted. Set resume.trust.%s.flags.<flag> to change a single flag instead",
					n, before, plural(after, "flag"), n)})
			}
		}
		list = append(list, r)
		info := RuleInfo{Rule: r, BuiltIn: e.st == stBuiltin, Changes: e.orderedChanges()}
		if e.st != stBuiltin {
			info.Source = e.wholeSrc
		}
		a.Info = append(a.Info, info)
	}
	a.Rules = New(list...)
	a.Warnings = append(append(append(early, defaultsWarn...), ruleWarn...), flagsWarn...)
	return a
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// setWhole applies resume.trust.NAME = value.
func (e *entry) setWhole(s Setting) {
	e.changes, e.partials, e.byKey, e.firstSrc = nil, nil, map[string]bool{}, ""
	switch v := s.Value.(type) {
	case bool:
		if !v {
			e.st, e.removedAt, e.doc, e.wholeSrc = stRemoved, s.Source, nil, ""
			return
		}
	case map[string]any:
		e.st, e.wholeSrc, e.removedAt = stWhole, s.Source, ""
		e.doc = copyValue(v).(map[string]any)
		return
	}
	// Anything else is a mistake that leaves the rule out: keep it as an
	// unreadable whole rule.
	e.st, e.wholeSrc, e.removedAt = stWhole, s.Source, ""
	e.doc = map[string]any{"": s.Value}
}

// setPart applies resume.trust.NAME.MEMBER = value. flags and env are
// tables keyed by name, so the rest of the key after them is one flag or
// variable, whatever dots it holds; below any other member each dot goes
// one table deeper.
func (e *entry) setPart(s Setting, member string) {
	switch e.st {
	case stRemoved:
		e.st, e.doc, e.wholeSrc, e.removedAt = stAfterRemoval, map[string]any{}, "", ""
		e.changes, e.partials, e.byKey, e.firstSrc = nil, nil, map[string]bool{}, ""
	}
	if e.st != stWhole && e.st != stBuiltin && e.firstSrc == "" {
		e.firstSrc = s.Source
	}
	m, rest, hasRest := strings.Cut(member, ".")
	if !hasRest {
		// A whole member (or an unknown one, kept to be reported).
		e.doc[member] = copyValue(s.Value)
		e.byKey[member] = true
		e.dropChanges(func(c Change) bool { return c.Member == member && !c.whole() })
		e.record(Change{Key: s.Key, Source: s.Source, Member: member})
		return
	}
	c := Change{Key: s.Key, Source: s.Source, Member: m}
	if m != "flags" && m != "env" {
		c.Path = rest
		if setPath(e.doc, append([]string{m}, strings.Split(rest, ".")...), copyValue(s.Value)) {
			e.record(c)
		}
		return
	}
	var table map[string]any
	switch x := e.doc[m].(type) {
	case map[string]any:
		table = x
	case nil:
		table = map[string]any{}
	}
	if m == "flags" {
		c.Flag = rest
	} else {
		c.Var = rest
	}
	if table == nil {
		// The member is not a table (rex.set refuses this, see Blocked);
		// the mistake is reported when the rule is read.
		e.record(c)
		return
	}
	e.doc[m] = table
	switch v := s.Value.(type) {
	case bool:
		if !v {
			delete(table, rest)
			c.Removed = true
			e.record(c)
			return
		}
		table[rest] = v
	case string:
		// A keep or drop change keeps the value count the flag had.
		if old, ok := table[rest].(map[string]any); ok && m == "flags" && (v == "keep" || v == "drop") {
			if vals, ok := old["values"]; ok {
				table[rest] = map[string]any{"1": v, "values": vals}
				break
			}
		}
		table[rest] = v
	default:
		table[rest] = copyValue(v)
	}
	if m == "flags" {
		if fl, err := parseFlag(table[rest]); err == nil {
			c.Disposition = fl
		}
	}
	e.record(c)
}

// setPath sets doc[path[0]][path[1]]… = v, making the tables on the way.
// It reports false, changing nothing, when a value on the way is not a
// table.
func setPath(doc map[string]any, path []string, v any) bool {
	cur := doc
	for _, k := range path[:len(path)-1] {
		switch x := cur[k].(type) {
		case nil:
			next := map[string]any{}
			cur[k] = next
			cur = next
		case map[string]any:
			cur = x
		default:
			return false
		}
	}
	cur[path[len(path)-1]] = v
	return true
}

// orderedChanges returns the changes as reports list them: in file order,
// except that for a built-in rule the entries taken out come first.
func (e *entry) orderedChanges() []Change {
	var removed, other []Change
	for _, c := range e.changes {
		if c.Removed && e.st == stBuiltin {
			removed = append(removed, c)
		} else {
			other = append(other, c)
		}
	}
	return append(removed, other...)
}

// report returns the setting this name results in, if any: a rule that
// was removed, and a built-in the file did not touch, have none.
func (e *entry) report() (SettingReport, bool) {
	r := SettingReport{Key: "resume.trust." + e.name, Value: copyValue(e.doc)}
	switch e.st {
	case stRemoved:
		return r, false
	case stBuiltin:
		if len(e.changes) == 0 {
			return r, false
		}
		r.Source = "default"
	case stWhole:
		r.Source = e.wholeSrc
	default:
		r.Source = e.firstSrc
	}
	r.Members = e.orderedChanges()
	return r, true
}

// Blocked reports whether rex.set(key, …) would reach below a value that
// is not a table, given the settings made before it: it returns the key
// of that value and what it is ("a boolean", "a string", "a number" or "a
// list"), or "" when the key can be set (CFG-SET-002).
func Blocked(prior []Setting, key string) (at, what string) {
	rest, ok := strings.CutPrefix(key, "resume.trust.")
	if !ok {
		return "", ""
	}
	name, member, _ := strings.Cut(rest, ".")
	m, sub, hasSub := strings.Cut(member, ".")
	if name == "" || !hasSub {
		return "", ""
	}
	entries, _ := replay(&Applied{Defaults: true}, prior)
	e, ok := entries[name]
	if !ok || e.st == stRemoved {
		return "", ""
	}
	path := []string{m}
	if m != "flags" && m != "env" {
		path = append(path, strings.Split(sub, ".")...)
	} else {
		path = append(path, sub)
	}
	var cur any = e.doc
	for i, k := range path[:len(path)-1] {
		t, isTable := cur.(map[string]any)
		if !isTable {
			break
		}
		cur = t[k]
		switch x := cur.(type) {
		case nil, map[string]any:
		case []any:
			return "resume.trust." + name + "." + strings.Join(path[:i+1], "."), "a list"
		default:
			return "resume.trust." + name + "." + strings.Join(path[:i+1], "."), typeName(x)
		}
	}
	return "", ""
}

// record notes a partial change, replacing an earlier one of the same key.
func (e *entry) record(c Change) {
	e.dropChanges(func(o Change) bool { return o.Key == c.Key })
	e.changes = append(e.changes, c)
	e.partials = append(e.partials, c)
}

func (e *entry) dropChanges(drop func(Change) bool) {
	out := e.changes[:0:0]
	for _, c := range e.changes {
		if !drop(c) {
			out = append(out, c)
		}
	}
	e.changes = out
}

// sourceFor returns the line to blame for a mistake at path, such as
// "flags.--model", "dir" or "command".
func (e *entry) sourceFor(path string) string {
	member, flag, _ := strings.Cut(path, ".")
	last := ""
	for _, c := range e.changes {
		if flag != "" && c.Member == "flags" && c.Flag == flag {
			return c.Source
		}
	}
	for _, c := range e.changes {
		if c.Member == member && c.Flag == "" {
			last = c.Source
		}
	}
	if last != "" {
		return last
	}
	if member == "flags" {
		for _, c := range e.changes {
			if c.Member == "flags" {
				last = c.Source
			}
		}
		if last != "" {
			return last
		}
	}
	if e.wholeSrc != "" {
		return e.wholeSrc
	}
	if e.firstSrc != "" {
		// A rule made only of parts is blamed on the line that began it.
		return e.firstSrc
	}
	if n := len(e.changes); n > 0 {
		return e.changes[n-1].Source
	}
	return ""
}

// mistakeMessage words the warning for a rule left out.
func (e *entry) mistakeMessage(m *mistake) string {
	name := e.name
	if m.path == "command" && m.missing {
		switch e.st {
		case stWhole:
			if e.builtin != nil {
				return fmt.Sprintf("setting: resume.trust.%s: no command given, so this rule is ignored. The line sets the whole rule and so replaces the built-in one; to change a part of it, set resume.trust.%s.dir or resume.trust.%s.flags.<flag> instead", name, name, name)
			}
		case stPartial:
			return fmt.Sprintf("setting: resume.trust.%s: no command given, so this rule is ignored. Only parts of the rule are set; give the full rule before changing parts of it, e.g. rex.set(\"resume.trust.%s\", { command = { ... } })", name, name)
		case stAfterRemoval:
			return fmt.Sprintf("setting: resume.trust.%s: no command given, so this rule is ignored. An earlier line set resume.trust.%s to false, which removed the rule, so this line begins a new rule without a command. To change the built-in rule, delete the line that removes it", name, name)
		}
	}
	if _, isTable := e.doc[m.unknownMember].(map[string]any); isTable && e.byKey[m.unknownMember] && m.suggest == "" {
		return fmt.Sprintf("setting: resume.trust.%s: %q cannot be a rule name, as names hold no dot; the line was read as member %q of a rule %q, and this rule is ignored. Name it %s-%s or %s_%s",
			name, name+"."+m.unknownMember, m.unknownMember, name, name, m.unknownMember, name, m.unknownMember)
	}
	return fmt.Sprintf("setting: resume.trust.%s: %s, so this rule is ignored%s", name, m.msg, m.hint)
}

// notes returns the warnings for a rule that is in force but may not do
// what was meant (RESUME-RULE-066).
func (e *entry) notes(r Rule) []Warning {
	var out []Warning
	src := e.sourceFor("command")
	for _, w := range r.ProgramWords() {
		base := w[strings.LastIndex(w, "/")+1:]
		switch {
		case strings.HasPrefix(w, "~"):
			out = append(out, Warning{src, fmt.Sprintf("setting: resume.trust.%s: command element 1: %q begins with ~, which is expanded only in dir and rex.match.under, so the rule can never match. Use the bare name %q or an absolute path", e.name, w, base)})
		case !strings.HasPrefix(w, "/") && strings.Contains(w, "/"):
			out = append(out, Warning{src, fmt.Sprintf("setting: resume.trust.%s: command element 1: %q is a relative path, but a program reports a bare name or an absolute path, so the rule can never match. Use the bare name %q or an absolute path", e.name, w, base)})
		}
	}
	if r.Detect && len(r.Run) > 0 {
		run := make([]string, len(r.Run))
		for i, w := range r.Run {
			run[i] = strconv.Quote(w)
		}
		for i, m := range r.Command[1:] {
			if m.Kind == KindExact {
				continue
			}
			out = append(out, Warning{src, fmt.Sprintf("setting: resume.trust.%s: command element %d (%s) fits more than one argument, yet run is fixed, so whatever it matched, the restart runs %s", e.name, i+2, m.String(), strings.Join(run, ", "))})
		}
	}
	return out
}

// pathOfError maps a Validate message to the member it is about.
func pathOfError(msg string) string {
	for _, m := range ruleMembers {
		if strings.HasPrefix(msg, m) {
			return m
		}
	}
	return ""
}

// ---- reading a rule from its Lua shape ---------------------------------------

type mistake struct {
	path          string
	msg           string
	hint          string
	missing       bool   // command is missing
	unknownMember string // for an unknown member of the rule
	suggest       string
}

func mistakef(path, format string, args ...any) *mistake {
	return &mistake{path: path, msg: fmt.Sprintf(format, args...)}
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// parseRule reads a rule from the shape rex.set gives it (RESUME-RULE-061).
func parseRule(name string, doc map[string]any) (Rule, *mistake) {
	r := Rule{Name: name}
	if strings.Contains(name, ".") || name == "" {
		return r, mistakef("", "the rule name %q is not usable", name)
	}
	if v, ok := doc[""]; ok {
		return r, mistakef("", "a rule must be a table or false, not %s", typeName(v))
	}
	for _, k := range sortedKeys(doc) {
		if !contains(ruleMembers, k) {
			s := suggest(k, ruleMembers)
			m := &mistake{path: k, unknownMember: k, suggest: s}
			if s != "" {
				m.msg = fmt.Sprintf("unknown member %q (did you mean %q?)", k, s)
			} else {
				m.msg = fmt.Sprintf("unknown member %q", k)
			}
			return r, m
		}
	}
	cmd, ok := doc["command"]
	if !ok || cmd == nil {
		return r, &mistake{path: "command", msg: "no command given", missing: true}
	}
	list, ok := cmd.([]any)
	if !ok || len(list) == 0 {
		return r, mistakef("command", "command: must be a list of one element or more")
	}
	for i, el := range list {
		m, err := parseElement(el, i == 0)
		if err != "" {
			return r, mistakef("command", "command element %d: %s", i+1, err)
		}
		r.Command = append(r.Command, m)
	}
	if v, ok := doc["flags"]; ok && v != nil {
		fm, ok := v.(map[string]any)
		if !ok {
			return r, mistakef("flags", "flags: must be a table whose keys are flag names")
		}
		r.Flags = map[string]Flag{}
		for _, k := range sortedKeys(fm) {
			if !strings.HasPrefix(k, "-") || k == "-" || k == "--" {
				return r, mistakef("flags."+k, "flags: %q: a flag begins with \"-\"", k)
			}
			if strings.ContainsAny(k, "= \t") {
				return r, mistakef("flags."+k, "flags: %q: a flag name holds no \"=\" or space", k)
			}
			f, m := parseFlag(fm[k])
			if m != nil {
				m.path = "flags." + k
				m.msg = fmt.Sprintf("flags: %q: %s", k, m.msg)
				return r, m
			}
			r.Flags[k] = f
		}
	}
	var bad bool
	if r.Dir, bad = wordList(doc["dir"]); bad {
		return r, mistakef("dir", "dir: must be a directory, a list of them, or false")
	}
	if r.Except, bad = wordList(doc["except"]); bad {
		return r, mistakef("except", "except: must be a word, a list of words, or false")
	}
	for _, w := range r.Except {
		if strings.HasPrefix(w, "-") {
			m := mistakef("except", "except: %q is a flag, never a plain argument, and could not match", w)
			m.hint = ". To refuse a launch line with this flag, leave it out of flags or set it to \"refuse\""
			return r, m
		}
	}
	if len(r.Except) > 0 && r.Flags == nil {
		m := mistakef("except", "except needs flags, since only the flags table tells which arguments are flag values")
		m.hint = ". Add flags (flags = {} lists none) or remove except"
		return r, m
	}
	if v, ok := doc["detect"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return r, mistakef("detect", "detect: must be true or false")
		}
		r.Detect = b
	}
	if v, ok := doc["run"]; ok && v != nil && v != false {
		l, ok := v.([]any)
		if !ok || len(l) == 0 {
			return r, mistakef("run", "run: must be a list of words, the program first")
		}
		for _, w := range l {
			s, ok := w.(string)
			if !ok {
				return r, mistakef("run", "run: holds fixed words only, not %s", typeName(w))
			}
			r.Run = append(r.Run, s)
		}
		if !r.Detect {
			m := mistakef("run", "run needs detect = true, as run only takes the place of a detected program")
			m.hint = ". Add detect = true or remove run"
			return r, m
		}
	}
	if v, ok := doc["env"]; ok && v != nil && v != false {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range sortedKeys(x) {
				if x[k] != "keep" && x[k] != true {
					return r, mistakef("env", "env: %q: the only action is \"keep\"", k)
				}
				r.Env = append(r.Env, k)
			}
		default:
			// A list of names is a mistake, as in the reference; an empty
			// table reads as an empty list and keeps nothing.
			if l, ok := v.([]any); !ok || len(l) > 0 {
				return r, mistakef("env", "env: must be a table of variable names")
			}
		}
	}
	return r, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// wordList reads a string, a list of strings or false. bad reports any
// other shape.
func wordList(v any) (out []string, bad bool) {
	switch x := v.(type) {
	case nil:
		return nil, false
	case bool:
		return nil, x
	case string:
		return []string{x}, false
	case map[string]any:
		return nil, len(x) != 0 // {} is an empty list
	case []any:
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, true
			}
			out = append(out, s)
		}
		return out, false
	}
	return nil, true
}

// parseElement reads one command element.
func parseElement(v any, program bool) (Matcher, string) {
	switch x := v.(type) {
	case string:
		return Exact(x), ""
	case []any:
		words, bad := wordList(x)
		if bad || len(words) == 0 {
			return Matcher{}, "a list of words must hold one string or more"
		}
		return OneOf(words...), ""
	case map[string]any:
		if program {
			return Matcher{}, "must be the program's name, its full path or a list of names"
		}
		kind, _ := x["match"].(string)
		allowed := []string{"match"}
		var m Matcher
		switch kind {
		case "uuid", "id", "name":
			allowed = append(allowed, "prefix")
			p, ok := x["prefix"]
			prefix, isStr := p.(string)
			if ok && !isStr {
				return Matcher{}, fmt.Sprintf("rex.match.%s: prefix must be a string", kind)
			}
			switch kind {
			case "uuid":
				m = UUID(prefix)
			case "id":
				m = ID(prefix)
			default:
				m = Name(prefix)
			}
		case "under":
			allowed = append(allowed, "dir")
			d, ok := x["dir"].(string)
			if !ok {
				return Matcher{}, "rex.match.under needs a directory"
			}
			m = Under(d)
		case "any":
			m = Any()
		case "":
			return Matcher{}, "must be a word, a list of words or a rex.match matcher"
		default:
			return Matcher{}, fmt.Sprintf("there is no matcher %q (the rule may need a newer version)", kind)
		}
		for _, k := range sortedKeys(x) {
			if !contains(allowed, k) {
				return Matcher{}, fmt.Sprintf("rex.match.%s has no option %q", kind, k)
			}
		}
		return m, ""
	}
	if program {
		return Matcher{}, "must be the program's name, its full path or a list of names"
	}
	return Matcher{}, "must be a word, a list of words or a rex.match matcher"
}

var actionWords = []string{"keep", "drop", "refuse"}

func parseAction(v any) (Action, *mistake) {
	s, ok := v.(string)
	if !ok {
		return 0, mistakef("", "the action must be \"keep\", \"drop\" or \"refuse\", not %s", typeName(v))
	}
	switch s {
	case "keep":
		return Keep, nil
	case "drop":
		return Drop, nil
	case "refuse":
		return Refuse, nil
	}
	if g := suggest(s, actionWords); g != "" {
		return 0, mistakef("", "unknown action %q (did you mean %q?)", s, g)
	}
	return 0, mistakef("", "unknown action %q; use \"keep\", \"drop\" or \"refuse\"", s)
}

// parseFlag reads the disposition of one flag (RESUME-RULE-062).
func parseFlag(v any) (Flag, *mistake) {
	switch x := v.(type) {
	case bool:
		if !x {
			return Flag{Refuse, ValuesNone}, nil
		}
		return Flag{}, mistakef("", "true is not an action; use \"keep\", \"drop\" or \"refuse\"")
	case string:
		a, m := parseAction(x)
		return Flag{a, ValuesNone}, m
	case []any:
		if len(x) != 1 {
			return Flag{}, mistakef("", "a list must hold just the action")
		}
		a, m := parseAction(x[0])
		return Flag{a, ValuesNone}, m
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if k != "1" && k != "action" && k != "values" {
				if g := suggest(k, []string{"action", "values"}); g != "" {
					return Flag{}, mistakef("", "unknown member %q (did you mean %q?)", k, g)
				}
				return Flag{}, mistakef("", "unknown member %q", k)
			}
		}
		av, hasPos := x["1"]
		if named, ok := x["action"]; ok {
			if hasPos && named != av {
				return Flag{}, mistakef("", "the table gives two different actions")
			}
			av, hasPos = named, true
		}
		if !hasPos {
			return Flag{}, mistakef("", "the table needs an action: put \"keep\", \"drop\" or \"refuse\" first, or set action")
		}
		a, m := parseAction(av)
		if m != nil {
			return Flag{}, m
		}
		f := Flag{Action: a}
		vals, ok := x["values"]
		if !ok {
			return f, nil
		}
		if n, isNum := numberOf(vals); isNum {
			switch n {
			case 1:
				f.Values = ValuesOne
				return f, nil
			case 0:
				return Flag{}, mistakef("", "values 0 is not a count nemo knows; a flag without a value is \"none\"")
			}
			return Flag{}, mistakef("", "values %s is not a count nemo knows; use 1, \"optional\", \"many\" or \"none\"", formatNum(n))
		}
		s, ok := vals.(string)
		if !ok {
			return Flag{}, mistakef("", "values must be 1, \"optional\", \"many\" or \"none\"")
		}
		switch s {
		case "none":
			f.Values = ValuesNone
		case "optional":
			f.Values = ValuesOptional
		case "many":
			f.Values = ValuesMany
		case "1":
			return Flag{}, mistakef("", "values \"1\" is a string; write the number 1, without quotes")
		default:
			if g := suggest(s, []string{"none", "optional", "many"}); g != "" {
				return Flag{}, mistakef("", "unknown values %q (did you mean %q?)", s, g)
			}
			return Flag{}, mistakef("", "unknown values %q; use 1, \"optional\", \"many\" or \"none\"", s)
		}
		return f, nil
	}
	return Flag{}, mistakef("", "must be an action word, false, or a table with the action and values")
}

func numberOf(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func formatNum(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "nil"
	case bool:
		return "a boolean"
	case string:
		return "a string"
	case json.Number, float64, int, int64:
		return "a number"
	case []any, map[string]any:
		return "a table"
	}
	return fmt.Sprintf("%T", v)
}

// suggest returns the candidate closest to s, if it is close enough to be
// a typo.
func suggest(s string, candidates []string) string {
	best, bestD := "", 3
	for _, c := range candidates {
		if d := editDistance(strings.ToLower(s), c); d < bestD && d < len(c) {
			best, bestD = c, d
		}
	}
	if best == "" {
		// A member written in full plus a plural or a prefix ("dirs",
		// "cmd" for command).
		for _, c := range candidates {
			if len(s) >= 3 && (strings.HasPrefix(c, s) || isAbbrev(s, c)) {
				return c
			}
		}
	}
	return best
}

// isAbbrev reports whether the letters of s appear in order in c, starting
// with its first letter ("cmd" in "command").
func isAbbrev(s, c string) bool {
	if s == "" || c == "" || s[0] != c[0] {
		return false
	}
	j := 0
	for i := 0; i < len(c) && j < len(s); i++ {
		if c[i] == s[j] {
			j++
		}
	}
	return j == len(s)
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func copyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = copyValue(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = copyValue(e)
		}
		return out
	}
	return v
}

// ---- writing a rule in its Lua shape -----------------------------------------

// Doc returns the rule in the shape rex.set takes, as JSON-ready values
// (RESUME-RULE-067).
func (r Rule) Doc() map[string]any {
	d := map[string]any{}
	cmd := make([]any, len(r.Command))
	for i, m := range r.Command {
		cmd[i] = m.doc()
	}
	d["command"] = cmd
	if r.Flags != nil {
		fl := map[string]any{}
		for k, f := range r.Flags {
			fl[k] = f.doc()
		}
		d["flags"] = fl
	}
	switch len(r.Dir) {
	case 0:
	case 1:
		d["dir"] = r.Dir[0]
	default:
		d["dir"] = strs(r.Dir)
	}
	if len(r.Except) > 0 {
		d["except"] = strs(r.Except)
	}
	if r.Detect {
		d["detect"] = true
	}
	if len(r.Run) > 0 {
		d["run"] = strs(r.Run)
	}
	if len(r.Env) > 0 {
		env := map[string]any{}
		for _, e := range r.Env {
			env[e] = "keep"
		}
		d["env"] = env
	}
	return d
}

func strs(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

func (m Matcher) doc() any {
	switch m.Kind {
	case KindExact:
		if len(m.Words) == 1 {
			return m.Words[0]
		}
	case KindOneOf:
		return strs(m.Words)
	case KindUUID, KindID, KindName:
		kind := map[Kind]string{KindUUID: "uuid", KindID: "id", KindName: "name"}[m.Kind]
		out := map[string]any{"match": kind}
		if m.Prefix != "" {
			out["prefix"] = m.Prefix
		}
		return out
	case KindUnder:
		return map[string]any{"match": "under", "dir": m.Dir}
	case KindAny:
		return map[string]any{"match": "any"}
	}
	return nil
}

func (f Flag) doc() any {
	switch f.Values {
	case ValuesOne:
		return map[string]any{"1": f.Action.String(), "values": 1}
	case ValuesOptional:
		return map[string]any{"1": f.Action.String(), "values": "optional"}
	case ValuesMany:
		return map[string]any{"1": f.Action.String(), "values": "many"}
	}
	return f.Action.String()
}
