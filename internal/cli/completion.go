// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

func installCompletion(g *globals, root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	if comp := sub(root, "completion"); comp != nil {
		comp.AddCommand(&cobra.Command{Use: "nu", Short: "Print a Nushell external completer", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), nuCompletion)
			return err
		}})
	}
	labels := func(cmd *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
		return g.hostLabels(cmd.Context(), prefix, ""), cobra.ShellCompDirectiveNoFileComp
	}
	_ = root.RegisterFlagCompletionFunc("server", labels)
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Flags().Lookup("host") != nil {
			_ = c.RegisterFlagCompletionFunc("host", labels)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if cp := sub(root, "cp"); cp != nil {
		cp.ValidArgsFunction = func(cmd *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
			list := g.hostLabels(cmd.Context(), prefix, ":")
			if len(list) == 0 {
				return nil, cobra.ShellCompDirectiveDefault
			}
			return list, cobra.ShellCompDirectiveNoSpace
		}
	}
}

func (g *globals) hostLabels(parent context.Context, prefix, suffix string) []string {
	if strings.ContainsAny(prefix, ":/") {
		return nil
	}
	home, err := g.home()
	// Never start a local server or make a remote connection for Tab.
	if err != nil || home.ep.Network != localipc.Network {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 350*time.Millisecond)
	defer cancel()
	c, err := clientcore.Dial(ctx, home.ep, clientcore.DefaultClientInfo(Version))
	if err != nil {
		return nil
	}
	defer c.Close()
	l, err := fetchHosts(ctx, c)
	if err != nil {
		return nil
	}
	var result []string
	for _, h := range l.Hosts {
		if h.Label != "" && strings.HasPrefix(strings.ToLower(h.Label), strings.ToLower(prefix)) {
			result = append(result, h.Label+suffix)
		}
	}
	slices.Sort(result)
	return result
}

const nuCompletion = `# Source this file in config.nu. Return null for Nushell file completion.
let nemo_complete = {|context|
    let parts = if (($context | describe) | str starts-with 'record') { $context.spans } else { $context }
    if ($parts | is-empty) or ($parts.0 != 'nemo') { return null }
    let rest = ($parts | skip 1)
    let output = (do { ^nemo __complete ...$rest } | complete)
    if $output.exit_code != 0 { return null }
    let lines = ($output.stdout | lines)
    if ($lines | is-empty) { return null }
    let hint = ($lines | last | str replace ':' '' | into int)
    let choices = ($lines | drop 1 | each {|line|
        let fields = ($line | split row (char tab))
        { value: $fields.0, description: ($fields.1? | default '') }
    })
    if ($choices | is-empty) and (($hint bit-and 4) == 0) { return null }
    $choices
}
$env.config.completions.external.enable = true
$env.config.completions.external.completer = $nemo_complete
`

func sub(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}
