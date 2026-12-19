// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/bbotella/NemoTerminal/internal/ghostty"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
)

// newGhosttyCmd mirrors a session in Ghostty (feature 014).
func newGhosttyCmd(g *globals) *cobra.Command {
	var sess string
	var once bool
	c := &cobra.Command{
		Use:   "ghostty",
		Short: "Show a session in Ghostty: tabs for windows, splits for panes",
		Args:  cobra.NoArgs,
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

// runGhostty mirrors a session through scripter until ctx ends, the session
// is destroyed or the connection closes; with once it mirrors once and
// returns (GHOSTTY-FOLLOW-001). Sync errors while following go to errw.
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
	b := &ghostty.Bridge{G: gh, Attach: func(blockID string) ghostty.Surface {
		return ghostty.Surface{Command: []string{self, "-S", ep.String(), "attach", "-s", sid, "-b", blockID}}
	}, Size: func(ctx context.Context, blockID string) (ghostty.Size, error) {
		// GHOSTTY-RATIO-001: the server's view of each surface's size.
		var sz ghostty.Size
		err := c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": blockID, "method": "size"}, &sz)
		return sz, err
	}}
	sync := func(raw json.RawMessage) error {
		v, err := ghostty.ParseView(raw)
		if err != nil {
			return err
		}
		sctx, scancel := context.WithTimeout(ctx, g.timeout)
		defer scancel()
		return b.Sync(sctx, v)
	}
	var att struct {
		View json.RawMessage `json:"view"`
	}
	actx, acancel := context.WithTimeout(ctx, g.timeout)
	err = c.Call(actx, "session.attach", map[string]string{"session_id": sid}, &att)
	acancel()
	if err != nil {
		return err
	}
	if err := sync(att.View); err != nil || once {
		return err
	}
	// Follow: every revision change re-reads the view (GHOSTTY-FOLLOW-001).
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-c.Events():
			if !ok {
				return fmt.Errorf("connection to the server closed")
			}
			switch eventType(ev) {
			case "session_destroyed":
				return nil
			case "session_view_changed":
				vctx, vcancel := context.WithTimeout(ctx, g.timeout)
				raw, err := c.CallRaw(vctx, "session.view", map[string]string{"session_id": sid})
				vcancel()
				var pe *proto.Error
				if errors.As(err, &pe) && pe.Code == "session_not_found" {
					// Destroyed: its view changes can come before
					// session_destroyed.
					return nil
				}
				if err != nil {
					return err
				}
				if err := sync(raw); err != nil {
					fmt.Fprintln(errw, "nemo ghostty:", err)
				}
			}
		}
	}
}

// eventType returns a session event's type, or a server event's.
func eventType(ev clientcore.Event) string {
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Payload, &e) != nil {
		return ""
	}
	if e.Type == "session_event" {
		return e.Payload.Event.Type
	}
	return e.Type
}
