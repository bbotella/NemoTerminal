// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// skillName is the directory name of the installed skill (DEV-002: the
// reference installs "rex").
const skillName = "nemo"

// agentDef describes one agent nemo knows how to set up (CLI-SKILL-001).
type agentDef struct {
	id, name    string
	envDir      string                   // variable naming the config directory
	defaultDir  func(home string) string // config directory when envDir is unset
	bin         string                   // program looked up on PATH
	hookFile    string                   // user-scope hook file in the config dir; "" if none
	statusMsg   bool                     // the hook entry carries a statusMessage
	sharedSkill bool                     // user-scope skill goes in ~/.agents/skills
}

var agentDefs = []agentDef{
	{id: "claude", name: "Claude Code", envDir: "CLAUDE_CONFIG_DIR", bin: "claude", hookFile: "settings.json",
		defaultDir: func(h string) string { return filepath.Join(h, ".claude") }},
	{id: "codex", name: "Codex", envDir: "CODEX_HOME", bin: "codex", hookFile: "hooks.json", statusMsg: true, sharedSkill: true,
		defaultDir: func(h string) string { return filepath.Join(h, ".codex") }},
	{id: "opencode", name: "OpenCode", bin: "opencode", sharedSkill: true,
		defaultDir: func(h string) string {
			if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
				return filepath.Join(x, "opencode")
			}
			return filepath.Join(h, ".config", "opencode")
		}},
	{id: "pi", name: "Pi", bin: "pi", sharedSkill: true,
		defaultDir: func(h string) string { return filepath.Join(h, ".pi", "agent") }},
	{id: "agy", name: "Antigravity CLI", bin: "agy", sharedSkill: true, hookFile: "hooks.json", defaultDir: func(h string) string { return filepath.Join(h, ".gemini", "config") }},
}

func agentByID(id string) (agentDef, bool) {
	for _, a := range agentDefs {
		if a.id == id {
			return a, true
		}
	}
	return agentDef{}, false
}

func agentNames(ids []string) string {
	var names []string
	for _, id := range ids {
		a, _ := agentByID(id)
		names = append(names, a.name)
	}
	return strings.Join(names, ", ")
}

// skillScope is where setup acts: the user's account or one repository
// (CLI-SKILL-013).
type skillScope struct {
	project bool
	home    string
	root    string // the repository root in project scope
}

func (s skillScope) name() string {
	if s.project {
		return "project"
	}
	return "user"
}

func newSkillScope(project bool) (skillScope, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return skillScope{}, err
	}
	sc := skillScope{project: project, home: home}
	if project {
		wd, err := os.Getwd()
		if err != nil {
			return skillScope{}, err
		}
		sc.root = projectRoot(wd)
	}
	return sc, nil
}

// projectRoot is the enclosing git work tree, or dir itself.
func projectRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		p := filepath.Dir(d)
		if p == d {
			return dir
		}
		d = p
	}
}

func (s skillScope) configDir(a agentDef) string {
	if a.envDir != "" {
		if d := os.Getenv(a.envDir); d != "" {
			return d
		}
	}
	return a.defaultDir(s.home)
}

// skillDir is where the agent reads nemo's skill.
func (s skillScope) skillDir(a agentDef) string {
	base := s.home
	if s.project {
		base = s.root
	}
	if a.id == "claude" {
		if s.project {
			return filepath.Join(base, ".claude", "skills", skillName)
		}
		return filepath.Join(s.configDir(a), "skills", skillName)
	}
	return filepath.Join(base, ".agents", "skills", skillName)
}

// legacySkillDirs are other places the agent reads skills from; remove
// cleans them up too (CLI-SKILL-011).
func (s skillScope) legacySkillDirs(a agentDef) []string {
	if s.project || !a.sharedSkill {
		return nil
	}
	return []string{filepath.Join(s.configDir(a), "skills", skillName)}
}

// hookPath is the agent's hook file, or "" when it cannot hold nemo's hook
// in this scope.
func (s skillScope) hookPath(a agentDef) string {
	if a.hookFile == "" {
		return ""
	}
	if s.project {
		if a.id == "claude" {
			return filepath.Join(s.root, ".claude", "settings.local.json")
		}
		return ""
	}
	return filepath.Join(s.configDir(a), a.hookFile)
}

func (s skillScope) hookUnsupportedReason(a agentDef) string {
	if a.hookFile == "" {
		return a.name + " has no command hooks"
	}
	return a.name + " has no hooks for a single project"
}

// detected reports whether the agent seems installed (CLI-SKILL-002). In
// project scope nothing is detected, so only named agents get their own
// files.
func (s skillScope) detected(a agentDef) bool {
	if s.project {
		return false
	}
	if fi, err := os.Stat(s.configDir(a)); err == nil && fi.IsDir() {
		return true
	}
	_, err := exec.LookPath(a.bin)
	return err == nil
}

// ---- skill files ----------------------------------------------------------

const stubMarker = `<!-- Installed by "nemo skill setup". Remove it with "nemo skill remove". -->`

// skillStub is the SKILL.md nemo installs (CLI-SKILL-003). It holds no guide
// itself: it sends the agent to the installed nemo for it.
func skillStub(naming bool) []byte {
	cmd := "nemo __internal skill"
	if !naming {
		cmd += " --feature-session-naming=false"
	}
	return []byte(`---
name: ` + skillName + `
description: Drive the nemo terminal multiplexer from the command line - create sessions, open tabs (windows), split panes (blocks), run programs, type into terminals, read their screens and wait for them.
metadata:
  nemo-stub: "1"
---
` + stubMarker + `

To use nemo, run this command and follow the guide it prints:

    ` + cmd + `

The guide is built into the installed nemo, so it always matches the commands of that version.

If that command fails, this nemo is older than the guide: run ` + "`nemo whoami --json`" + ` to see where
you are, then ` + "`nemo --help`" + ` and ` + "`nemo COMMAND --help`" + `.
`)
}

// ourStub reports whether a SKILL.md was written by nemo skill setup.
func ourStub(b []byte) bool {
	return bytes.Contains(b, []byte("\n  nemo-stub:")) || bytes.Contains(b, []byte(stubMarker))
}

// Item states (CLI-SKILL-004).
const (
	stCurrent     = "current"
	stOutdated    = "outdated"
	stMissing     = "missing"
	stForeign     = "foreign"
	stUnreadable  = "unreadable"
	stUnsupported = "unsupported"
)

type itemState struct {
	state  string
	naming *bool // the session-naming choice an installed item carries
	err    error
}

func boolp(b bool) *bool { return &b }

func skillState(dir string) itemState {
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return itemState{state: stMissing}
	}
	if err != nil {
		return itemState{state: stUnreadable, err: err}
	}
	if !fi.IsDir() {
		return itemState{state: stForeign}
	}
	b, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if errors.Is(err, fs.ErrNotExist) {
		if ents, _ := os.ReadDir(dir); len(ents) == 0 {
			return itemState{state: stMissing}
		}
		return itemState{state: stForeign}
	}
	if err != nil {
		return itemState{state: stUnreadable, err: err}
	}
	if !ourStub(b) {
		return itemState{state: stForeign}
	}
	for _, n := range []bool{false, true} {
		if bytes.Equal(b, skillStub(n)) {
			return itemState{state: stCurrent, naming: boolp(n)}
		}
	}
	return itemState{state: stOutdated, naming: boolp(!bytes.Contains(b, []byte("--feature-session-naming=false")))}
}

// ---- hook files -----------------------------------------------------------

func hookFor(a agentDef, naming bool) hookHandler {
	flag := ""
	if !naming {
		flag = " --feature-session-naming=false"
	}
	h := hookHandler{
		Type:    "command",
		Command: fmt.Sprintf("/bin/sh -c '%s --agent %s%s 2>/dev/null || true'", hookMarker, a.id, flag),
		Timeout: 5,
	}
	if a.statusMsg {
		h.StatusMessage = "Loading nemo terminal context"
	}
	return h
}

func readHookDoc(a agentDef, path string) (*hookDoc, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		d, _ := parseAgentHookDoc(nil, a.id == "agy")
		return d, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	d, err := parseAgentHookDoc(b, a.id == "agy")
	return d, true, err
}

func hookState(a agentDef, path string) itemState {
	if path == "" {
		return itemState{state: stUnsupported}
	}
	d, _, err := readHookDoc(a, path)
	if err != nil {
		return itemState{state: stUnreadable, err: err}
	}
	if d.gi < 0 {
		return itemState{state: stMissing}
	}
	for _, n := range []bool{false, true} {
		if d.matches(hookFor(a, n)) {
			return itemState{state: stCurrent, naming: boolp(n)}
		}
	}
	return itemState{state: stOutdated, naming: boolp(!bytes.Contains(d.found, []byte("--feature-session-naming=false")))}
}

// writeFileKeepMode writes data, keeping an existing file's permissions.
func writeFileKeepMode(path string, data []byte) error {
	// Write through a symlink (dotfile repositories), never replace it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	// New files may come to hold secrets (agent settings carry env
	// blocks): 0600. Existing files keep their mode.
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".nemo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---- plans ----------------------------------------------------------------

// Changes reported by setup and remove.
const (
	chCreated   = "created"
	chUpdated   = "updated"
	chUnchanged = "unchanged"
	chReplaced  = "replaced"
	chConflict  = "conflict"
	chRemoved   = "removed"
	chAbsent    = "absent"
	chKept      = "kept"
	chSkipped   = "skipped"
	chFailed    = "failed"
)

type skillStep struct {
	Harnesses []string `json:"harnesses"`
	Kind      string   `json:"kind"`
	Path      string   `json:"path,omitempty"`
	Change    string   `json:"change"`
	Reason    string   `json:"reason,omitempty"`

	apply func() error
}

func (s skillStep) failed() bool { return s.Change == chConflict || s.Change == chFailed }

type skillPlan struct {
	DryRun bool         `json:"dry_run"`
	Action string       `json:"action"`
	Scope  string       `json:"scope"`
	Steps  []*skillStep `json:"steps"`
}

// groupByPath lists skill directories in agent order, with the agents that
// read each.
func groupByPath(ids []string, dirs func(agentDef) []string) (paths []string, who map[string][]string) {
	who = map[string][]string{}
	for _, id := range ids {
		a, _ := agentByID(id)
		for _, p := range dirs(a) {
			if _, ok := who[p]; !ok {
				paths = append(paths, p)
			}
			who[p] = append(who[p], id)
		}
	}
	return paths, who
}

// planSetup decides what setup does (CLI-SKILL-006..010).
func planSetup(sc skillScope, ids []string, hooks bool, naming *bool, force bool) *skillPlan {
	plan := &skillPlan{Action: "install", Scope: sc.name(), Steps: []*skillStep{}}

	// Session naming: an explicit choice applies everywhere; otherwise each
	// installed item keeps its own, and new items follow the installed ones
	// when those agree.
	follow := false
	if naming == nil {
		seen := map[bool]bool{}
		for _, a := range agentDefs {
			for _, st := range []itemState{skillState(sc.skillDir(a)), hookState(a, sc.hookPath(a))} {
				if st.naming != nil {
					seen[*st.naming] = true
				}
			}
		}
		if len(seen) == 1 {
			follow = seen[true]
		}
	}
	want := func(st itemState) bool {
		switch {
		case naming != nil:
			return *naming
		case st.naming != nil:
			return *st.naming
		}
		return follow
	}

	paths, who := groupByPath(ids, func(a agentDef) []string { return []string{sc.skillDir(a)} })
	for _, p := range paths {
		dir := p
		st := skillState(dir)
		n := want(st)
		step := &skillStep{Harnesses: who[dir], Kind: "skill", Path: dir}
		write := func() error {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			return writeFileKeepMode(filepath.Join(dir, "SKILL.md"), skillStub(n))
		}
		switch st.state {
		case stMissing:
			step.Change, step.apply = chCreated, write
		case stUnreadable:
			step.Change, step.Reason = chFailed, st.err.Error()
		case stForeign:
			if force {
				step.Change = chReplaced
				step.apply = func() error {
					if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
						if err := os.Remove(dir); err != nil {
							return err
						}
					}
					return write()
				}
			} else {
				step.Change = chConflict
			}
		case stCurrent:
			if *st.naming == n {
				step.Change = chUnchanged
			} else {
				step.Change, step.apply = chUpdated, write
			}
		case stOutdated:
			step.Change, step.apply = chUpdated, write
		}
		plan.Steps = append(plan.Steps, step)
	}

	if !hooks {
		return plan
	}
	for _, id := range ids {
		a, _ := agentByID(id)
		path := sc.hookPath(a)
		step := &skillStep{Harnesses: []string{id}, Kind: "hook", Path: path}
		plan.Steps = append(plan.Steps, step)
		if path == "" {
			step.Change, step.Reason = chSkipped, sc.hookUnsupportedReason(a)
			continue
		}
		st := hookState(a, path)
		h := hookFor(a, want(st))
		switch {
		case st.state == stUnreadable:
			step.Change, step.Reason = chFailed, st.err.Error()
			continue
		case st.state == stMissing:
			step.Change = chCreated
		case st.state == stCurrent && *st.naming == want(st):
			step.Change = chUnchanged
			continue
		default:
			step.Change = chUpdated
		}
		step.apply = func() error {
			d, _, err := readHookDoc(a, path)
			if err != nil {
				return err
			}
			if err := d.install(h); err != nil {
				return err
			}
			out, err := d.encode()
			if err != nil {
				return err
			}
			return writeFileKeepMode(path, out)
		}
	}
	return plan
}

// planRemove decides what remove does (CLI-SKILL-011).
func planRemove(sc skillScope, ids []string) *skillPlan {
	plan := &skillPlan{Action: "remove", Scope: sc.name(), Steps: []*skillStep{}}
	paths, who := groupByPath(ids, func(a agentDef) []string {
		return append([]string{sc.skillDir(a)}, sc.legacySkillDirs(a)...)
	})
	for _, p := range paths {
		dir := p
		step := &skillStep{Harnesses: who[dir], Kind: "skill", Path: dir}
		switch st := skillState(dir); st.state {
		case stMissing:
			step.Change = chAbsent
		case stForeign:
			step.Change, step.Reason = chKept, "not installed by nemo"
		case stUnreadable:
			step.Change, step.Reason = chFailed, st.err.Error()
		default:
			step.Change = chRemoved
			step.apply = func() error {
				if err := os.Remove(filepath.Join(dir, "SKILL.md")); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				// Only an empty directory goes; anything else in it is not ours.
				if err := os.Remove(dir); err != nil {
					if ents, _ := os.ReadDir(dir); len(ents) == 0 {
						return err
					}
				}
				return nil
			}
		}
		plan.Steps = append(plan.Steps, step)
	}
	for _, id := range ids {
		a, _ := agentByID(id)
		path := sc.hookPath(a)
		step := &skillStep{Harnesses: []string{id}, Kind: "hook", Path: path}
		plan.Steps = append(plan.Steps, step)
		if path == "" {
			step.Change, step.Reason = chSkipped, sc.hookUnsupportedReason(a)
			continue
		}
		switch st := hookState(a, path); st.state {
		case stMissing:
			step.Change = chAbsent
		case stUnreadable:
			step.Change, step.Reason = chFailed, st.err.Error()
		default:
			step.Change = chRemoved
			step.apply = func() error {
				d, _, err := readHookDoc(a, path)
				if err != nil {
					return err
				}
				if err := d.remove(); err != nil {
					return err
				}
				out, err := d.encode()
				if err != nil {
					return err
				}
				return writeFileKeepMode(path, out)
			}
		}
	}
	return plan
}

// apply carries out the plan; a step that fails is marked failed.
func (p *skillPlan) apply() {
	if p.DryRun {
		return
	}
	for _, s := range p.Steps {
		if s.apply == nil {
			continue
		}
		if err := s.apply(); err != nil {
			s.Change, s.Reason = chFailed, err.Error()
		}
	}
}
