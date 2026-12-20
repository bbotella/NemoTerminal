// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/bbotella/NemoTerminal/internal/ghostty"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// newGhosttyCmd mirrors a session in Ghostty (feature 014).
func newGhosttyCmd(g *globals) *cobra.Command {
	var sess string
	var once bool
	c := &cobra.Command{
		Use:   "ghostty",
		Short: "Show a session in Ghostty: tabs for windows, splits for panes",
		Long: `Mirror a session into Ghostty: each window becomes a tab and each pane a
split running nemo attach -b, kept in step with the layout and focus until
the session is destroyed or the command is interrupted. If its link to the
server is lost it says so and dials again, leaving Ghostty as it is
meanwhile. macOS only, through Ghostty's AppleScript support.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if runtime.GOOS != "darwin" {
				return fmt.Errorf("nemo ghostty needs Ghostty's AppleScript support, which is macOS only")
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runGhostty(ctx, cmd.ErrOrStderr(), g, sess, once, ghostty.OSAScript{})
		},
	}
	c.Flags().StringVarP(&sess, "session", "s", "", "show session SESSION")
	c.Flags().BoolVar(&once, "once", false, "mirror the current layout and exit instead of following changes")
	c.AddCommand(newGhosttyConfigCmd())
	return c
}

// runGhostty mirrors a session through scripter until ctx ends or the
// session is destroyed, reconnecting when the connection drops; with
// once it mirrors once and returns (GHOSTTY-FOLLOW-001,
// GHOSTTY-FOLLOW-002). Sync errors while following go to errw.
func runGhostty(ctx context.Context, errw io.Writer, g *globals, sessFlag string, once bool, scripter ghostty.Scripter) error {
	rctx, cancel := context.WithTimeout(ctx, g.timeout)
	c, err := g.dial(rctx, true)
	if err != nil {
		cancel()
		return err
	}
	defer c.Close()
	sid, err := resolveSession(rctx, c, sessFlag)
	if err != nil {
		cancel()
		return err
	}
	cancel()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ep, _, err := g.endpoint()
	if err != nil {
		return err
	}
	gh := ghostty.Ghostty{S: scripter}
	vctx, vcancel := context.WithTimeout(ctx, g.timeout)
	_, err = gh.Version(vctx)
	vcancel()
	if err != nil {
		return fmt.Errorf("cannot script Ghostty (is Ghostty 1.4+ installed, and automation allowed in System Settings > Privacy & Security > Automation?): %w", err)
	}
	// The follower attaches, reads the view on every change, and comes
	// back with the reconnect token when the connection drops
	// (GHOSTTY-FOLLOW-002); it owns c from here.
	f, err := clientcore.Follow(ctx, c, sid, clientcore.FollowOptions{Timeout: g.timeout})
	if err != nil {
		return err
	}
	defer f.Close()
	b := &ghostty.Bridge{G: gh, Attach: func(blockID string) ghostty.Surface {
		return ghostty.Surface{Command: []string{self, "-S", ep.String(), "attach", "-s", sid, "-b", blockID}}
	}, Size: func(ctx context.Context, blockID string) (ghostty.Size, error) {
		// GHOSTTY-RATIO-001: the server's view of each surface's size.
		var sz ghostty.Size
		c := f.State().Conn
		if c == nil {
			return sz, errors.New("reconnecting to the server")
		}
		err := c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": blockID, "method": "size"}, &sz)
		return sz, err
	}}
	sync := func(v *clientcore.View) error {
		if v == nil {
			return nil
		}
		sctx, scancel := context.WithTimeout(ctx, g.timeout)
		defer scancel()
		return b.Sync(sctx, *v)
	}
	st := f.State()
	if err := sync(st.View); err != nil || once {
		return err
	}
	// Follow: every new view is mirrored (GHOSTTY-FOLLOW-001). Updates
	// keeps only the latest state, so a reconnect is told by the epoch,
	// which goes up on each one, even when Reconnecting went unseen.
	last, lost, epoch := st.View, false, st.Epoch
	for st := range f.Updates() {
		switch st.Status {
		case clientcore.Ended:
			if st.Err == nil || errors.Is(st.Err, clientcore.ErrSessionGone) || ctx.Err() != nil {
				return nil
			}
			return st.Err
		case clientcore.Reconnecting:
			if !lost {
				fmt.Fprintf(errw, "nemo ghostty: %v; reconnecting\n", st.Err)
				lost = true
			}
		case clientcore.Following:
			if st.Epoch != epoch {
				if !lost {
					fmt.Fprintln(errw, "nemo ghostty: the connection dropped; reconnecting")
				}
				fmt.Fprintln(errw, "nemo ghostty: reconnected")
				epoch = st.Epoch
			}
			lost = false
			if st.View != last {
				last = st.View
				if err := sync(st.View); err != nil {
					fmt.Fprintln(errw, "nemo ghostty:", err)
				}
			}
		}
	}
	return nil
}
