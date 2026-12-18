// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/terminfo"
	"github.com/spf13/cobra"
)

// nemo terminfo host (spec/features/019-remote-hosts, TI-HOST-*).
func newTerminfoHostCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Put xterm-rex on other machines, and keep track of which have it",
		Long: `nemo's ssh guard makes ssh announce xterm-256color from a pane, except to the hosts listed in
terminfo-hosts beside it. "install" compiles the entry on a machine and lists it there; "forget"
takes a machine off the list; "ls" shows the list. Each name is matched as a whole, case aside,
against the destination ssh resolves, so one machine may need several names.`,
	}
	cmd.AddCommand(newTerminfoHostInstallCmd(g), newTerminfoHostForgetCmd(g), newTerminfoHostListCmd(g))
	return cmd
}

func newTerminfoHostInstallCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "install DESTINATION [-- SSH_OPTIONS...]",
		Short: "Compile xterm-rex on another machine over ssh and list that machine",
		Long: `Send the entry's source over ssh to DESTINATION, where tic compiles it into ~/.terminfo of the
account you log in as; nothing else there changes and no shell is opened. Arguments after -- go
to ssh unchanged, for example "-- -p 2222" or "-- -J jump.example.com".

The name you typed goes on the list, and so does the host name your ssh configuration turns it
into, when that differs: a guard included after your own Host blocks compares against that one.
Another account on the same machine still lacks the entry; "nemo terminfo host forget" undoes the
listing.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dests, opts := args, []string(nil)
			if n := cmd.ArgsLenAtDash(); n >= 0 {
				dests, opts = args[:n], args[n:]
			}
			if len(dests) != 1 {
				return exitErr(exitUsage, fmt.Errorf("expected one destination, got %d; ssh's own options go after --, as in \"nemo terminfo host install build.example.com -- -p 2222\"", len(dests)))
			}
			dest := dests[0]
			e := terminfo.FromOS()
			spelling := terminfo.DestHost(dest)
			if err := terminfo.CheckHost(spelling); err != nil {
				return err
			}
			if err := e.InstallRemote(dest, opts, g.stderr); err != nil {
				return err
			}
			out := g.stdout
			fmt.Fprintf(out, "installed %s on %s\n", terminfo.Name, spelling)
			record := func(h string) error {
				added, err := e.Record(h)
				if err != nil {
					return err
				}
				if added {
					fmt.Fprintf(out, "recorded %s in %s\n", h, e.HostsPath())
				} else {
					fmt.Fprintf(out, "%s was already recorded in %s\n", h, e.HostsPath())
				}
				return nil
			}
			if err := record(spelling); err != nil {
				return err
			}
			resolved, _, err := e.Resolved(dest, opts)
			if err != nil {
				return err
			}
			if resolved != "" && !strings.EqualFold(resolved, spelling) && terminfo.CheckHost(resolved) == nil {
				if err := record(resolved); err != nil {
					return err
				}
				fmt.Fprintf(out, "ssh turns %s into %s, and a guard read after your Host blocks sees that name\n", spelling, resolved)
			}
			fmt.Fprintln(out, "any other name for this machine still gets "+terminfo.Fallback+" until you install to it too")
			if !e.HasGuard() {
				fmt.Fprintf(out, "the list only matters to nemo's ssh guard, and %s does not exist yet; \"nemo terminfo setup\" writes it\n", e.GuardPath())
			}
			_, down, err := e.Resolved(dest, opts)
			if err != nil {
				return err
			}
			if down {
				fmt.Fprintf(out, "ssh still sends TERM=%s to %s: some SetEnv TERM read before nemo's guard wins, since ssh uses the first; \"nemo terminfo status\" shows where it stands\n", terminfo.Fallback, dest)
			} else {
				fmt.Fprintf(out, "verified: ssh sends TERM=%s to %s\n", terminfo.Name, dest)
			}
			return nil
		},
	}
}

func newTerminfoHostForgetCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "forget HOST",
		Short: "Take a machine off the list, so ssh announces xterm-256color to it again",
		Long: `Remove HOST, in any case, from terminfo-hosts; "nemo terminfo host ls" shows the names listed.
Do this when the entry has gone from that machine, or when the account you log in to there
never had it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e := terminfo.FromOS()
			found, err := e.Forget(args[0])
			if err != nil {
				return err
			}
			if found {
				fmt.Fprintf(g.stdout, "forgot %s\n", args[0])
			} else {
				fmt.Fprintf(g.stdout, "%s was not recorded in %s\n", args[0], e.HostsPath())
			}
			return nil
		},
	}
}

func newTerminfoHostListCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Show the machines listed as having xterm-rex",
		Long: `Print the names in terminfo-hosts, one a line, oldest first. ssh compares each one, as a whole and
case aside, with the destination it resolves; a machine reached by several names needs each.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e := terminfo.FromOS()
			hosts := e.ListedHosts()
			if asJSON {
				return printJSON(g.stdout, map[string]any{"file": e.HostsPath(), "hosts": hosts})
			}
			if len(hosts) == 0 {
				fmt.Fprintf(g.stdout, "no hosts are recorded in %s\n", e.HostsPath())
			}
			for _, h := range hosts {
				fmt.Fprintln(g.stdout, h)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the list as JSON")
	return c
}
