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
		Short: "Set up coding agents to use nemo",
		Long: `Set up coding agents such as Claude Code and Codex to use nemo.

Each agent gets a skill, which points it at the guide built into this nemo, and, where the agent
supports one, a hook that tells it at the start of a session which nemo pane it runs in. Every
subcommand can be run again safely.`,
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
				return nil, exitErr(exitUsage, fmt.Errorf("unknown agent %q: use claude, codex, opencode or pi", id))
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
		Short: "Report whether nemo's skill and hooks are installed",
		Long: `Report, for each agent nemo knows, whether the agent was found on this machine and whether
nemo's skill and hook are installed in it. Nothing is changed.

States: current (installed and up to date), outdated (installed by an older nemo or edited since),
missing, foreign (something else with the same name), unreadable, unsupported (the agent cannot
hold that item here).`,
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
				fmt.Fprintln(w, `Run "nemo skill setup" to install or update the skill.`)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&project, "project", false, "report on the current repository instead of your account")
	c.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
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
				fmt.Fprintln(w, "Codex runs a new or changed hook only after you approve it: use /hooks in Codex.")
			}
		}
		if p.Action == "install" && !p.DryRun && len(failed) == 0 {
			fmt.Fprintln(w)
			fmt.Fprintln(w, "Start a new agent session inside nemo to use it.")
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
		Short: "Install nemo's skill and hooks into agents",
		Long: `Install nemo's skill and hook into the agents found on this machine, or into the agents named
with --agent. When no agent is found, only the skill is written, into ~/.agents/skills, which most
agents read.

Agents that share a skill directory get one copy. Hooks are merged into the agent's settings file,
and the rest of that file is kept. CLAUDE_CONFIG_DIR and CODEX_HOME choose the config directory of
Claude Code and Codex. Running setup again is safe and brings older installs up to date.

--session-naming asks agents to label their session after their task. Without the flag, installed
agents keep their choice and new ones follow it.

A skill named nemo that nemo did not install is left alone and reported as a conflict; --force
replaces it.`,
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
	f.StringArrayVar(&agents, "agent", nil, "use only AGENT, which is claude, codex, opencode or pi (repeatable)")
	f.BoolVar(&project, "project", false, "set up the current repository instead of your account")
	f.BoolVar(&dryRun, "dry-run", false, "report what would change without changing anything")
	f.BoolVar(&force, "force", false, "replace a skill named nemo that nemo did not install")
	f.BoolVar(&naming, "session-naming", false, "tell agents to name the session after their task (omit to keep the installed choice)")
	f.BoolVar(&asJSON, "json", false, "print the result as JSON")
	return c
}

func newSkillRemoveCmd(g *globals) *cobra.Command {
	var agents []string
	var project, dryRun, asJSON bool
	c := &cobra.Command{
		Use:   "remove",
		Short: "Remove nemo's skill and hooks from agents",
		Long: `Remove nemo's skill and hook from every agent nemo knows, installed or not, or from the agents
named with --agent. Only what nemo installed is removed, including copies in other skill
directories the agent reads; other skills, hooks and settings stay as they were.`,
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
	f.StringArrayVar(&agents, "agent", nil, "use only AGENT, which is claude, codex, opencode or pi (repeatable)")
	f.BoolVar(&project, "project", false, "remove from the current repository instead of your account")
	f.BoolVar(&dryRun, "dry-run", false, "report what would change without changing anything")
	f.BoolVar(&asJSON, "json", false, "print the result as JSON")
	return c
}

func newSkillShowCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the guide that nemo's skill gives agents",
		Long: `Print the guide that nemo's skill gives agents. Agents with the skill read it through the skill;
any other agent can run this command to read the same text. No server is contacted.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(g.stdout, skillguide.Guide(false))
			return err
		},
	}
}

// ---- __internal -----------------------------------------------------------

// newInternalCmd holds the commands that the installed skill and hooks run
// (CLI-SKILL-014, CLI-SKILL-015). It is hidden from help.
func newInternalCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "__internal",
		Short:  "Commands run by the files that nemo skill setup installs",
		Hidden: true,
	}
	var naming bool
	skill := &cobra.Command{
		Use:   "skill",
		Short: "Print the skill",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(g.stdout, skillguide.Guide(naming))
			return err
		},
	}
	skill.Flags().BoolVar(&naming, "feature-session-naming", true, "tell the agent to name the session after its task")

	var agent string
	var naming2 bool
	start := &cobra.Command{
		Use:   "session-start",
		Short: "Print the output of the SessionStart hook",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sessionStart(g.stdout, agent, naming2)
			return nil
		},
	}
	start.Flags().StringVar(&agent, "agent", "", "the ID of the agent that runs the hook")
	start.Flags().BoolVar(&naming2, "feature-session-naming", true, "tell the agent to name the session after its task")
	cmd.AddCommand(skill, start)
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
