// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bbotella/NemoTerminal/internal/cli/skillguide"
)

// skillHome isolates a test: HOME is a fresh temporary directory, PATH holds
// no agent programs, and no agent or pane variable leaks in. The real home
// directory is never touched.
func skillHome(t *testing.T) string {
	t.Helper()
	real, _ := os.UserHomeDir()
	home := t.TempDir()
	if home == real {
		t.Fatal("temporary HOME equals the real one")
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME",
		"NEMO_BLOCK", "REX_BLOCK", "NEMO_SESSION", "REX_SESSION", "NEMO_SERVER", "REX_SERVER"} {
		t.Setenv(k, "")
	}
	return home
}

// nemo runs the CLI in-process and returns its exit code and output.
func nemo(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	g := &globals{stdout: &out, stderr: &errb}
	root := newRoot(g)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	code := 0
	if err != nil {
		errb.WriteString("Error: " + err.Error() + "\n")
		var ee *exitError
		switch {
		case errors.As(err, &ee):
			code = ee.code
		case isUsage(err):
			code = exitUsage
		default:
			code = exitFailure
		}
	}
	return code, out.String(), errb.String()
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// covers: CLI-SKILL-001, CLI-SKILL-002, CLI-SKILL-004, CLI-SKILL-005
func TestSkillStatusDetection(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"), filepath.Join(home, ".pi", "agent"))
	code, out, _ := nemo(t, "skill", "status")
	want := `Claude Code (found)
  skill  missing      ~/.claude/skills/nemo
  hook   missing      ~/.claude/settings.json

Codex (not found)
  skill  missing      ~/.agents/skills/nemo
  hook   missing      ~/.codex/hooks.json

OpenCode (not found)
  skill  missing      ~/.agents/skills/nemo
  hook   unsupported

Pi (found)
  skill  missing      ~/.agents/skills/nemo
  hook   unsupported

Antigravity CLI (not found)
  skill  missing      ~/.agents/skills/nemo
  hook   missing      ~/.gemini/config/hooks.json

"nemo skill setup" installs it or brings it up to date.
`
	if code != 0 || out != want {
		t.Fatalf("exit %d, output:\n%s\nwant:\n%s", code, out, want)
	}

	// A program on PATH also counts as found.
	bin := os.Getenv("PATH")
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, out, _ = nemo(t, "skill", "status", "--json")
	var rep statusReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range rep.Harnesses {
		got[h.ID] = h.Detected
	}
	if rep.Scope != "user" || !got["claude"] || !got["codex"] || got["opencode"] || !got["pi"] {
		t.Fatalf("report = %+v", rep)
	}
	if hk := rep.Harnesses[2].Items[1]; hk.Path != "" || hk.State != "unsupported" {
		t.Fatalf("opencode hook = %+v", hk)
	}
}

// covers: CLI-SKILL-001
func TestSkillConfigDirVariables(t *testing.T) {
	home := skillHome(t)
	cc, cx := filepath.Join(home, "cc"), filepath.Join(home, "cx")
	mkdirs(t, cc, cx)
	t.Setenv("CLAUDE_CONFIG_DIR", cc)
	t.Setenv("CODEX_HOME", cx)
	if code, _, errs := nemo(t, "skill", "setup"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, p := range []string{
		filepath.Join(cc, "skills", "nemo", "SKILL.md"), filepath.Join(cc, "settings.json"),
		filepath.Join(cx, "hooks.json"), filepath.Join(home, ".agents", "skills", "nemo", "SKILL.md"),
	} {
		if !exists(p) {
			t.Errorf("%s not written", p)
		}
	}
	if exists(filepath.Join(home, ".claude")) || exists(filepath.Join(home, ".codex")) {
		t.Error("default config directories were used")
	}
}

// covers: CLI-SKILL-003, CLI-SKILL-006, CLI-SKILL-007, CLI-SKILL-016
func TestSkillSetupIdempotent(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"), filepath.Join(home, ".codex"))
	code, out, _ := nemo(t, "skill", "setup")
	want := `Claude Code
  skill  created      ~/.claude/skills/nemo

Codex
  skill  created      ~/.agents/skills/nemo

Claude Code
  hook   created      ~/.claude/settings.json

Codex
  hook   created      ~/.codex/hooks.json

Codex asks for approval of hook changes; approve the nemo hook with /hooks in Codex.

Agents pick this up in their next session started in a nemo pane.
`
	if code != 0 || out != want {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	stub := readFile(t, filepath.Join(home, ".claude", "skills", "nemo", "SKILL.md"))
	if stub != string(skillStub(false)) || !strings.Contains(stub, "name: nemo\n") ||
		!strings.Contains(stub, "nemo __internal skill --feature-session-naming=false") {
		t.Fatalf("stub:\n%s", stub)
	}
	hooks := readFile(t, filepath.Join(home, ".codex", "hooks.json"))
	if !strings.Contains(hooks, `"command": "/bin/sh -c 'nemo __internal session-start --agent codex --feature-session-naming=false 2>/dev/null || true'"`) ||
		!strings.Contains(hooks, `"statusMessage"`) {
		t.Fatalf("hooks.json:\n%s", hooks)
	}
	if s := readFile(t, filepath.Join(home, ".claude", "settings.json")); strings.Contains(s, "statusMessage") {
		t.Fatalf("claude hook has a status message:\n%s", s)
	}

	code, out, _ = nemo(t, "skill", "setup", "--json")
	var plan skillPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil || code != 0 {
		t.Fatalf("exit %d, %v:\n%s", code, err, out)
	}
	if plan.Action != "install" || plan.Scope != "user" || plan.DryRun || len(plan.Steps) != 4 {
		t.Fatalf("plan = %+v", plan)
	}
	for _, s := range plan.Steps {
		if s.Change != "unchanged" {
			t.Errorf("second run: %+v", s)
		}
	}
	_, out, _ = nemo(t, "skill", "status")
	if strings.Contains(out, "missing      ~/.claude") || strings.Contains(out, "Run \"nemo skill setup\"") {
		t.Fatalf("status after setup:\n%s", out)
	}
}

// covers: CLI-SKILL-006
func TestSkillSetupNoAgentFound(t *testing.T) {
	home := skillHome(t)
	code, out, _ := nemo(t, "skill", "setup")
	want := "Codex, OpenCode, Pi, Antigravity CLI\n  skill  created      ~/.agents/skills/nemo\n\nAgents pick this up in their next session started in a nemo pane.\n"
	if code != 0 || out != want {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	if exists(filepath.Join(home, ".claude")) || exists(filepath.Join(home, ".codex")) {
		t.Fatal("hooks or agent directories were created")
	}
}

// covers: CLI-SKILL-009, CLI-SKILL-011
func TestSkillHookMergeKeepsTheRest(t *testing.T) {
	home := skillHome(t)
	orig := `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo '<tool>' && true"
          }
        ]
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo started"
          }
        ]
      }
    ]
  },
  "zeta": [1, 2]
}
`
	var canon bytes.Buffer
	if err := json.Indent(&canon, []byte(compactJSON(t, orig)), "", "  "); err != nil {
		t.Fatal(err)
	}
	canon.WriteByte('\n')
	settings := filepath.Join(home, ".claude", "settings.json")
	mkdirs(t, filepath.Dir(settings))
	if err := os.WriteFile(settings, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := nemo(t, "skill", "setup", "--agent", "claude"); code != 0 {
		t.Fatalf("setup: %s", errs)
	}
	got := readFile(t, settings)
	if !strings.Contains(got, "echo started") || !strings.Contains(got, "nemo __internal session-start --agent claude") ||
		!strings.Contains(got, `"echo '<tool>' && true"`) {
		t.Fatalf("merged:\n%s", got)
	}
	if strings.Index(got, `"model"`) > strings.Index(got, `"hooks"`) || strings.Index(got, `"hooks"`) > strings.Index(got, `"zeta"`) {
		t.Fatalf("key order changed:\n%s", got)
	}
	if fi, _ := os.Stat(settings); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if code, _, errs := nemo(t, "skill", "remove", "--agent", "claude"); code != 0 {
		t.Fatalf("remove: %s", errs)
	}
	if got := readFile(t, settings); got != canon.String() {
		t.Fatalf("after remove:\n%s\nwant:\n%s", got, canon.String())
	}
}

func compactJSON(t *testing.T, s string) string {
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(s)); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// covers: CLI-SKILL-004, CLI-SKILL-008
func TestSkillForeignAndForce(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".codex"))
	dir := filepath.Join(home, ".agents", "skills", "nemo")
	mkdirs(t, dir)
	mine := "---\nname: nemo\ndescription: my own\n---\nhello\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, _ := nemo(t, "skill", "status")
	if !strings.Contains(out, "skill  foreign      ~/.agents/skills/nemo") {
		t.Fatalf("status:\n%s", out)
	}
	code, out, errs := nemo(t, "skill", "setup")
	if code != 1 || !strings.Contains(out, "skill  conflict     ~/.agents/skills/nemo") ||
		!strings.Contains(out, "--force") || strings.Contains(out, "Start a new agent session") ||
		!strings.Contains(errs, "could not finish for Codex") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if readFile(t, filepath.Join(dir, "SKILL.md")) != mine {
		t.Fatal("foreign skill was changed")
	}
	// remove leaves it alone too.
	nemo(t, "skill", "remove")
	if readFile(t, filepath.Join(dir, "SKILL.md")) != mine {
		t.Fatal("remove touched a foreign skill")
	}
	code, out, _ = nemo(t, "skill", "setup", "--force")
	if code != 0 || !strings.Contains(out, "skill  replaced     ~/.agents/skills/nemo") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if readFile(t, filepath.Join(dir, "SKILL.md")) != string(skillStub(false)) {
		t.Fatal("force did not install the stub")
	}
}

// covers: CLI-SKILL-004, CLI-SKILL-007
func TestSkillOutdatedIsUpdated(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"))
	nemo(t, "skill", "setup")
	p := filepath.Join(home, ".claude", "skills", "nemo", "SKILL.md")
	if err := os.WriteFile(p, append(skillStub(false), "edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	s := strings.Replace(readFile(t, settings), `"timeout": 5`, `"timeout": 9`, 1)
	if err := os.WriteFile(settings, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, _ := nemo(t, "skill", "status")
	if !strings.Contains(out, "skill  outdated     ~/.claude/skills/nemo") || !strings.Contains(out, "hook   outdated     ~/.claude/settings.json") {
		t.Fatalf("status:\n%s", out)
	}
	_, out, _ = nemo(t, "skill", "setup")
	if !strings.Contains(out, "skill  updated") || !strings.Contains(out, "hook   updated") {
		t.Fatalf("setup:\n%s", out)
	}
	if readFile(t, p) != string(skillStub(false)) || strings.Count(readFile(t, settings), "nemo __internal") != 1 {
		t.Fatal("not restored")
	}
}

// covers: CLI-SKILL-010
func TestSkillSessionNaming(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"))
	nemo(t, "skill", "setup", "--session-naming")
	claudeStub := filepath.Join(home, ".claude", "skills", "nemo", "SKILL.md")
	if readFile(t, claudeStub) != string(skillStub(true)) {
		t.Fatal("session naming not set")
	}
	if strings.Contains(readFile(t, filepath.Join(home, ".claude", "settings.json")), "feature-session-naming") {
		t.Fatal("hook should run with session naming on")
	}
	// Without the flag the installed choice is kept, and a new agent follows it.
	_, out, _ := nemo(t, "skill", "setup", "--agent", "claude", "--agent", "pi")
	if !strings.Contains(out, "skill  unchanged    ~/.claude") {
		t.Fatalf("setup:\n%s", out)
	}
	if readFile(t, filepath.Join(home, ".agents", "skills", "nemo", "SKILL.md")) != string(skillStub(true)) {
		t.Fatal("new agent did not follow the installed choice")
	}
	_, out, _ = nemo(t, "skill", "status", "--json")
	if !strings.Contains(out, `"session_naming": true`) {
		t.Fatalf("status:\n%s", out)
	}
	nemo(t, "skill", "setup", "--session-naming=false", "--agent", "claude")
	if readFile(t, claudeStub) != string(skillStub(false)) {
		t.Fatal("--session-naming=false not applied")
	}
}

// covers: CLI-SKILL-011
func TestSkillRemove(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"), filepath.Join(home, ".codex"))
	nemo(t, "skill", "setup")
	// An older copy where Codex used to read skills.
	legacy := filepath.Join(home, ".codex", "skills", "nemo")
	mkdirs(t, legacy)
	if err := os.WriteFile(filepath.Join(legacy, "SKILL.md"), skillStub(false), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := nemo(t, "skill", "remove")
	if code != 0 || !strings.Contains(out, "Codex\n  skill  removed      ~/.codex/skills/nemo") ||
		!strings.Contains(out, "hook   removed      ~/.codex/hooks.json") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, p := range []string{legacy, filepath.Join(home, ".claude", "skills", "nemo"), filepath.Join(home, ".agents", "skills", "nemo")} {
		if exists(p) {
			t.Errorf("%s still exists", p)
		}
	}
	if s := readFile(t, filepath.Join(home, ".codex", "hooks.json")); s != "{}\n" {
		t.Errorf("hooks.json = %q", s)
	}
	_, out, _ = nemo(t, "skill", "remove", "--agent", "claude")
	if out != "nemo's skill and hooks are not installed. Nothing to remove.\n" {
		t.Fatalf("second remove:\n%s", out)
	}
}

// covers: CLI-SKILL-012
func TestSkillDryRun(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"))
	code, out, _ := nemo(t, "skill", "setup", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "Dry run: nothing was changed.") || !strings.Contains(out, "skill  created") ||
		strings.Contains(out, "Start a new agent session") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if exists(filepath.Join(home, ".claude", "skills")) || exists(filepath.Join(home, ".claude", "settings.json")) {
		t.Fatal("dry run wrote files")
	}
	nemo(t, "skill", "setup")
	_, out, _ = nemo(t, "skill", "remove", "--dry-run", "--json")
	if !strings.Contains(out, `"dry_run": true`) || !strings.Contains(out, `"change": "removed"`) {
		t.Fatalf("%s", out)
	}
	if !exists(filepath.Join(home, ".claude", "skills", "nemo", "SKILL.md")) {
		t.Fatal("dry-run remove deleted the skill")
	}
}

// covers: CLI-SKILL-013
func TestSkillProject(t *testing.T) {
	home := skillHome(t)
	mkdirs(t, filepath.Join(home, ".claude"))
	repo := filepath.Join(home, "repo")
	sub := filepath.Join(repo, "a", "b")
	mkdirs(t, filepath.Join(repo, ".git"), sub)
	t.Chdir(sub)
	_, out, _ := nemo(t, "skill", "status", "--project")
	if !strings.HasPrefix(out, "Claude Code (not found)\n  skill  missing      ~/repo/.claude/skills/nemo\n  hook   missing      ~/repo/.claude/settings.local.json\n\nCodex (not found)\n  skill  missing      ~/repo/.agents/skills/nemo\n  hook   unsupported\n") {
		t.Fatalf("status:\n%s", out)
	}
	_, out, _ = nemo(t, "skill", "setup", "--project")
	if out != "Codex, OpenCode, Pi, Antigravity CLI\n  skill  created      ~/repo/.agents/skills/nemo\n\nAgents pick this up in their next session started in a nemo pane.\n" {
		t.Fatalf("setup:\n%s", out)
	}
	code, out, _ := nemo(t, "skill", "setup", "--project", "--agent", "claude", "--agent", "codex")
	if code != 0 || !exists(filepath.Join(repo, ".claude", "settings.local.json")) ||
		!strings.Contains(out, "hook   skipped      Codex has no hooks for a single project") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if exists(filepath.Join(home, ".claude", "skills")) {
		t.Fatal("project setup wrote to the account")
	}
}

// covers: CLI-SKILL-014
func TestSkillShowAndInternalSkill(t *testing.T) {
	skillHome(t)
	_, show, _ := nemo(t, "skill", "show")
	if show != skillguide.Guide(false) {
		t.Fatal("show differs from the guide")
	}
	_, def, _ := nemo(t, "__internal", "skill")
	_, off, _ := nemo(t, "__internal", "skill", "--feature-session-naming=false")
	if def != skillguide.Guide(true) || off != show || def == off {
		t.Fatal("__internal skill output wrong")
	}
	for _, s := range []string{"NEMO_BLOCK", "REX_BLOCK", "nemo split", "nemo send-key", "nemo capture", "nemo wait",
		"nemo events", "nemo attach", "nemo ghostty", "window", "block"} {
		if !strings.Contains(show, s) {
			t.Errorf("guide does not mention %q", s)
		}
	}
	if strings.Contains(show, "{{") {
		t.Error("placeholder left in the guide")
	}
	_, help, _ := nemo(t, "--help")
	if strings.Contains(help, "__internal") || !strings.Contains(help, "skill") {
		t.Fatalf("help:\n%s", help)
	}
}

// covers: CLI-SKILL-015, OPS-ENV-001
func TestSkillSessionStart(t *testing.T) {
	skillHome(t)
	if _, out, _ := nemo(t, "__internal", "session-start", "--agent", "claude"); out != "" {
		t.Fatalf("outside nemo: %q", out)
	}
	t.Setenv("REX_BLOCK", "block:rex")
	t.Setenv("NEMO_BLOCK", "block:nemo")
	t.Setenv("NEMO_SERVER", "unix:///tmp/x.sock")
	_, out, _ := nemo(t, "__internal", "session-start", "--agent", "claude", "--feature-session-naming=false")
	if !strings.Contains(out, "NEMO_BLOCK=block:nemo\n") || !strings.Contains(out, "NEMO_SERVER=unix:///tmp/x.sock") ||
		!strings.Contains(out, "(/nemo)") || strings.Contains(out, "session rename") {
		t.Fatalf("output:\n%s", out)
	}
	t.Setenv("NEMO_BLOCK", "")
	_, out, _ = nemo(t, "__internal", "session-start", "--agent", "codex")
	if !strings.Contains(out, "NEMO_BLOCK=block:rex\n") || !strings.Contains(out, "session rename") {
		t.Fatalf("REX_BLOCK fallback:\n%s", out)
	}
}

// covers: OPS-ENV-001
func TestEnvNemoWins(t *testing.T) {
	t.Setenv("NEMO_SESSION", "")
	t.Setenv("REX_SESSION", "rex")
	if got := env("SESSION"); got != "rex" {
		t.Fatalf("fallback = %q", got)
	}
	t.Setenv("NEMO_SESSION", "nemo")
	if got := env("SESSION"); got != "nemo" {
		t.Fatalf("precedence = %q", got)
	}
}

// covers: CLI-SKILL-006
func TestSkillUnknownAgent(t *testing.T) {
	skillHome(t)
	if code, _, errs := nemo(t, "skill", "setup", "--agent", "vim"); code != exitUsage || !strings.Contains(errs, `unknown agent "vim"`) {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

// covers: CLI-SKILL-009
func TestWriteKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "settings.json")
	os.MkdirAll(filepath.Dir(real), 0o755)
	os.WriteFile(real, []byte("{}"), 0o640)
	link := filepath.Join(dir, "settings.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFileKeepMode(link, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(real); string(b) != `{"a":1}` {
		t.Fatalf("target = %s", b)
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want kept 0640", fi.Mode())
	}
	fresh := filepath.Join(dir, "new.json")
	writeFileKeepMode(fresh, []byte("{}"))
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o600 {
		t.Errorf("new file mode = %v, want 0600", fi.Mode())
	}
}
