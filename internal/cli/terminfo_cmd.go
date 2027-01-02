// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/bbotella/NemoTerminal/internal/terminfo"
	"github.com/spf13/cobra"
)

// newTerminfoCmd manages nemo's terminal type (feature 018).
func newTerminfoCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "terminfo",
		Short: "Install and inspect nemo's terminal type",
		Long: `nemo ships a terminfo entry named xterm-rex that lists what its panes can do.

Panes are given that name only when this account has the compiled entry plus nemo's ssh guard,
which keeps the name away from hosts that would not understand it; otherwise they are given
xterm-256color. NEMO_TERM (or REX_TERM) in the server's environment overrides the choice. Prepare an
account with "nemo terminfo setup"; "nemo terminfo status" explains what a new server would pick.`,
	}
	cmd.AddCommand(newTerminfoStatusCmd(g), newTerminfoSetupCmd(g), newTerminfoRemoveCmd(g), newTerminfoShowCmd(g), newTerminfoHostCmd(g))
	return cmd
}

func newTerminfoStatusCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Explain which TERM a new pane would get",
		Long: `Explain which TERM a server started from this shell would give new panes, list what it looked at
to decide (the entry, the ssh client, the guard, the Include line and the recorded hosts) and, when
the account is not ready, name the command that fixes it.

NEMO_TERM or REX_TERM set to a terminal type overrides the decision for every pane; "auto" or an
empty value keeps the automatic rule, so NEMO_TERM=xterm-256color turns xterm-rex off.

This only reads. ssh is asked, through -G, which settings it would resolve, and never connects
anywhere. A running server made its choice when it started, from its own environment.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rep := terminfo.Status(terminfo.FromOS())
			if asJSON {
				return printJSON(g.stdout, rep)
			}
			printTerminfoStatus(g.stdout, rep)
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	return c
}

func printTerminfoStatus(w io.Writer, r terminfo.Report) {
	fmt.Fprintf(w, "term: %s (%s)\n", r.AutoTerm, r.AutoReason)
	switch {
	case r.EntryOwner == "other":
		fmt.Fprintf(w, "entry: %s, a different %s that nemo did not write (probably the reference Rex's)\n", r.Entry, terminfo.Name)
		fmt.Fprintf(w, "entry: programs started with TERM=%s use it; nemo leaves it alone and gives its panes %s\n", terminfo.Name, terminfo.Fallback)
	case r.Entry != "":
		fmt.Fprintf(w, "entry: %s\n", r.Entry)
	default:
		fmt.Fprintf(w, "entry: no %s here\n", terminfo.Name)
		for _, d := range r.Searched {
			fmt.Fprintf(w, "searched: %s\n", d)
		}
	}
	if r.SSHClient == "" {
		fmt.Fprintln(w, "ssh: none on PATH, so no other host can be reached with the name")
	} else {
		fmt.Fprintf(w, "ssh: %s (%s)\n", r.SSHClient, r.SSHVersion)
	}
	fmt.Fprintf(w, "guard: %s is %s\n", r.GuardFile, r.GuardFileState)
	switch r.IncludeLine {
	case terminfo.StAlreadyFirst:
		fmt.Fprintf(w, "include: first in %s\n", r.IncludeFile)
	case terminfo.StNotFirst:
		fmt.Fprintf(w, "include: in %s, below other settings that ssh reads first\n", r.IncludeFile)
	default:
		fmt.Fprintf(w, "include: not in %s\n", r.IncludeFile)
	}
	if len(r.Hosts) == 0 {
		fmt.Fprintf(w, "hosts: none listed in %s\n", r.HostsFile)
	} else {
		fmt.Fprintf(w, "hosts: %d listed in %s\n", len(r.Hosts), r.HostsFile)
	}
	switch {
	case r.Guard == terminfo.GuardNoClient:
		fmt.Fprintln(w, "downgrade: not needed without an ssh client")
	case r.DowngradeInEffect:
		fmt.Fprintf(w, "downgrade: in effect, hosts lacking the entry are told %s\n", terminfo.Fallback)
	case r.GuardWorksAlone:
		fmt.Fprintln(w, "downgrade: not in effect; the guard works on its own, so a setting read before it wins")
	default:
		fmt.Fprintf(w, "downgrade: not in effect (%s)\n", r.GuardDetail)
	}
	if r.ModeVar != "" && r.Mode != "auto" {
		fmt.Fprintf(w, "%s: %s (every new pane gets it, whatever the lines above say)\n", r.ModeVar, r.Term)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, r.Conclusion)
	if r.Fix != "" {
		fmt.Fprintf(w, "Fix it with: %s\n", r.Fix)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "This is the choice of a server started from this shell. A server that is already running chose")
	fmt.Fprintln(w, "when it started, from its own environment; restart it to pick up changes.")
	if os.Getenv("NEMO_BLOCK") != "" || os.Getenv("REX_BLOCK") != "" {
		fmt.Fprintf(w, "This shell runs in a pane, which was given TERM=%s.\n", os.Getenv("TERM"))
	}
}

func newTerminfoSetupCmd(g *globals) *cobra.Command {
	var o terminfo.SetupOptions
	var asJSON bool
	c := &cobra.Command{
		Use:   "setup",
		Short: "Install the xterm-rex entry and the ssh guard",
		Long: `Compile xterm-rex with tic into ~/.terminfo, write nemo's ssh guard to its configuration directory
(~/.config/nemo/ssh_config) and make ~/.ssh/config read it, through an Include line placed first in
that file. With the guard, ssh tells every host not listed as having the entry that the terminal is
xterm-256color. Finally ssh is asked, with -G and without connecting, what it would send now; the
command fails when the guard does not hold.

With an ssh older than OpenSSH 7.8, which rejects the SetEnv keyword the guard relies on, only the
compiled entry is written and the command fails. A second run repairs whatever is missing.

Servers started afterwards give new panes xterm-rex, provided entry and guard are both there.
--entry-only writes just the compiled entry and does not touch ssh, for tools that want to ask the
user before they edit ssh settings.

An xterm-rex in ~/.terminfo that nemo did not compile (the reference Rex installs one under the same
name) is left where it is, and the rest of the setup still runs; panes then get xterm-256color,
because that entry promises features nemo's panes lack. --force replaces it after saving each of its
files as FILE.orig, which "nemo terminfo remove" puts back.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if runtime.GOOS == "windows" {
				return fmt.Errorf("terminfo setup is not available on Windows")
			}
			res, err := terminfo.Setup(terminfo.FromOS(), o)
			return reportTerminfo(g, res, err, asJSON)
		},
	}
	f := c.Flags()
	f.BoolVar(&o.EntryOnly, "entry-only", false, "write just the compiled entry; panes keep xterm-256color until a guard exists")
	f.BoolVar(&o.DryRun, "dry-run", false, "say what would change and write nothing")
	f.BoolVar(&o.Force, "force", false, "replace an xterm-rex nemo did not write, keeping a copy of it as FILE.orig")
	f.BoolVar(&asJSON, "json", false, "print what was done as JSON")
	return c
}

func newTerminfoRemoveCmd(g *globals) *cobra.Command {
	var dryRun, asJSON bool
	c := &cobra.Command{
		Use:   "remove",
		Short: "Remove the ssh guard and keep the entry",
		Long: `Delete the guard file, and the Include line setup wrote into ~/.ssh/config. ssh then forwards
the TERM of the shell again, and servers started afterwards give new panes xterm-256color.

The compiled entry stays in ~/.terminfo, because shells that already run with TERM=xterm-rex
still need it; delete those files yourself if you want them gone. Where "setup --force" replaced
another program's xterm-rex, the copy it saved as FILE.orig is put back instead, unless that file
has been replaced again since.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := terminfo.Remove(terminfo.FromOS(), dryRun)
			return reportTerminfo(g, res, err, asJSON)
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "say what would change and write nothing")
	c.Flags().BoolVar(&asJSON, "json", false, "print what was done as JSON")
	return c
}

func newTerminfoShowCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the entry's terminfo source",
		Long: `Print the terminfo source of xterm-rex. On a machine without nemo, feed this output to "tic -x -"
to compile it there.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(g.stdout, terminfo.Source())
			return err
		},
	}
}

// reportTerminfo prints what setup or remove did, then fails with err.
func reportTerminfo(g *globals, res *terminfo.Result, err error, asJSON bool) error {
	var se *terminfo.SetupError
	if err != nil && !errors.As(err, &se) && (res == nil || res.Entry == nil && res.Guard == nil) {
		return err
	}
	if asJSON {
		if perr := printJSON(g.stdout, res); perr != nil {
			return perr
		}
		return err
	}
	w := g.stdout
	if res.DryRun {
		fmt.Fprintln(w, "dry run: no file is written")
	}
	if e := res.Entry; e != nil {
		for _, p := range e.Saved {
			if res.DryRun {
				fmt.Fprintf(w, "would save the other entry as %s\n", p)
			} else {
				fmt.Fprintf(w, "saved the other entry as %s, for remove to put back\n", p)
			}
		}
		switch e.Status {
		case terminfo.StOtherKept:
			for _, p := range e.Kept {
				fmt.Fprintf(w, "kept %s: a different %s that nemo did not write (probably the reference Rex's)\n", p, terminfo.Name)
			}
			fmt.Fprintf(w, "programs started with TERM=%s use that entry, so nemo gives its panes %s; --force replaces it\n", terminfo.Name, terminfo.Fallback)
		case terminfo.StAlreadyInstalled:
			fmt.Fprintf(w, "%s in %s is up to date\n", terminfo.Name, e.Directory)
		case terminfo.StWouldInstall:
			fmt.Fprintf(w, "would install %s in %s\n", terminfo.Name, e.Directory)
		default:
			fmt.Fprintf(w, "installed %s in %s\n", terminfo.Name, e.Directory)
		}
	}
	inc := res.Include
	if res.Entry == nil && inc != nil { // remove: the Include line goes first
		if inc.Status == terminfo.StRemoved {
			fmt.Fprintf(w, "took the Include line out of %s\n", inc.ConfigFile)
		} else {
			fmt.Fprintf(w, "%s has no Include line for the guard\n", inc.ConfigFile)
		}
		inc = nil
	}
	if s := res.Guard; s != nil {
		switch s.Status {
		case terminfo.StAlreadyCurrent:
			fmt.Fprintf(w, "the ssh guard %s is up to date\n", s.Path)
		case terminfo.StWritten:
			fmt.Fprintf(w, "wrote the ssh guard %s\n", s.Path)
		case terminfo.StRemoved:
			fmt.Fprintf(w, "deleted the ssh guard %s\n", s.Path)
		default:
			fmt.Fprintf(w, "no ssh guard at %s\n", s.Path)
		}
	}
	if inc != nil {
		switch inc.Status {
		case terminfo.StAlreadyFirst:
			fmt.Fprintf(w, "the Include line already comes first in %s\n", inc.ConfigFile)
		case terminfo.StNotFirst:
			fmt.Fprintf(w, "%s has the Include line below other settings; put it first, because the first SetEnv ssh reads is the one it uses\n", inc.ConfigFile)
		default:
			fmt.Fprintf(w, "put the Include line first in %s\n", inc.ConfigFile)
		}
	}
	if res.Entry == nil && res.Guard != nil {
		o := res.Original
		if o != nil {
			for _, p := range o.Restored {
				fmt.Fprintf(w, "put back the entry setup --force had replaced: %s\n", p)
			}
			for _, p := range o.Deleted {
				fmt.Fprintf(w, "deleted %s, which nemo had added next to it\n", p)
			}
			for _, p := range o.Left {
				fmt.Fprintf(w, "left %s alone: the file it was saved from has been replaced since\n", p)
			}
		}
		if o == nil || len(o.Restored) == 0 {
			fmt.Fprintf(w, "kept the %s entry, which running shells may still use\n", terminfo.Name)
		}
	}
	if v := res.Verification; v != nil && v.DowngradeInEffect {
		fmt.Fprintln(w, v.Message)
	}
	return err
}
