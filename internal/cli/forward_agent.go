// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

func newForwardAgentCmd(g *globals) *cobra.Command {
	var agent, session string
	cmd := &cobra.Command{
		Use:   "ssh-agent",
		Short: "Let a session's terminals sign with the agent on this side",
		Long: `Let the programs in a session's terminals use the SSH agent of this machine,
much as ssh -A does for one login.

Every nemo terminal has a private SSH_AUTH_SOCK link. Normally it leads to the
agent of the server's machine. While this command runs it leads to the agent
here instead, for every terminal of the session, those already open included;
when it stops they go back to the server's agent. A terminal whose window moves
to another session follows that session's agent.

A session has one agent forward at a time: starting another replaces the one
it had. The agent is the socket SSH_AUTH_SOCK names here, or the one given
with --agent. Like nemo forward new, the command stays in the foreground until
interrupted, reconnects after a drop, and a run started after one was killed
takes its tunnel over.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p := agent
			if p == "" {
				p = os.Getenv("SSH_AUTH_SOCK")
			}
			if p == "" {
				return usageErr("no SSH agent to forward: SSH_AUTH_SOCK is not set; start an agent or give --agent")
			}
			abs, err := filepath.Abs(p)
			if err != nil {
				return err
			}
			f := &fwdSpec{remote: true, agent: true, connectPath: abs, typed: p}
			g.clientLabel = hostLabel()
			return runForwards(cmd.Context(), g, session, []*fwdSpec{f}, nil)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&agent, "agent", "", "lend the agent at socket `PATH` rather than SSH_AUTH_SOCK's")
	fl.StringVarP(&session, "session", "s", "", "lend it to the terminals of session `SESSION`")
	return cmd
}

// replaceAgent closes the agent tunnels the session has, since it can
// hold only one (FWD-CLI-AGENT-002).
func (fw *forwarder) replaceAgent(ctx context.Context, tunnels []tunnelState) {
	for _, t := range tunnels {
		if !t.Info.SSHAgent || t.Flavor != "com.superlogical.tunnel.listen" {
			continue
		}
		if err := fw.c.Call(ctx, "block.close", map[string]any{"session_id": fw.sid, "block_id": t.BlockID}, nil); err != nil {
			continue
		}
		fw.log.warn("replaced the SSH agent forward the session already had", "block", t.BlockID, "client", t.clientLabel, "state", t.state)
	}
}
