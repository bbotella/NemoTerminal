// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/bbotella/NemoTerminal/pkg/localipc"
	"github.com/spf13/cobra"
)

// These are the remote half of SSH when either end uses named pipes.
// Never follow an inherited SERVER, a host label, a path or a network URL.
func newStdioCommand(g *globals, status bool) *cobra.Command {
	c := &cobra.Command{Use: "dial-stdio", Short: "Bridge this account's server over standard I/O", Args: cobra.NoArgs}
	if status {
		c.Use = "autostart-status"
		c.Short = "Report this account's local server, starting it when permitted"
	}
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		ep := defaultEndpoint()
		if g.server != "" && g.server != ep.String() {
			return usageErr("this command accepts only the default local server")
		}
		mayStart := g.autostart
		switch env("AUTOSTART") {
		case "", "1", "t", "T", "true", "True", "TRUE":
		default:
			mayStart = false
		}
		if status {
			return g.localStatus(cmd.Context(), cmd.OutOrStdout(), mayStart)
		}
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		conn, err := localipc.Dial(ctx, ep.Address)
		if err != nil && mayStart {
			if err := g.localStatus(ctx, io.Discard, true); err != nil {
				return err
			}
			conn, err = localipc.Dial(ctx, ep.Address)
		}
		if err != nil {
			return &unreachable{fmt.Errorf("opening the local server: %w", err)}
		}
		// The timeout is for startup only. A terminal may stay attached for days.
		cancel()
		return relayStdio(cmd.Context(), conn, cmd.InOrStdin(), cmd.OutOrStdout())
	}
	return c
}

// Use the existing startup path, including its race checks, environment
// filtering, and normal JSON status. Keep startup output off a data stream.
func (g *globals) localStatus(ctx context.Context, w io.Writer, start bool) error {
	local := *g
	local.server = defaultEndpoint().String()
	local.resolved = nil
	local.stdout = w
	var c *cobra.Command
	if start {
		c = newServerStartCmd(&local)
	} else {
		c = newServerStatusCmd(&local)
	}
	c.SetOut(w)
	c.SetErr(g.stderr)
	c.SetContext(ctx)
	c.Flags().String("server", local.server, "local endpoint")
	if err := c.Flags().Set("json", "true"); err != nil {
		return err
	}
	return c.RunE(c, nil)
}

func relayStdio(ctx context.Context, c net.Conn, in io.Reader, out io.Writer) error {
	defer c.Close()
	done := make(chan error, 2)
	// A closed SSH stream must release the local pipe even if there is no
	// more output. If the server exits first, return without waiting on stdin.
	go func() { _, e := io.Copy(c, in); done <- e }()
	go func() { _, e := io.Copy(out, c); done <- e }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	}
}
