// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Help layout (CLI-HELP-001): the reference's sections, "Commands:" (or
// the root's groups), "Options:" for a command's own flags and "Global
// options:" for inherited ones, with flags in the order they were defined
// and a value name taken from the usage text.

const usageTemplate = `Usage:{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command] [flags]{{else if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Commands:{{range $cmds}}{{if .IsAvailableCommand}}
  {{rpad (commandNames .) (commandNamesWidth $)}}  {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range (groupCommands $ $group.ID)}}
  {{rpad (commandNames .) (groupNamesWidth $ $group.ID)}}  {{.Short}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Options:
{{localOptions .}}{{end}}{{if .HasAvailableInheritedFlags}}

Global options:
{{globalOptions .}}{{end}}
`

const helpTemplate = `{{with (or .Long .Short)}}{{. | trimTrailingWhitespaces}}

{{end}}{{if .HasExample}}Examples:
{{.Example}}

{{end}}{{if or .Runnable .HasSubCommands}}{{.UsageString}}{{end}}`

func init() {
	cobra.AddTemplateFunc("commandNames", commandNames)
	cobra.AddTemplateFunc("commandNamesWidth", func(c *cobra.Command) int { return namesWidth(c, "", false) })
	cobra.AddTemplateFunc("groupNamesWidth", func(c *cobra.Command, group string) int { return namesWidth(c, group, true) })
	cobra.AddTemplateFunc("groupCommands", groupCommands)
	cobra.AddTemplateFunc("localOptions", func(c *cobra.Command) string { return formatFlags(localFlags(c)) })
	cobra.AddTemplateFunc("globalOptions", func(c *cobra.Command) string { return formatFlags(inheritedFlags(c)) })
}

// commandNames is a command's name and aliases, as "ls, list".
func commandNames(c *cobra.Command) string {
	return strings.Join(append([]string{c.Name()}, c.Aliases...), ", ")
}

func namesWidth(parent *cobra.Command, group string, grouped bool) int {
	w := 0
	for _, c := range parent.Commands() {
		if !c.IsAvailableCommand() || grouped && c.GroupID != group {
			continue
		}
		w = max(w, len(commandNames(c)))
	}
	return w
}

// rootGroups sorts the top-level commands into the reference's groups, in
// its order; anything else goes under "Other".
var rootGroups = []struct {
	id, title string
	names     []string
}{
	{"common", "Common commands:", []string{"new", "ls", "run", "split", "do", "send", "send-key", "capture", "kill", "attach"}},
	{"layout", "Layout:", []string{"focus", "zoom", "move", "swap", "resize"}},
	{"resources", "Resources:", []string{"session", "window", "block", "client"}},
	{"automation", "Automation:", []string{"events", "wait", "api", "actions"}},
	{"server", "Server:", []string{"server", "config", "keymap", "whoami", "ghostty"}},
	{"other", "Other:", []string{"completion", "terminfo", "skill", "help", "version"}},
}

// groupCommands lists a group's available commands in the group's order.
func groupCommands(parent *cobra.Command, group string) []*cobra.Command {
	rank := map[string]int{}
	for _, g := range rootGroups {
		for i, n := range g.names {
			rank[n] = i
		}
	}
	var out []*cobra.Command
	for _, c := range parent.Commands() {
		if c.GroupID == group && c.IsAvailableCommand() {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b *cobra.Command) int {
		ra, oka := rank[a.Name()]
		rb, okb := rank[b.Name()]
		switch {
		case oka && okb:
			return ra - rb
		case oka:
			return -1
		case okb:
			return 1
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return out
}

// setHelpLayout applies the layout to the whole tree. Flags keep their
// definition order, except the root's own, which are sorted as in the
// reference.
func setHelpLayout(root *cobra.Command) {
	root.SetUsageTemplate(usageTemplate)
	root.SetHelpTemplate(helpTemplate)
	root.InitDefaultHelpCmd()
	group := map[string]string{}
	for _, g := range rootGroups {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
		for _, n := range g.names {
			group[n] = g.id
		}
	}
	root.SetHelpCommandGroupID("other")
	root.SetCompletionCommandGroupID("other")
	for _, c := range root.Commands() {
		if id, ok := group[c.Name()]; ok {
			c.GroupID = id
		} else {
			c.GroupID = "other"
		}
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.Flags().SortFlags = false
		c.PersistentFlags().SortFlags = false
		c.InitDefaultHelpFlag()
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(root)
}

// localFlags are the command's own flags in definition order, help last.
func localFlags(c *cobra.Command) []*pflag.Flag {
	var out []*pflag.Flag
	var help *pflag.Flag
	seen := map[string]bool{}
	add := func(f *pflag.Flag) {
		if f.Hidden || seen[f.Name] {
			return
		}
		seen[f.Name] = true
		if f.Name == "help" {
			help = f
			return
		}
		out = append(out, f)
	}
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if c.HasParent() && c.Parent().PersistentFlags().Lookup(f.Name) == f || inherited(c, f) {
			return
		}
		add(f)
	})
	c.PersistentFlags().VisitAll(add)
	if !c.HasParent() {
		out = append(out, help)
		help = nil
		slices.SortFunc(out, func(a, b *pflag.Flag) int { return strings.Compare(a.Name, b.Name) })
	}
	if help != nil {
		out = append(out, help)
	}
	return out
}

// inherited reports whether f comes from one of c's parents.
func inherited(c *cobra.Command, f *pflag.Flag) bool {
	for p := c.Parent(); p != nil; p = p.Parent() {
		if p.PersistentFlags().Lookup(f.Name) == f {
			return true
		}
	}
	return false
}

// inheritedFlags are the parents' persistent flags, nearest parent first,
// each parent's in definition order.
func inheritedFlags(c *cobra.Command) []*pflag.Flag {
	var out []*pflag.Flag
	seen := map[string]bool{}
	for p := c.Parent(); p != nil; p = p.Parent() {
		p.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || seen[f.Name] || c.LocalNonPersistentFlags().Lookup(f.Name) != nil {
				return
			}
			seen[f.Name] = true
			out = append(out, f)
		})
	}
	return out
}

var upperWord = regexp.MustCompile(`\b[A-Z][A-Z_]+\b`)

// valueName is the name shown after a flag that takes a value: a
// backquoted word in its usage, else the first word in capitals, else the
// value's type.
func valueName(f *pflag.Flag) (name, usage string) {
	name, usage = pflag.UnquoteUsage(f)
	switch f.Value.Type() {
	case "bool":
		return "", usage
	case "count":
		return "count", usage
	}
	if strings.Contains(f.Usage, "`") {
		return name, usage
	}
	if w := upperWord.FindString(f.Usage); w != "" {
		return w, usage
	}
	return name, usage
}

// formatFlags lays flags out as "  -s, --name VALUE  usage (default D)".
func formatFlags(flags []*pflag.Flag) string {
	type line struct{ left, usage string }
	var lines []line
	width := 0
	for _, f := range flags {
		left := "      --" + f.Name
		if f.Shorthand != "" {
			left = "  -" + f.Shorthand + ", --" + f.Name
		}
		name, usage := valueName(f)
		if name != "" {
			left += " " + name
		}
		if d := defaultText(f); d != "" {
			usage += " (default " + d + ")"
		}
		lines = append(lines, line{left, usage})
		width = max(width, len(left))
	}
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "%-*s  %s\n", width, l.left, l.usage)
	}
	return strings.TrimRight(b.String(), "\n")
}

// defaultText is a flag's default as help shows it, or "" when it has none
// worth showing.
func defaultText(f *pflag.Flag) string {
	switch d := f.DefValue; {
	case d == "" || d == "false" || d == "0" || d == "[]":
		return ""
	case f.Value.Type() == "count" && d == "0":
		return ""
	default:
		return d
	}
}

// sessionFlags gives each subcommand of a group that lacks one its own
// -s/--session, first among its options, all bound to p. The reference
// has no group-wide -s: the block subcommands that take no session (new,
// types, stream) refuse it (CLI-HELP-001).
func sessionFlags(group *cobra.Command, p *string) {
	for _, c := range group.Commands() {
		if c.Flags().Lookup("session") == nil {
			sessionFlagFirst(c, p)
		}
	}
}

func sessionFlagFirst(c *cobra.Command, p *string) {
	fs := pflag.NewFlagSet(c.Name(), pflag.ContinueOnError)
	fs.SortFlags = false
	fs.StringVarP(p, "session", "s", "", "act on session `SESSION`")
	c.Flags().VisitAll(fs.AddFlag)
	*c.Flags() = *fs
}
