// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bbotella/NemoTerminal/internal/tui"
	"github.com/bbotella/NemoTerminal/internal/tui/state"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// attachUI opens the terminal UI on a session (TUI-OPEN-001).
func attachUI(cmd *cobra.Command, g *globals, sess string) error {
	in, out := os.Stdin, os.Stdout
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return exitErr(exitUsage, errors.New("nemo attach needs a terminal; use -b to relay one pane"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.appClient = true
	// What the UI kept of its last run on this server (TUI-STATE-002).
	server := uiServerKey(g)
	statePath := state.Path(defaultStateDir(), server)
	saved := state.Load(statePath, server)
	if saved.Token != "" && !processAlive(saved.PID) {
		g.resumeToken = saved.Token
	}
	c, err := g.dial(ctx, true)
	g.resumeToken = ""
	if err != nil {
		return err
	}
	dctx, dcancel := context.WithTimeout(ctx, g.timeout)
	sid, err := uiSession(dctx, c, sess, saved.Session)
	if err == nil {
		err = attach(dctx, c, sid)
	}
	if err == nil {
		err = refuseNesting(dctx, c, sid, env("BLOCK"))
	}
	dcancel()
	if err != nil {
		c.Close()
		return err
	}
	w, h, err := term.GetSize(int(out.Fd()))
	if err != nil {
		c.Close()
		return err
	}
	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		c.Close()
		return err
	}
	defer term.Restore(int(in.Fd()), old)

	resize := make(chan [2]int, 1)
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go func() {
		for range winch {
			if w, h, err := term.GetSize(int(out.Fd())); err == nil {
				select {
				case <-resize:
				default:
				}
				resize <- [2]int{w, h}
			}
		}
	}()
	// A hang-up or termination request detaches cleanly (TUI-OPEN-002).
	stop := make(chan struct{})
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hup)
	go func() {
		if _, ok := <-hup; ok {
			close(stop)
		}
	}()
	err = tui.Run(ctx, tui.Options{Conn: c, SessionID: sid, In: in, Out: out, Width: w, Height: h,
		Resize: resize, Stop: stop, Env: os.Environ(), Timeout: g.timeout, Sidebar: true,
		ConfigPath: clientConfigPath(), StatePath: statePath, State: &saved})
	term.Restore(int(in.Fd()), old)
	if errors.Is(err, tui.ErrSessionEnded) {
		fmt.Fprintln(cmd.OutOrStdout(), "[the session ended]")
		return nil
	}
	return err
}

// uiSession picks the session to show: the one asked for (flag, then
// NEMO_SESSION or REX_SESSION), else last, the one shown last while the
// server still has it (TUI-STATE-001), else the server's default, else
// the first; with none on the server it makes one (TUI-OPEN-001).
func uiSession(ctx context.Context, c *clientcore.Conn, flag, last string) (string, error) {
	if flag == "" {
		flag = env("SESSION")
	}
	if flag != "" {
		return resolveSession(ctx, c, flag)
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := c.Call(ctx, "session.list", nil, &list); err != nil {
		return "", err
	}
	if len(list.Sessions) == 0 {
		// The default template, when there is one that needs no argument
		// (TUI-TPL-002); a client.lua with a mistake is left for the UI to
		// report.
		if all, err := templates(ctx, c); err == nil {
			if t, ok := clientcore.FindTemplate(all, tui.DefaultTemplate); ok && len(t.Missing(nil)) == 0 {
				if e, err := t.Expand(nil); err == nil {
					return clientcore.CreateSession(ctx, c, e, "")
				}
			}
		}
		var out struct {
			SessionID string `json:"session_id"`
		}
		layout := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{}}}
		err := c.Call(ctx, "session.create", map[string]any{"initial_windows": []any{map[string]any{"layout": layout}}}, &out)
		return out.SessionID, err
	}
	for _, s := range list.Sessions {
		if last != "" && s.SessionID == last {
			return last, nil
		}
	}
	if sid, err := resolveSession(ctx, c, ""); err == nil {
		return sid, nil
	}
	return list.Sessions[0].SessionID, nil
}

// refuseNesting fails when this terminal is itself one of the session's
// panes, which the UI would show inside itself (TUI-OPEN-004). Block IDs
// are unique, so finding it in the session means this very server. c must
// be attached to the session.
func refuseNesting(ctx context.Context, c *clientcore.Conn, sid, own string) error {
	if own == "" {
		return nil
	}
	var bl struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
			Label   string `json:"label"`
		} `json:"blocks"`
	}
	if err := c.Call(ctx, "session.list_blocks", map[string]string{"session_id": sid}, &bl); err != nil {
		return err
	}
	for _, b := range bl.Blocks {
		if b.BlockID == own {
			name := b.BlockID
			if b.Label != "" {
				name = fmt.Sprintf("%q (%s)", b.Label, b.BlockID)
			}
			return exitErr(exitUsage, fmt.Errorf("this terminal is pane %s of that session; opening it here would show the session inside itself", name))
		}
	}
	return nil
}

// uiServerKey names the server the UI connects to, for its state file:
// the host label given, else the address.
func uiServerKey(g *globals) string {
	if s := g.serverValue(); isLabel(s) && g.resolved == nil {
		return "label:" + s
	}
	ep, _, err := g.endpoint()
	if err != nil {
		return g.serverValue()
	}
	return ep.String()
}

// processAlive reports whether a process pid runs; 0 is none.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
