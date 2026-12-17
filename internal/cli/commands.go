// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
)

const shellFlavor = "com.superlogical.terminal.shell"

// run is the common body of a command: connect, act, close.
func (g *globals) run(cmd *cobra.Command, start bool, fn func(ctx context.Context, c *clientcore.Conn) error) error {
	ctx, cancel := g.ctx(cmd.Context())
	defer cancel()
	c, err := g.dial(ctx, start)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(ctx, c)
}

func table(w io.Writer, header string, rows [][]string) {
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, header)
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = safe(c)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	tw.Flush()
	// Rows carry no trailing blanks.
	for _, line := range strings.SplitAfter(b.String(), "\n") {
		if line == "" {
			continue
		}
		io.WriteString(w, strings.TrimRight(line, " \n")+"\n")
	}
}

// ---- version / whoami -------------------------------------------------------

func newVersionCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use: "version", Short: "Print version information", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "nemo %s\ncommit: %s\n", Version, Commit)
			if BuiltAt != "" {
				fmt.Fprintf(w, "built: %s\n", BuiltAt)
			}
			fmt.Fprintf(w, "api: revision %d (supports 0 to %d)\n", proto.APIRevision, proto.APIRevision)
			return nil
		},
	}
}

func newServerStatusCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "status", Short: "Show the server's status", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				return printStatus(ctx, cmd, c, asJSON, false)
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

func newWhoamiCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "whoami", Short: "Show who and where you are", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				return printStatus(ctx, cmd, c, asJSON, true)
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

func printStatus(ctx context.Context, cmd *cobra.Command, c *clientcore.Conn, asJSON, who bool) error {
	var whoami struct {
		Principal struct {
			Display   string `json:"display"`
			Transport string `json:"transport"`
		} `json:"principal"`
		Account string `json:"account"`
	}
	var status map[string]any
	var version map[string]any
	var whoRaw json.RawMessage
	var err error
	if whoRaw, err = c.CallRaw(ctx, "server.whoami", nil); err != nil {
		return err
	}
	_ = json.Unmarshal(whoRaw, &whoami)
	if err := c.Call(ctx, "server.status", nil, &status); err != nil {
		return err
	}
	_ = c.Call(ctx, "server.version", nil, &version)
	if asJSON {
		out := map[string]any{}
		var who map[string]any
		_ = json.Unmarshal(whoRaw, &who)
		for k, v := range who {
			out[k] = v
		}
		for k, v := range status {
			out[k] = v
		}
		if version != nil {
			out["rex_version"] = version["rex_version"]
		}
		ep, _, _ := globalsFrom(cmd).endpoint()
		out["endpoint"] = ep.String()
		return printJSON(cmd.OutOrStdout(), out)
	}
	w := cmd.OutOrStdout()
	if who {
		fmt.Fprintf(w, "you: %s over %s, acting as %s\n", whoami.Principal.Display, whoami.Principal.Transport, whoami.Account)
	} else {
		fmt.Fprintf(w, "you: %s over %s\n", whoami.Principal.Display, whoami.Principal.Transport)
	}
	ep, _, _ := globalsFrom(cmd).endpoint()
	fmt.Fprintf(w, "endpoint: %s\n", ep)
	if ls, ok := status["listeners"].([]any); ok {
		for _, l := range ls {
			m, _ := l.(map[string]any)
			prim := ""
			if p, _ := m["primary"].(bool); p {
				prim = ", primary"
			}
			fmt.Fprintf(w, "listener: %v (%v, %v%s)\n", m["endpoint"], m["transport"], m["admission"], prim)
		}
	}
	fmt.Fprintf(w, "pid: %v\ninstance: %v\nhost: %v\n", num(status["pid"]), status["instance_id"], status["host_id"])
	if t, err := time.Parse(time.RFC3339Nano, fmt.Sprint(status["started_at"])); err == nil {
		fmt.Fprintf(w, "started: %s\n", t.UTC().Format(time.RFC3339))
	}
	if version != nil {
		fmt.Fprintf(w, "version: %v\n", version["rex_version"])
	}
	fmt.Fprintf(w, "api: revision %v (supports 0 to %d)\n", num(status["api_revision"]), proto.APIRevision)
	fmt.Fprintf(w, "exit-empty: %v\nsessions: %v\ntailscale: disabled\n", status["exit_empty"], num(status["session_count"]))
	if who {
		sess, win, blk := "-", "-", "-"
		if b := env("BLOCK"); b != "" {
			if t, err := resolveBlock(ctx, c, "", b); err == nil {
				sess, win, blk = t.SessionID, t.WindowID, t.BlockID
			}
		}
		fmt.Fprintf(w, "session: %s\nwindow: %s\nblock: %s\n", sess, win, blk)
	}
	return nil
}

func num(v any) string {
	if f, ok := v.(float64); ok {
		return fmt.Sprintf("%.0f", f)
	}
	return fmt.Sprint(v)
}

// globalsFrom recovers the globals of a command tree.
func globalsFrom(cmd *cobra.Command) *globals {
	g := &globals{}
	g.server, _ = cmd.Flags().GetString("server")
	return g
}

// ---- sessions ---------------------------------------------------------------

func listSessions(cmd *cobra.Command, g *globals, asJSON bool) error {
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
		raw, err := c.CallRaw(ctx, "session.list", nil)
		if err != nil {
			return err
		}
		if asJSON {
			return printRaw(cmd.OutOrStdout(), raw)
		}
		var out struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
				Label     string `json:"label"`
			} `json:"sessions"`
		}
		_ = json.Unmarshal(raw, &out)
		var rows [][]string
		for _, s := range out.Sessions {
			rows = append(rows, []string{s.Label, shortID(s.SessionID)})
		}
		table(cmd.OutOrStdout(), "LABEL\tID", rows)
		return nil
	})
}

func newLsCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "ls", Short: "List sessions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Like every command, ls starts the default server or fails
			// with exit 4 (CLI-CONN-001).
			return listSessions(cmd, g, asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

// terminalLaunch are the shared flags that start a program.
type terminalLaunch struct {
	cwd      string
	keepOpen bool
	env      []string
	label    string
	focus    bool
}

func (t *terminalLaunch) flags(c *cobra.Command) {
	c.Flags().StringVarP(&t.cwd, "cwd", "c", "", "start in directory DIR")
	c.Flags().BoolVar(&t.keepOpen, "keep-open", false, "keep the pane open after the program exits")
	c.Flags().StringArrayVar(&t.env, "env", nil, "pass NAME or NAME=VALUE to the program (repeatable)")
	c.Flags().StringVar(&t.label, "label", "", "label the new pane")
	c.Flags().BoolVar(&t.focus, "focus", true, "focus the new pane")
}

func (t *terminalLaunch) block(argv []string) map[string]any {
	opts := map[string]any{}
	if len(argv) > 0 {
		opts["command"] = argv
	}
	if t.cwd != "" {
		if abs, err := absPath(t.cwd); err == nil {
			opts["cwd"] = abs
		}
	}
	if len(t.env) > 0 {
		m := map[string]string{}
		for _, e := range t.env {
			k, v, ok := strings.Cut(e, "=")
			if !ok {
				v = os.Getenv(k)
			}
			m[k] = v
		}
		opts["env"] = m
	}
	if t.keepOpen {
		opts["exit"] = map[string]any{"on_completion": false}
	}
	b := map[string]any{"flavor": shellFlavor, "options": opts}
	if t.label != "" {
		b["label"] = t.label
	}
	return b
}

func absPath(p string) (string, error) {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = home + p[1:]
	}
	if strings.HasPrefix(p, "/") {
		return p, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return wd + "/" + p, nil
}

func newNewCmd(g *globals) *cobra.Command {
	var asJSON bool
	var winLabel string
	var tl terminalLaunch
	c := &cobra.Command{
		Use: "new [LABEL] [-- COMMAND...]", Short: "Create a session",
		RunE: func(cmd *cobra.Command, args []string) error {
			label := ""
			argv := args
			if n := cmd.ArgsLenAtDash(); n >= 0 {
				if n > 0 {
					label = args[0]
				}
				argv = args[n:]
			} else if len(args) > 0 {
				label, argv = args[0], nil
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				var st map[string]any
				_ = c.Call(ctx, "server.status", nil, &st)
				first := map[string]any{"layout": map[string]any{"block": tl.block(argv)}}
				if winLabel != "" {
					first["window_label"] = winLabel // CLI-SESSION-NEW-001
				}
				raw, err := c.CallRaw(ctx, "session.create", map[string]any{
					"label":           label,
					"initial_windows": []any{first},
				})
				if err != nil {
					return err
				}
				if asJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(raw, &out)
				fmt.Fprintln(cmd.OutOrStdout(), out.SessionID)
				return nil
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().StringVar(&winLabel, "window", "", "label the first window LABEL")
	tl.flags(c)
	return c
}

func newKillCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use: "kill SESSION...", Short: "Destroy sessions and end their programs", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				return destroySessions(ctx, c, args)
			})
		},
	}
}

// destroySessions resolves every query before destroying anything, so a
// typo leaves all sessions alone; a session named twice goes once
// (CLI-KILL-001).
func destroySessions(ctx context.Context, c *clientcore.Conn, qs []string) error {
	var ids []string
	seen := map[string]bool{}
	for _, q := range qs {
		r, err := resolve(ctx, c, []string{"session"}, q, "")
		if err != nil {
			return err
		}
		if r.Status != "resolved" {
			return targetErr("session", q, r.Status)
		}
		if !seen[r.Target.SessionID] {
			seen[r.Target.SessionID] = true
			ids = append(ids, r.Target.SessionID)
		}
	}
	for _, id := range ids {
		if err := attach(ctx, c, id); err != nil {
			return err
		}
		if err := c.Call(ctx, "session.destroy", map[string]string{"session_id": id}, nil); err != nil {
			return err
		}
	}
	return nil
}

func newSessionCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "session", Short: "Manage sessions"}
	var lsJSON, inspJSON bool
	ls := &cobra.Command{Use: "ls", Short: "List sessions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return listSessions(cmd, g, lsJSON) }}
	ls.Flags().BoolVar(&lsJSON, "json", false, "write JSON")
	inspect := &cobra.Command{Use: "inspect [SESSION]", Short: "Show a session's windows and panes", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := ""
			if len(args) > 0 {
				q = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				sid, err := resolveSession(ctx, c, q)
				if err != nil {
					return err
				}
				if err := attach(ctx, c, sid); err != nil {
					return err
				}
				view, err := c.CallRaw(ctx, "session.view", map[string]string{"session_id": sid})
				if err != nil {
					return err
				}
				clients, err := c.CallRaw(ctx, "session.list_clients", map[string]string{"session_id": sid})
				if err != nil {
					return err
				}
				return printInspect(cmd.OutOrStdout(), view, clients, inspJSON, time.Now())
			})
		}}
	inspect.Flags().BoolVar(&inspJSON, "json", false, "write JSON")
	rename := &cobra.Command{Use: "rename [SESSION] LABEL", Short: "Rename a session", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, label := "", args[0] // one argument: the default session (CLI-RENAME-001)
			if len(args) == 2 {
				q, label = args[0], args[1]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				sid, err := resolveSession(ctx, c, q)
				if err != nil {
					return err
				}
				if err := attach(ctx, c, sid); err != nil {
					return err
				}
				return c.Call(ctx, "session.set_label", map[string]string{"session_id": sid, "label": label}, nil)
			})
		}}
	kill := newKillCmd(g)
	cmd.AddCommand(ls, inspect, rename, kill)
	return cmd
}

// ---- windows ----------------------------------------------------------------

func newWindowCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "window", Short: "Manage windows (tabs)"}
	var sess string
	cmd.PersistentFlags().StringVarP(&sess, "session", "s", "", "act on session SESSION")

	var newJSON bool
	var tl terminalLaunch
	newc := &cobra.Command{Use: "new [-s SESSION] [LABEL] [-- COMMAND...]", Short: "Open a window",
		RunE: func(cmd *cobra.Command, args []string) error {
			label, argv := splitLabel(cmd, args)
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				return newWindow(ctx, cmd, c, sess, label, argv, &tl, newJSON, false, false)
			})
		}}
	newc.Flags().BoolVar(&newJSON, "json", false, "write JSON")
	tl.flags(newc)

	var lsJSON bool
	ls := &cobra.Command{Use: "ls", Short: "List windows", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				sid, err := resolveSession(ctx, c, sess)
				if err != nil {
					return err
				}
				var view struct {
					View json.RawMessage `json:"view"`
				}
				if err := c.Call(ctx, "session.attach", map[string]string{"session_id": sid}, &view); err != nil {
					return err
				}
				if lsJSON {
					return printRaw(cmd.OutOrStdout(), view.View)
				}
				var v struct {
					Active  string `json:"active_window_id"`
					Windows []struct {
						ID     string `json:"window_id"`
						Label  string `json:"label"`
						Layers []struct {
							Blocks []any `json:"blocks"`
						} `json:"layers"`
					} `json:"windows"`
				}
				_ = json.Unmarshal(view.View, &v)
				var rows [][]string
				for i, w := range v.Windows {
					n := 0
					for _, l := range w.Layers {
						n += len(l.Blocks)
					}
					act := ""
					if w.ID == v.Active {
						act = "*"
					}
					rows = append(rows, []string{fmt.Sprint(i + 1), w.Label, shortID(w.ID), fmt.Sprint(n), act})
				}
				table(cmd.OutOrStdout(), "#\tLABEL\tID\tBLOCKS\tACTIVE", rows)
				return nil
			})
		}}
	ls.Flags().BoolVar(&lsJSON, "json", false, "write JSON")

	rename := &cobra.Command{Use: "rename [WINDOW] LABEL", Short: "Rename a window", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, label := "", args[0] // one argument: the default window (CLI-RENAME-001)
			if len(args) == 2 {
				q, label = args[0], args[1]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				t, err := resolveWindowDefault(ctx, c, sess, q)
				if err != nil {
					return err
				}
				if err := attach(ctx, c, t.SessionID); err != nil {
					return err
				}
				return c.Call(ctx, "session.set_window_label", map[string]string{"session_id": t.SessionID, "window_id": t.WindowID, "label": label}, nil)
			})
		}}
	closec := &cobra.Command{Use: "close WINDOW...", Short: "Close windows", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				// Every target is resolved before anything closes (CLI-CLOSE-001).
				var ts []*target
				for _, q := range args {
					r, err := resolve(ctx, c, []string{"window"}, q, sessionQuery(sess))
					if err != nil {
						return err
					}
					if r.Status != "resolved" {
						return targetErr("window", q, r.Status)
					}
					ts = append(ts, r.Target)
				}
				for _, t := range ts {
					if err := attach(ctx, c, t.SessionID); err != nil {
						return err
					}
					if err := c.Call(ctx, "session.close_window", map[string]string{"session_id": t.SessionID, "window_id": t.WindowID}, nil); err != nil {
						return err
					}
				}
				return nil
			})
		}}
	cmd.AddCommand(newc, ls, rename, closec)
	return cmd
}

func splitLabel(cmd *cobra.Command, args []string) (string, []string) {
	if n := cmd.ArgsLenAtDash(); n >= 0 {
		if n > 0 {
			return args[0], args[n:]
		}
		return "", args[n:]
	}
	if len(args) > 0 {
		return args[0], args[1:]
	}
	return "", nil
}

// newWindow opens a window and optionally waits for its program.
func newWindow(ctx context.Context, cmd *cobra.Command, c *clientcore.Conn, sess, label string, argv []string, tl *terminalLaunch, asJSON, wait, printBlock bool) error {
	sid, err := resolveSession(ctx, c, sess)
	if err != nil {
		return err
	}
	var st map[string]any
	_ = c.Call(ctx, "server.status", nil, &st)
	if err := attach(ctx, c, sid); err != nil {
		return err
	}
	req := map[string]any{"session_id": sid, "layout": map[string]any{"block": tl.block(argv)}, "focus": tl.focus}
	if label != "" {
		req["window_label"] = label
	}
	raw, err := c.CallRaw(ctx, "session.new_window", req)
	if err != nil {
		return err
	}
	if asJSON {
		if err := printRaw(cmd.OutOrStdout(), raw); err != nil {
			return err
		}
	}
	if !wait {
		if !asJSON {
			// window new prints the window, run prints the pane.
			var out struct {
				WindowID string   `json:"window_id"`
				BlockIDs []string `json:"block_ids"`
			}
			_ = json.Unmarshal(raw, &out)
			if printBlock && len(out.BlockIDs) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), out.BlockIDs[0])
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), out.WindowID)
			}
		}
		return nil
	}
	var out struct {
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(raw, &out)
	return waitExit(c, out.BlockIDs[0], 0)
}

// waitExit waits for a block's child_exited event and turns the exit status
// into the command's (run --wait, wait).
func waitExit(c *clientcore.Conn, blockID string, limit time.Duration) error {
	var timeout <-chan time.Time
	if limit > 0 {
		timeout = time.After(limit)
	}
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				return fmt.Errorf("connection closed while waiting")
			}
			code, done := exitFromEvent(ev.Payload, blockID)
			if done {
				if code != 0 {
					return exitErr(code, fmt.Errorf("exit status %d", code))
				}
				return nil
			}
		case <-timeout:
			return fmt.Errorf("wait timed out after %s: context deadline exceeded", limit)
		}
	}
}

func exitFromEvent(payload json.RawMessage, blockID string) (int, bool) {
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			Event struct {
				Type    string `json:"type"`
				Payload struct {
					BlockID string `json:"block_id"`
					Name    string `json:"name"`
					Payload struct {
						ExitCode int `json:"exit_code"`
					} `json:"payload"`
				} `json:"payload"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(payload, &ev) != nil || ev.Type != "session_event" {
		return 0, false
	}
	e := ev.Payload.Event
	if e.Payload.BlockID != blockID {
		return 0, false
	}
	switch {
	case e.Type == "block_event" && e.Payload.Name == "child_exited":
		code := e.Payload.Payload.ExitCode
		if code < 0 {
			code = 1
		}
		return code, true
	case e.Type == "block_closed":
		return 0, true
	}
	return 0, false
}

func newRunCmd(g *globals) *cobra.Command {
	var sess string
	var asJSON, wait, split bool
	var tl terminalLaunch
	c := &cobra.Command{Use: "run [flags] -- COMMAND...", Short: "Start a program in a fresh window",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if split {
				return doSplit(cmd, g, sess, "", "right", 50, args, &tl, asJSON, wait)
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				ctx = context.WithoutCancel(ctx) // --wait is not bound by --timeout
				return newWindow(ctx, cmd, c, sess, "", args, &tl, asJSON, wait, true)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().BoolVar(&wait, "wait", false, "wait for the command and exit with its status")
	c.Flags().BoolVar(&split, "split", false, "split the current pane instead of opening a window")
	tl.flags(c)
	return c
}

func newSplitCmd(g *globals) *cobra.Command {
	var sess, blk, dir string
	var ratio int
	var asJSON, wait bool
	var tl terminalLaunch
	c := &cobra.Command{Use: "split [flags] [-- COMMAND...]", Short: "Split a pane",
		RunE: func(cmd *cobra.Command, args []string) error {
			return doSplit(cmd, g, sess, blk, dir, ratio, args, &tl, asJSON, wait)
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "split pane BLOCK")
	c.Flags().StringVar(&dir, "split", "right", "where the new pane goes: left, right, above or below")
	c.Flags().IntVar(&ratio, "ratio", 50, "percent of the space the new pane gets")
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().BoolVar(&wait, "wait", false, "wait for the command and exit with its status")
	tl.flags(c)
	return c
}

func doSplit(cmd *cobra.Command, g *globals, sess, blk, dir string, ratio int, argv []string, tl *terminalLaunch, asJSON, wait bool) error {
	direction, side := "horizontal", "after"
	switch dir {
	case "right":
	case "left":
		side = "before"
	case "below":
		direction = "vertical"
	case "above":
		direction, side = "vertical", "before"
	default:
		return exitErr(exitUsage, fmt.Errorf("invalid --split %q: use left, right, above or below", dir))
	}
	if ratio <= 0 || ratio >= 100 {
		return exitErr(exitUsage, fmt.Errorf("invalid --ratio %d: use 1 to 99", ratio))
	}
	// --ratio is the new pane's share; the wire ratio is the before part's.
	r := float64(ratio) / 100
	if side == "after" {
		r = float64(100-ratio) / 100
	}
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
		t, err := resolveBlock(ctx, c, sess, blk)
		if err != nil {
			return err
		}
		var st map[string]any
		_ = c.Call(ctx, "server.status", nil, &st)
		if err := attach(ctx, c, t.SessionID); err != nil {
			return err
		}
		raw, err := c.CallRaw(ctx, "session.new_split", map[string]any{
			"session_id": t.SessionID, "anchor_id": t.BlockID, "direction": direction, "side": side,
			"ratio": r, "layout": map[string]any{"block": tl.block(argv)}, "focus": tl.focus,
		})
		if err != nil {
			return err
		}
		var out struct {
			BlockIDs []string `json:"block_ids"`
		}
		_ = json.Unmarshal(raw, &out)
		if asJSON {
			if err := printRaw(cmd.OutOrStdout(), raw); err != nil {
				return err
			}
		} else if !wait {
			fmt.Fprintln(cmd.OutOrStdout(), out.BlockIDs[0])
		}
		if wait {
			return waitExit(c, out.BlockIDs[0], 0)
		}
		return nil
	})
}

// ---- terminal I/O -----------------------------------------------------------

// blockCmd runs fn against a resolved block after attaching, as the
// reference CLI does (attach, describe_block, act).
func blockCmd(cmd *cobra.Command, g *globals, sess, blk string, fn func(ctx context.Context, c *clientcore.Conn, t *target) error) error {
	return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
		t, err := resolveBlockIn(ctx, c, sess, windowFlag(cmd), blk)
		if err != nil {
			return err
		}
		if err := attach(ctx, c, t.SessionID); err != nil {
			return err
		}
		if err := c.Call(ctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, nil); err != nil {
			return err
		}
		return fn(ctx, c, t)
	})
}

func blockMethod(ctx context.Context, c *clientcore.Conn, t *target, method string, args any, out any) error {
	return c.Call(ctx, "block.method", map[string]any{
		"session_id": t.SessionID, "block_id": t.BlockID, "method": method, "args": args,
	}, out)
}

func newSendCmd(g *globals) *cobra.Command {
	var sess, blk string
	c := &cobra.Command{Use: "send [TEXT]", Short: "Type text into a pane (without pressing Enter)", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var text string
			if len(args) == 1 {
				text = args[0]
			} else {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				text = string(b)
				if text == "" {
					return exitErr(exitUsage, errors.New("nothing to send: give TEXT or pipe it in"))
				}
			}
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				return blockMethod(ctx, c, t, "write", map[string]string{"data": text}, nil)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	return c
}

func newSendKeyCmd(g *globals) *cobra.Command {
	var sess, blk, only string
	c := &cobra.Command{Use: "send-key KEY...", Short: "Press keys in a pane", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			actions := []string{"press", "release"}
			if cmd.Flags().Changed("action") { // CLI-IO-003
				switch only {
				case "press", "release", "repeat":
					actions = []string{only}
				default:
					return exitErr(exitUsage, fmt.Errorf("unknown key action %q: use press, release or repeat", only))
				}
			}
			var keys []clientcore.KeyEvent
			for _, a := range args {
				k, err := clientcore.ParseKey(a)
				if err != nil {
					return exitErr(exitUsage, err)
				}
				keys = append(keys, k)
			}
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				for _, k := range keys {
					for _, action := range actions {
						k.Action = action
						if err := c.Call(ctx, "client.key", map[string]any{
							"session_id": t.SessionID, "key": k, "block_id": t.BlockID,
						}, nil); err != nil {
							return err
						}
					}
				}
				return nil
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	c.Flags().StringVar(&only, "action", "", "only send ACTION (press, release or repeat) for every key")
	return c
}

func newCaptureCmd(g *globals) *cobra.Command {
	var sess, blk, format string
	var trim, unwrap bool
	c := &cobra.Command{Use: "capture", Short: "Print a pane's screen and scrollback", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				const page = 983040
				var all strings.Builder
				offset := 0
				for {
					var out struct {
						Content string `json:"content"`
						Total   int    `json:"total"`
						EOF     bool   `json:"eof"`
					}
					args := map[string]any{"format": format, "trim": trim, "unwrap": unwrap, "max_bytes": page}
					if offset > 0 {
						args["offset"] = offset
					}
					if err := blockMethod(ctx, c, t, "format", args, &out); err != nil {
						return err
					}
					all.WriteString(out.Content)
					offset += len(out.Content)
					if out.EOF || out.Content == "" {
						break
					}
				}
				s := all.String()
				if s != "" && !strings.HasSuffix(s, "\n") {
					s += "\n"
				}
				_, err := io.WriteString(cmd.OutOrStdout(), s)
				return err
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	c.Flags().StringVar(&format, "format", "text", "output format: text")
	c.Flags().BoolVar(&trim, "trim", false, "drop trailing blank lines")
	c.Flags().BoolVar(&unwrap, "unwrap", false, "join lines the terminal wrapped")
	return c
}

// ---- layout -------------------------------------------------------------------

func newFocusCmd(g *globals) *cobra.Command {
	var sess string
	c := &cobra.Command{Use: "focus TARGET", Short: "Focus a window or pane", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				r, err := resolve(ctx, c, []string{"window", "block"}, args[0], sessionQuery(sess))
				if err != nil {
					return err
				}
				if r.Status != "resolved" {
					return targetErr("focus", args[0], r.Status)
				}
				if err := attach(ctx, c, r.Target.SessionID); err != nil {
					return err
				}
				if r.Target.Kind == "window" {
					return c.Call(ctx, "session.focus_window", map[string]string{"session_id": r.Target.SessionID, "window_id": r.Target.WindowID}, nil)
				}
				return c.Call(ctx, "session.focus_block", map[string]string{"session_id": r.Target.SessionID, "block_id": r.Target.BlockID}, nil)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	return c
}

func newZoomCmd(g *globals) *cobra.Command {
	var sess, blk string
	var on, off bool
	c := &cobra.Command{Use: "zoom [BLOCK]", Short: "Make a pane fill its window, or undo that", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if blk != "" {
					return exitErr(exitUsage, errors.New("name the block once: either as the argument or with --block"))
				}
				blk = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				t, err := resolveBlock(ctx, c, sess, blk)
				if err != nil {
					return err
				}
				if err := attach(ctx, c, t.SessionID); err != nil {
					return err
				}
				req := map[string]any{"session_id": t.SessionID, "block_id": t.BlockID}
				if on || off {
					req["zoom"] = on
				}
				return c.Call(ctx, "session.zoom_block", req, nil)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().BoolVar(&on, "on", false, "zoom, whatever the current state")
	c.Flags().BoolVar(&off, "off", false, "unzoom, whatever the current state")
	c.MarkFlagsMutuallyExclusive("on", "off")
	return c
}

// ---- blocks -------------------------------------------------------------------

func newBlockCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "block", Short: "Manage panes"}
	var sess string
	cmd.PersistentFlags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	var lsJSON bool
	ls := &cobra.Command{Use: "ls", Short: "List panes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				sid, err := resolveSession(ctx, c, sess)
				if err != nil {
					return err
				}
				var view struct {
					View struct {
						Windows []struct {
							ID string `json:"window_id"`
						} `json:"windows"`
					} `json:"view"`
				}
				if err := c.Call(ctx, "session.attach", map[string]string{"session_id": sid}, &view); err != nil {
					return err
				}
				raw, err := c.CallRaw(ctx, "session.list_blocks", map[string]string{"session_id": sid})
				if err != nil {
					return err
				}
				if lsJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					Blocks []struct {
						ID, Flavor, Label, Placement, WindowID string
					} `json:"blocks"`
				}
				var raws struct {
					Blocks []map[string]any `json:"blocks"`
				}
				_ = json.Unmarshal(raw, &raws)
				_ = json.Unmarshal(raw, &out)
				ord := map[string]int{}
				for i, w := range view.View.Windows {
					ord[w.ID] = i + 1
				}
				var rows [][]string
				for _, b := range raws.Blocks {
					wid, _ := b["window_id"].(string)
					rows = append(rows, []string{fmt.Sprint(ord[wid]), shortID(fmt.Sprint(b["block_id"])), fmt.Sprint(b["flavor"]), fmt.Sprint(b["label"]), fmt.Sprint(b["placement"]), "-"})
				}
				table(cmd.OutOrStdout(), "WINDOW\tID\tFLAVOR\tLABEL\tPLACEMENT\tOWNER", rows)
				return nil
			})
		}}
	ls.Flags().BoolVar(&lsJSON, "json", false, "write JSON")

	var inspJSON bool
	inspect := &cobra.Command{Use: "inspect [BLOCK]", Short: "Describe a pane", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return blockArgCmd(cmd, g, sess, args, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				var d map[string]any
				if err := c.Call(ctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, &d); err != nil {
					return err
				}
				return printJSON(cmd.OutOrStdout(), struct {
					SessionID string `json:"session_id"`
					Block     any    `json:"block"`
					API       any    `json:"api"`
				}{t.SessionID, d["block"], d["api"]})
			})
		}}
	inspect.Flags().BoolVar(&inspJSON, "json", false, "write JSON")
	rename := &cobra.Command{Use: "rename [BLOCK] LABEL", Short: "Rename a pane", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, label := args[:0], args[0] // one argument: the default block (CLI-RENAME-001)
			if len(args) == 2 {
				q, label = args[:1], args[1]
			}
			return blockArgCmd(cmd, g, sess, q, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				return c.Call(ctx, "session.set_block_label", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID, "label": label}, nil)
			})
		}}
	rename.Flags().StringP("window", "w", "", "look for the pane in window WINDOW")
	closec := &cobra.Command{Use: "close BLOCK...", Short: "Close panes and end their programs", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				// Every target is resolved before anything closes (CLI-CLOSE-001).
				var ts []*target
				for _, q := range args {
					t, err := resolveBlockIn(ctx, c, sess, windowFlag(cmd), q)
					if err != nil {
						return err
					}
					ts = append(ts, t)
				}
				for _, t := range ts {
					if err := attach(ctx, c, t.SessionID); err != nil {
						return err
					}
					if err := c.Call(ctx, "block.close", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, nil); err != nil {
						return err
					}
				}
				return nil
			})
		}}
	closec.Flags().StringP("window", "w", "", "look for the panes in window WINDOW")
	var callJSON bool
	call := &cobra.Command{Use: "call METHOD [ARGS]", Short: "Call a pane's method", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			blk, _ := cmd.Flags().GetString("block")
			// Checked before connecting, as the reference does (CLI-API-002).
			var a any = map[string]any{}
			if len(args) == 2 {
				m, err := readArgsObject(cmd, args[1])
				if err != nil {
					return err
				}
				a = m
			}
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				raw, err := c.CallRaw(ctx, "block.method", map[string]any{
					"session_id": t.SessionID, "block_id": t.BlockID, "method": args[0], "args": a,
				})
				if err != nil {
					return err
				}
				return printReply(cmd.OutOrStdout(), raw)
			})
		}}
	call.Flags().StringP("block", "b", "", "act on pane BLOCK")
	call.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	call.Flags().BoolVar(&callJSON, "json", false, "write JSON")
	cmd.AddCommand(ls, inspect, rename, closec, call)
	return cmd
}

func blockArgCmd(cmd *cobra.Command, g *globals, sess string, args []string, fn func(ctx context.Context, c *clientcore.Conn, t *target) error) error {
	blk := ""
	if len(args) > 0 {
		blk = args[0]
	}
	return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
		t, err := resolveBlockIn(ctx, c, sess, windowFlag(cmd), blk)
		if err != nil {
			return err
		}
		if err := attach(ctx, c, t.SessionID); err != nil {
			return err
		}
		return fn(ctx, c, t)
	})
}

// ---- automation -------------------------------------------------------------

func newWaitCmd(g *globals) *cobra.Command {
	var sess string
	var forDur time.Duration
	var asJSON bool
	c := &cobra.Command{Use: "wait TARGET", Short: "Wait for a pane's program to end", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := context.Background()
			c, err := g.dial(ctx, false)
			if err != nil {
				return err
			}
			defer c.Close()
			rctx, cancel := g.ctx(ctx)
			defer cancel()
			r, err := resolve(rctx, c, []string{"block", "window"}, args[0], sessionQuery(sess))
			if err != nil {
				return err
			}
			if r.Status != "resolved" {
				return targetErr("wait", args[0], r.Status)
			}
			t := r.Target
			if err := attach(rctx, c, t.SessionID); err != nil {
				return err
			}
			if t.BlockID == "" {
				// A window waits on its focused block.
				var view struct {
					Windows []struct {
						ID      string `json:"window_id"`
						Focused string `json:"focused_block_id"`
					} `json:"windows"`
				}
				if err := c.Call(rctx, "session.view", map[string]string{"session_id": t.SessionID}, &view); err != nil {
					return err
				}
				for _, w := range view.Windows {
					if w.ID == t.WindowID {
						t.BlockID = w.Focused
					}
				}
			}
			_ = c.Call(rctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, nil)
			var proc struct {
				LastExit *struct {
					ExitCode int `json:"exit_code"`
				} `json:"last_exit"`
			}
			if err := blockMethod(rctx, c, t, "process", map[string]any{}, &proc); err != nil {
				return err
			}
			if proc.LastExit != nil {
				if proc.LastExit.ExitCode != 0 {
					return exitErr(proc.LastExit.ExitCode, fmt.Errorf("exit status %d", proc.LastExit.ExitCode))
				}
				return nil
			}
			return waitExit(c, t.BlockID, forDur)
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().DurationVar(&forDur, "for", 0, "stop waiting after DURATION")
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

func newEventsCmd(g *globals) *cobra.Command {
	var sess string
	var asJSON, all bool
	c := &cobra.Command{Use: "events", Short: "Print events as they happen", Args: cobra.NoArgs,
		Long: `Print events as they happen, one per line, until interrupted.

With -s, events follows that session, its blocks' events included. Without it,
events follows every session plus sessions appearing and going away; --all adds
blocks' events and clients connecting and leaving (EVT-ALL-001).`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := context.Background()
			c, err := g.dial(ctx, false)
			if err != nil {
				return err
			}
			defer c.Close()
			rctx, cancel := g.ctx(ctx)
			switch {
			case sess != "":
				var sid string
				if sid, err = resolveSession(rctx, c, sess); err == nil {
					err = attach(rctx, c, sid)
				}
			default:
				scope := "session"
				if all {
					scope = "all"
				}
				err = c.Call(rctx, "session.attach_all", map[string]string{"event_scope": scope}, nil)
			}
			cancel()
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			for ev := range c.Events() {
				var b bytes.Buffer
				if asJSON {
					if json.Compact(&b, ev.Payload) != nil {
						continue
					}
				} else {
					// One line per event for people (EVT-TEXT-001).
					line := eventText(ev.Payload, time.Now())
					if line == "" {
						continue
					}
					b.WriteString(line)
				}
				b.WriteByte('\n')
				if _, err := w.Write(b.Bytes()); err != nil {
					return err
				}
			}
			return nil
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON lines")
	c.Flags().BoolVar(&all, "all", false, "also print block events and clients joining or leaving")
	c.MarkFlagsMutuallyExclusive("all", "session")
	return c
}

func newAPICmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "api", Short: "Call the server API directly"}
	var listJSON bool
	list := &cobra.Command{Use: "list", Short: "List API methods", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "help.all", nil)
				if err != nil {
					return err
				}
				if listJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					Methods []struct {
						Name string `json:"name"`
					} `json:"methods"`
				}
				_ = json.Unmarshal(raw, &out)
				for _, m := range out.Methods {
					fmt.Fprintln(cmd.OutOrStdout(), m.Name)
				}
				return nil
			})
		}}
	list.Flags().BoolVar(&listJSON, "json", false, "write JSON")
	var sess string
	call := &cobra.Command{Use: "call METHOD [ARGS]", Short: "Call an API method", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// ARGS is checked before connecting (CLI-API-002).
			var payload map[string]any
			if len(args) == 2 {
				var err error
				if payload, err = readArgsObject(cmd, args[1]); err != nil {
					return err
				}
			}
			attachTo := ""
			if v, ok := payload["session_id"]; ok && sess == "" {
				id, isString := v.(string)
				if !isString {
					return exitErr(exitUsage, errors.New("session_id in ARGS must be a string"))
				}
				if !strings.HasPrefix(id, "session:") {
					return exitErr(exitUsage, fmt.Errorf("session_id in ARGS is not a session ID: %q", id))
				}
				attachTo = id
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				failed := func(err error) error {
					return fmt.Errorf("stream response %q failed: %w", fmt.Sprintf("control-%d", c.Requests()), err)
				}
				if sess != "" {
					sid, err := resolveSession(ctx, c, sess)
					if err != nil {
						return err
					}
					attachTo = sid
					if payload == nil {
						payload = map[string]any{}
					}
					if _, ok := payload["session_id"]; !ok {
						payload["session_id"] = sid
					}
				}
				if attachTo != "" {
					if err := attach(ctx, c, attachTo); err != nil {
						return failed(err)
					}
				}
				var req any
				if payload != nil {
					req = payload
				}
				raw, err := c.CallRaw(ctx, args[0], req)
				if err != nil {
					return failed(err)
				}
				return printReply(cmd.OutOrStdout(), raw)
			})
		}}
	call.Flags().StringVarP(&sess, "session", "s", "", "attach to session SESSION first")
	cmd.AddCommand(list, call)
	return cmd
}
