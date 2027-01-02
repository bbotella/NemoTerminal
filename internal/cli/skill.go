// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/cli/skillguide"
	"github.com/spf13/cobra"
)

// newSkillCmd sets up agents to use nemo (feature 016).
func newSkillCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Teach coding agents how to drive nemo",
		Long: `Manage the nemo integration of AI coding agents (Claude Code, Codex, OpenCode, Pi, Antigravity CLI).

The integration has two parts: a skill file that tells the agent where to find nemo's usage guide,
and, for agents with hook support, a session-start hook that tells the agent which pane it lives in.
All subcommands are idempotent.`,
	}
	cmd.AddCommand(newSkillStatusCmd(g), newSkillSetupCmd(g), newSkillRemoveCmd(g), newSkillShowCmd(g))
	return cmd
}

func parseAgents(list []string) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, v := range list {
		for _, id := range strings.Split(v, ",") {
			id = strings.TrimSpace(id)
			if _, ok := agentByID(id); !ok {
				return nil, exitErr(exitUsage, fmt.Errorf("unknown agent %q: use claude, codex, opencode, pi or agy", id))
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	// Keep the canonical order so output is stable.
	var out []string
	for _, a := range agentDefs {
		if seen[a.id] {
			out = append(out, a.id)
		}
	}
	return out, nil
}

func allAgentIDs() []string {
	var ids []string
	for _, a := range agentDefs {
		ids = append(ids, a.id)
	}
	return ids
}

// tilde shortens a path under the home directory for display.
func tilde(home, p string) string {
	if home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + p[len(home):]
	}
	return p
}

func itemLine(w io.Writer, kind, state, where string) {
	fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("  %-5s  %-11s  %s", kind, state, where), " "))
}

// ---- status ---------------------------------------------------------------

type statusItem struct {
	Kind  string `json:"kind"`
	Path  string `json:"path,omitempty"`
	State string `json:"state"`
}

type statusHarness struct {
	ID            string       `json:"id"`
	Detected      bool         `json:"detected"`
	SessionNaming *bool        `json:"session_naming,omitempty"`
	Items         []statusItem `json:"items"`
}

type statusReport struct {
	Scope     string          `json:"scope"`
	Harnesses []statusHarness `json:"harnesses"`
}

func buildStatus(sc skillScope) statusReport {
	rep := statusReport{Scope: sc.name()}
	for _, a := range agentDefs {
		h := statusHarness{ID: a.id, Detected: sc.detected(a)}
		dir := sc.skillDir(a)
		st := skillState(dir)
		if st.state == stCurrent || st.state == stOutdated {
			h.SessionNaming = st.naming
		}
		h.Items = append(h.Items, statusItem{Kind: "skill", Path: dir, State: st.state})
		hp := sc.hookPath(a)
		h.Items = append(h.Items, statusItem{Kind: "hook", Path: hp, State: hookState(a, hp).state})
		rep.Harnesses = append(rep.Harnesses, h)
	}
	return rep
}

func newSkillStatusCmd(g *globals) *cobra.Command {
	var project, asJSON bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Show the integration state of each agent",
		Long: `List every supported agent, whether it seems installed here, and the state of nemo's skill
and hook for it. This command only reads.

Item states:
  current      present and matching this nemo
  outdated     present but from another nemo version, or modified
  missing      not present
  foreign      a file with nemo's name that nemo did not write
  unreadable   nemo failed to read the file
  unsupported  this agent has no place for the item in this scope`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc, err := newSkillScope(project)
			if err != nil {
				return err
			}
			rep := buildStatus(sc)
			if asJSON {
				return printJSON(g.stdout, rep)
			}
			w := g.stdout
			hint := false
			for i, h := range rep.Harnesses {
				a, _ := agentByID(h.ID)
				if i > 0 {
					fmt.Fprintln(w)
				}
				found := "not found"
				if h.Detected {
					found = "found"
				}
				fmt.Fprintf(w, "%s (%s)\n", a.name, found)
				for _, it := range h.Items {
					itemLine(w, it.Kind, it.State, tilde(sc.home, it.Path))
					if h.Detected && (it.State == stMissing || it.State == stOutdated) {
						hint = true
					}
				}
			}
			if hint {
				fmt.Fprintln(w)
				fmt.Fprintln(w, `"nemo skill setup" installs it or brings it up to date.`)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&project, "project", false, "look at this repository's agent settings, not the per-user ones")
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

// ---- setup and remove -----------------------------------------------------

func printPlan(w io.Writer, home string, p *skillPlan, hideAbsent bool) int {
	if p.DryRun {
		fmt.Fprintln(w, "Dry run: nothing was changed. This is what would happen.")
	}
	shown := 0
	for _, s := range p.Steps {
		if hideAbsent && s.Change == chAbsent {
			continue
		}
		if shown > 0 || p.DryRun {
			fmt.Fprintln(w)
		}
		shown++
		fmt.Fprintln(w, agentNames(s.Harnesses))
		where := tilde(home, s.Path)
		if s.Reason != "" {
			if where == "" {
				where = s.Reason
			} else {
				where += " (" + s.Reason + ")"
			}
		}
		itemLine(w, s.Kind, s.Change, where)
	}
	return shown
}

// finish prints the plan and turns failed steps into the command's error.
func finishPlan(g *globals, sc skillScope, p *skillPlan, asJSON bool) error {
	var failed []string
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if s.failed() {
			for _, id := range s.Harnesses {
				if !seen[id] {
					seen[id] = true
					failed = append(failed, id)
				}
			}
		}
	}
	if asJSON {
		if err := printJSON(g.stdout, p); err != nil {
			return err
		}
	} else {
		w := g.stdout
		shown := printPlan(w, sc.home, p, p.Action == "remove")
		if p.Action == "remove" && shown == 0 {
			fmt.Fprintln(w, "nemo's skill and hooks are not installed. Nothing to remove.")
		}
		for _, s := range p.Steps {
			if s.Change == chConflict {
				fmt.Fprintln(w)
				fmt.Fprintf(w, "%s was not installed by nemo, so it was left alone. Run again with --force to replace it.\n", tilde(sc.home, s.Path))
			}
		}
		for _, s := range p.Steps {
			if p.Action == "install" && s.Kind == "hook" && s.Harnesses[0] == "codex" && (s.Change == chCreated || s.Change == chUpdated) {
				fmt.Fprintln(w)
				fmt.Fprintln(w, "Codex asks for approval of hook changes; approve the nemo hook with /hooks in Codex.")
			}
		}
		if p.Action == "install" && !p.DryRun && len(failed) == 0 {
			fmt.Fprintln(w)
			fmt.Fprintln(w, "Agents pick this up in their next session started in a nemo pane.")
		}
	}
	if len(failed) > 0 {
		var ids []string
		ids = append(ids, failed...)
		return exitErr(exitFailure, fmt.Errorf("could not finish for %s", agentNames(sortAgents(ids))))
	}
	return nil
}

func sortAgents(ids []string) []string {
	in := map[string]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var out []string
	for _, a := range agentDefs {
		if in[a.id] {
			out = append(out, a.id)
		}
	}
	return out
}

func newSkillSetupCmd(g *globals) *cobra.Command {
	var agents []string
	var project, dryRun, force, naming, asJSON bool
	c := &cobra.Command{
		Use:   "setup",
		Short: "Install or update the integration",
		Long: `Write nemo's skill (and hook, where supported) for each detected agent, or only for those
named by --agent. When detection finds nothing, the skill goes to ~/.agents/skills alone, a directory
many agents search.

Details:
  - agents sharing one skill directory share one copy;
  - a hook is added to the agent's settings without disturbing the other settings;
  - the config directories follow $CLAUDE_CONFIG_DIR / $CODEX_HOME when set;
  - re-running updates stale files and changes nothing else.

--session-naming makes the guide ask the agent to label its session by task. When the flag is not
given, each agent keeps whatever it had (new installs use the default).

An existing "nemo" skill written by something else counts as a conflict and is kept, unless --force
is given.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ids, err := parseAgents(agents)
			if err != nil {
				return err
			}
			sc, err := newSkillScope(project)
			if err != nil {
				return err
			}
			hooks := true
			if len(ids) == 0 {
				for _, a := range agentDefs {
					if sc.detected(a) {
						ids = append(ids, a.id)
					}
				}
			}
			if len(ids) == 0 {
				// Nothing found: the shared directory only, without hooks.
				for _, a := range agentDefs {
					if a.sharedSkill {
						ids = append(ids, a.id)
					}
				}
				hooks = false
			}
			var np *bool
			if cmd.Flags().Changed("session-naming") {
				np = &naming
			}
			p := planSetup(sc, ids, hooks, np, force)
			p.DryRun = dryRun
			p.apply()
			return finishPlan(g, sc, p, asJSON)
		},
	}
	f := c.Flags()
	f.StringArrayVar(&agents, "agent", nil, "limit to this agent: claude, codex, opencode, pi or agy; may be repeated")
	f.BoolVar(&project, "project", false, "write this repository's agent settings, not the per-user ones")
	f.BoolVar(&dryRun, "dry-run", false, "show the plan, write nothing")
	f.BoolVar(&force, "force", false, "overwrite a conflicting \"nemo\" skill")
	f.BoolVar(&naming, "session-naming", false, "ask agents to label sessions by task (unset: keep each agent's setting)")
	f.BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

func newSkillRemoveCmd(g *globals) *cobra.Command {
	var agents []string
	var project, dryRun, asJSON bool
	c := &cobra.Command{
		Use:   "remove",
		Short: "Uninstall the integration",
		Long: `Delete the files and hook entries nemo wrote, for all supported agents or only those given
named by --agent, wherever nemo put them. Anything nemo did not write is left untouched.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ids, err := parseAgents(agents)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				ids = allAgentIDs()
			}
			sc, err := newSkillScope(project)
			if err != nil {
				return err
			}
			p := planRemove(sc, ids)
			p.DryRun = dryRun
			p.apply()
			return finishPlan(g, sc, p, asJSON)
		},
	}
	f := c.Flags()
	f.StringArrayVar(&agents, "agent", nil, "limit to this agent: claude, codex, opencode, pi or agy; may be repeated")
	f.BoolVar(&project, "project", false, "clean this repository's agent settings, not the per-user ones")
	f.BoolVar(&dryRun, "dry-run", false, "show the plan, write nothing")
	f.BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

func newSkillShowCmd(g *globals) *cobra.Command {
	var full bool
	c := &cobra.Command{
		Use: "show [AREA]", Short: "Read the agent guide or one section",
		Long:      "Read the guide offline. Available areas are " + strings.Join(skillguide.Areas, ", ") + ".",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: skillguide.Areas,
		RunE: func(cmd *cobra.Command, args []string) error {
			text := skillguide.Guide(false)
			if len(args) > 0 {
				if full {
					return exitErr(exitUsage, fmt.Errorf("--full takes no area"))
				}
				text = skillguide.Area(args[0])
				if text == "" {
					return exitErr(exitUsage, fmt.Errorf("unknown area %q, want one of %s", args[0], strings.Join(skillguide.Areas, ", ")))
				}
			} else if full {
				text = skillguide.Full()
			}
			_, err := io.WriteString(g.stdout, text)
			return err
		}}
	c.Flags().BoolVar(&full, "full", false, "print every area after the general guide")
	return c
}

// ---- __internal -----------------------------------------------------------

// newInternalCmd holds the commands that the installed skill and hooks run
// (CLI-SKILL-014, CLI-SKILL-015). It is hidden from help.
func newInternalCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "__internal",
		Short:  "Entry points used by installed skill files and hooks",
		Hidden: true,
	}
	var naming bool
	skill := &cobra.Command{
		Use:   "skill",
		Short: "Print the guide for an agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(g.stdout, skillguide.Guide(naming))
			return err
		},
	}
	skill.Flags().BoolVar(&naming, "feature-session-naming", true, "include the ask to label the session by task")

	var agent string
	var naming2 bool
	start := &cobra.Command{
		Use:   "session-start",
		Short: "Print the session-start hook's note",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sessionStart(g.stdout, agent, naming2)
			return nil
		},
	}
	start.Flags().StringVar(&agent, "agent", "", "agent running the hook (claude, codex, ...)")
	start.Flags().BoolVar(&naming2, "feature-session-naming", true, "include the ask to label the session by task")
	cmd.AddCommand(skill, start, newStdioCommand(g, false), newStdioCommand(g, true))
	return cmd
}

// sessionStart writes the context an agent receives when its session starts
// inside a nemo pane. Outside nemo it writes nothing.
func sessionStart(w io.Writer, agent string, naming bool) {
	blk := env("BLOCK")
	if blk == "" {
		return
	}
	fmt.Fprintln(w, "This agent is running inside a nemo terminal pane.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "```text")
	if s := env("SERVER"); s != "" {
		fmt.Fprintf(w, "NEMO_SERVER=%s\n", s)
	}
	fmt.Fprintf(w, "NEMO_BLOCK=%s\n", blk)
	fmt.Fprintln(w, "```")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "NEMO_BLOCK (also REX_BLOCK) is set in your shell and names your pane. nemo commands act on")
	fmt.Fprintln(w, "the session holding that pane unless you pass -s. If a target cannot be found, run")
	fmt.Fprintln(w, "`nemo whoami --json` to see where you are.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Use `nemo` to create sessions, open tabs (windows), split panes (blocks), run programs and")
	fmt.Fprintln(w, "read their output.")
	if naming {
		fmt.Fprintln(w, "Once the task is clear, label your session after it with `nemo session rename`.")
	}
	skill := "the nemo skill"
	if agent == "claude" {
		skill = "the nemo skill (/nemo)"
	}
	fmt.Fprintf(w, "%s explains how; without it, run `nemo skill show` to read the same guide.\n", strings.ToUpper(skill[:1])+skill[1:])
}
