// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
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
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if runtime.GOOS != "darwin" {
				return fmt.Errorf("nemo ghostty needs Ghostty's AppleScript support, which is macOS only")
			}
			return runGhostty(cmd, g, sess, once)
		},
	}
	c.Flags().StringVarP(&sess, "session", "s", "", "show session SESSION")
	c.Flags().BoolVar(&once, "once", false, "mirror the current layout and exit instead of following changes")
	return c
}

func runGhostty(cmd *cobra.Command, g *globals, sessFlag string, once bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
	gh := ghostty.Ghostty{S: ghostty.OSAScript{}}
	vctx, vcancel := context.WithTimeout(ctx, g.timeout)
	_, err = gh.Version(vctx)
	vcancel()
	if err != nil {
		return fmt.Errorf("cannot script Ghostty (is Ghostty 1.4+ installed, and automation allowed in System Settings > Privacy & Security > Automation?): %w", err)
	}
	b := &ghostty.Bridge{G: gh, Attach: func(blockID string) ghostty.Surface {
		return ghostty.Surface{Command: []string{self, "-S", ep.String(), "attach", "-s", sid, "-b", blockID}}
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
				var raw json.RawMessage
				vctx, vcancel := context.WithTimeout(ctx, g.timeout)
				raw, err := c.CallRaw(vctx, "session.view", map[string]string{"session_id": sid})
				vcancel()
				if err != nil {
					return err
				}
				if err := sync(raw); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "nemo ghostty:", err)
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
