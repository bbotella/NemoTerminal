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
	"sort"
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
			printVersion(cmd.OutOrStdout())
			return nil
		},
	}
}

func printVersion(w io.Writer) {
	fmt.Fprintf(w, "nemo %s\ncommit: %s\n", Version, Commit)
	if BuiltAt != "" {
		fmt.Fprintf(w, "built: %s\n", BuiltAt)
	}
	fmt.Fprintf(w, "api: revision %d (supports 0 to %d)\n", proto.APIRevision, proto.APIRevision)
}

func newServerStatusCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "status", Short: "Show the server's status", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Never starts a server (CLI-CONN-001).
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				return printStatus(ctx, cmd, c, asJSON, false)
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().Bool("diagnostics", false, "include memory, queues and runtime diagnostics")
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
	return printStatusStarted(ctx, cmd, c, asJSON, who, nil)
}

// printStatusStarted is printStatus whose JSON also says whether this
// command started the server (CLI-START-001).
func printStatusStarted(ctx context.Context, cmd *cobra.Command, c *clientcore.Conn, asJSON, who bool, startedPID *int) error {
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
	fillStatusPolicy(status)
	_ = c.Call(ctx, "server.version", nil, &version)
	diagnostics, _ := cmd.Flags().GetBool("diagnostics")
	var diag map[string]any
	if diagnostics {
		if err := c.Call(ctx, "server.diagnostics", map[string]any{"include": []string{"clients", "sessions", "terminals", "malloc", "runtime_metrics", "goroutines"}, "collect": true}, &diag); err != nil {
			return err
		}
	}
	if asJSON {
		out := map[string]any{}
		if startedPID != nil {
			pid, _ := status["pid"].(float64)
			out["started"] = *startedPID > 0 && int(pid) == *startedPID
		}
		var self map[string]any
		_ = json.Unmarshal(whoRaw, &self)
		if who {
			for k, v := range self {
				out[k] = v
			}
		} else {
			out["you"] = self["principal"]
		}
		for k, v := range status {
			if k == "config" || who && (k == "device_policy" || k == "listeners" || k == "log_path") {
				continue
			}
			out[k] = v
		}
		if !who && out["log_path"] == nil {
			out["log_path"] = ""
		}
		if version != nil {
			out["rex_version"] = version["rex_version"]
		}
		ep, _, _ := globalsFrom(cmd).endpoint()
		out["endpoint"] = ep.String()
		if diagnostics {
			out["diagnostics"] = diag
		}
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
	fmt.Fprintf(w, "exit-empty: %v\nsessions: %v\n", status["exit_empty"], num(status["session_count"]))
	showNetwork(w, status)
	for _, kind := range []string{"plugins", "network_plugins"} {
		entries, _ := status[kind].([]any)
		for _, raw := range entries {
			v, _ := raw.(map[string]any)
			if name, ok := v["network"].(string); ok {
				fmt.Fprintf(w, "network: %s (%s)\n", safe(name), safe(fmt.Sprint(v["state"])))
				if link, ok := v["auth_url"].(string); ok {
					fmt.Fprintf(w, "  sign in: %s\n", safe(link))
				}
			} else if name, ok := v["name"].(string); ok {
				info := "running"
				if p, exists := v["pid"]; exists {
					info = fmt.Sprintf("pid %v", num(p))
				}
				if state, exists := v["state"].(string); exists {
					info = safe(state)
				}
				fmt.Fprintf(w, "plugin: %s (%s)\n", safe(name), info)
			}
		}
	}
	showStatusPolicy(w, status)
	if diagnostics {
		printServerDiagnostics(w, diag)
	}
	if who {
		// The pane, looked up by its ID alone (CLI-CTX-002).
		sess, win, blk := "-", "-", "-"
		pc := paneOf(c)
		kind, id := "block", pc["block_id"]
		if id == "" {
			kind, id = "session", pc["session_id"]
		}
		if id != "" {
			var out struct {
				Results []resolveResult `json:"results"`
			}
			req := map[string]any{"kinds": []string{kind}, "queries": []string{id}}
			if err := c.Call(ctx, "target.resolve", req, &out); err == nil && len(out.Results) == 1 && out.Results[0].Status == "resolved" {
				t := out.Results[0].Target
				sess = t.SessionID
				if kind == "block" {
					win, blk = t.WindowID, t.BlockID
				}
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

func newLsCmd(g *globals) *cobra.Command {
	var f listFlags
	c := &cobra.Command{
		Use: "ls", Short: "List sessions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Like every command, ls starts the default server or fails
			// with exit 4 (CLI-CONN-001).
			return listSessions(cmd, g, &f)
		},
	}
	f.add(c, "sessions")
	return c
}

// terminalLaunch are the shared flags that start a program.
type terminalLaunch struct {
	host        string
	cwd         string
	keepOpen    bool
	shell       string
	interactive bool
	env         []string
	label       string
	focus       bool
}

// flags adds the launch flags; label and focus add --label and --focus,
// which only some commands take (as in the reference).
func (t *terminalLaunch) flags(c *cobra.Command, label, focus bool) {
	c.Flags().StringVarP(&t.host, "host", "H", "", "run on a registered HOST")
	c.Flags().StringVarP(&t.cwd, "cwd", "c", "", "start in directory `DIR`")
	c.Flags().BoolVar(&t.keepOpen, "keep-open", false, "keep the pane open after the program exits")
	c.Flags().StringVar(&t.shell, "shell", "", "start COMMAND through `SHELL`, reading its login files (none: start it directly)")
	c.Flags().BoolVar(&t.interactive, "interactive", false, "have the shell read its interactive startup files too (such as ~/.zshrc)")
	c.Flags().StringArrayVar(&t.env, "env", nil, "pass `NAME` or NAME=VALUE to the program (repeatable)")
	if label {
		c.Flags().StringVar(&t.label, "label", "", "label the new pane `TEXT`")
	}
	t.focus = true
	if focus {
		c.Flags().BoolVar(&t.focus, "focus", true, "focus the new pane")
	}
}

// check refuses shell flags that cannot apply, before connecting
// (CLI-SHELL-001).
func (t *terminalLaunch) check(argv []string) error {
	if t.shell != "" && len(argv) == 0 {
		return exitErr(exitUsage, errors.New("--shell needs a command after --"))
	}
	if t.interactive && (len(argv) == 0 || t.shell == "none") {
		return exitErr(exitUsage, errors.New("--interactive needs a command started through a shell"))
	}
	return nil
}

func (t *terminalLaunch) block(argv []string) map[string]any {
	opts := map[string]any{}
	if t.shell != "" {
		opts["shell"] = t.shell
		if t.shell == "none" {
			opts["login"] = false
		}
	}
	if len(argv) > 0 {
		opts["command"] = argv
	}
	if t.interactive {
		opts["interactive"] = true
	}
	if t.cwd != "" {
		// A relative directory goes as it is: the server takes it from its
		// own working directory, as the reference does (TERM-SPAWN-001).
		opts["cwd"] = t.cwd
		if strings.HasPrefix(t.cwd, "~/") {
			if abs, err := absPath(t.cwd); err == nil {
				opts["cwd"] = abs
			}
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
	var winLabel, tplName string
	var tplArgs []string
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
			if tplName != "" {
				if len(argv) > 0 || winLabel != "" {
					return exitErr(exitUsage, errors.New("--template lays out the whole session: give no command and no --window"))
				}
				return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
					return newFromTemplate(ctx, cmd.OutOrStdout(), c, tplName, tplArgs, label, asJSON)
				})
			}
			if len(tplArgs) > 0 {
				return exitErr(exitUsage, errors.New("--arg goes with --template"))
			}
			if err := tl.check(argv); err != nil {
				return err
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				var st map[string]any
				_ = c.Call(ctx, "server.status", nil, &st)
				block := tl.block(argv)
				if err := setBlockHost(ctx, c, block, tl.host); err != nil {
					return err
				}
				first := map[string]any{"layout": map[string]any{"block": block}}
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
	c.Flags().StringVar(&tplName, "template", "", "lay the session out as template NAME says (client.lua's, else the server's)")
	c.Flags().StringArrayVar(&tplArgs, "arg", nil, "give the template's argument as KEY=VALUE (repeatable)")
	tl.flags(c, false, false)
	return c
}

func newKillCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use: "kill SESSION...", Short: "Destroy sessions and end their programs", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
			return r.failure("session")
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
	var inspJSON bool
	var lsf listFlags
	ls := &cobra.Command{Use: "ls", Short: "List sessions", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return listSessions(cmd, g, &lsf) }}
	lsf.add(ls, "sessions")
	inspect := &cobra.Command{Use: "inspect [SESSION]", Short: "Show a session's windows and panes", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := ""
			if len(args) > 0 {
				q = args[0]
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
	cmd.AddCommand(newSessionMoveCmd(g)) // layout_cmds.go
	return cmd
}

// ---- windows ----------------------------------------------------------------

func newWindowCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "window", Short: "Manage windows (tabs)"}
	var sess string

	var newJSON bool
	var tl terminalLaunch
	newc := &cobra.Command{Use: "new [-s SESSION] [LABEL] [-- COMMAND...]", Short: "Open a window",
		RunE: func(cmd *cobra.Command, args []string) error {
			label, argv := splitLabel(cmd, args)
			if err := tl.check(argv); err != nil {
				return err
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				return newWindow(ctx, cmd, c, sess, label, argv, &tl, newJSON, false, false)
			})
		}}
	newc.Flags().BoolVar(&newJSON, "json", false, "write JSON")
	tl.flags(newc, false, true)

	ls := newWindowLsCmd(g) // list_cmds.go

	rename := &cobra.Command{Use: "rename [WINDOW] LABEL", Short: "Rename a window", Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			q, label := "", args[0] // one argument: the default window (CLI-RENAME-001)
			if len(args) == 2 {
				q, label = args[0], args[1]
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				// Every target is resolved before anything closes (CLI-CLOSE-001).
				var ts []*target
				for _, q := range args {
					r, err := resolve(ctx, c, []string{"window"}, q, sess)
					if err != nil {
						return err
					}
					if r.Status != "resolved" {
						return r.failure("window")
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
	cmd.AddCommand(windowLayoutCmds(g)...) // layout_cmds.go
	sessionFlags(cmd, &sess)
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

// newWindowRequest is the session.new_window request of `run` (fromRun)
// or `window new`. `run` always sends "focus"; `window new` sends it only
// to turn the focus off, as the default is on (CLI-FOCUS-001).
func newWindowRequest(sid, label string, block map[string]any, focus, fromRun bool) map[string]any {
	req := map[string]any{"session_id": sid, "layout": map[string]any{"block": block}}
	if fromRun || !focus {
		req["focus"] = focus
	}
	if label != "" {
		req["window_label"] = label
	}
	return req
}

// newSplitRequest is the session.new_split request of `split` and
// `run --split`. "focus" is sent only when true: the server's default is
// off (CLI-FOCUS-001).
func newSplitRequest(sid, anchor, direction, side string, ratio float64, block map[string]any, focus bool) map[string]any {
	req := map[string]any{"session_id": sid, "anchor_id": anchor, "direction": direction, "side": side,
		"ratio": ratio, "layout": map[string]any{"block": block}}
	if focus {
		req["focus"] = true
	}
	return req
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
	block := tl.block(argv)
	if err := setBlockHost(ctx, c, block, tl.host); err != nil {
		return err
	}
	raw, err := c.CallRaw(ctx, "session.new_window", newWindowRequest(sid, label, block, tl.focus, printBlock))
	if err != nil {
		return err
	}
	if asJSON {
		if err := printRaw(cmd.OutOrStdout(), raw); err != nil {
			return err
		}
	}
	var out struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	_ = json.Unmarshal(raw, &out)
	if !asJSON {
		// window new prints the window, run prints the pane, also before
		// waiting for it (EVT-RUN-001).
		if printBlock && len(out.BlockIDs) > 0 {
			fmt.Fprintln(cmd.OutOrStdout(), out.BlockIDs[0])
		} else {
			fmt.Fprintln(cmd.OutOrStdout(), out.WindowID)
		}
	}
	if !wait {
		return nil
	}
	return waitExit(c, out.BlockIDs[0], 0)
}

// waitExit waits for a block's program to exit and turns its exit status
// into the command's (run --wait, split --wait; EVT-WAIT-002).
func waitExit(c *clientcore.Conn, blockID string, limit time.Duration) error {
	_, err := waitFor(c, waitTarget{kind: "block", id: blockID}, limit)
	return err
}

// waitTarget is what wait waits for: a block's program, a window or a
// session.
type waitTarget struct {
	kind      string // block, window or session
	id        string // the block, window or session ID
	sessionID string // the session holding it
}

// waitFor reads events until the target ends, and returns the payload that
// ended it with the command's result (EVT-WAIT-002, EVT-WAIT-003): a
// block's child_exited gives its status, the block closing first is an
// error; a window ends with window_closed and a session with
// session_destroyed, and the destruction of the session holding a window
// or block ends it too.
func waitFor(c *clientcore.Conn, t waitTarget, limit time.Duration) (json.RawMessage, error) {
	var timeout <-chan time.Time
	if limit > 0 {
		timeout = time.After(limit)
	}
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				return nil, fmt.Errorf("connection closed while waiting")
			}
			if payload, err, done := waitEvent(ev.Payload, t); done {
				return payload, err
			}
		case <-timeout:
			return nil, fmt.Errorf("wait timed out after %s: context deadline exceeded", limit)
		}
	}
}

// waitEvent reports whether one event ends the wait for t, with the
// payload to print and the result.
func waitEvent(raw json.RawMessage, t waitTarget) (json.RawMessage, error, bool) {
	var ev struct {
		Type    string `json:"type"`
		Payload struct {
			SessionID string `json:"session_id"`
			Event     struct {
				Type    string `json:"type"`
				Payload struct {
					BlockID  string          `json:"block_id"`
					WindowID string          `json:"window_id"`
					Name     string          `json:"name"`
					Payload  json.RawMessage `json:"payload"`
				} `json:"payload"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return nil, nil, false
	}
	var outer struct {
		Payload json.RawMessage `json:"payload"`
	}
	_ = json.Unmarshal(raw, &outer)
	if ev.Type == "session_destroyed" && (ev.Payload.SessionID == t.sessionID || (t.kind == "session" && ev.Payload.SessionID == t.id)) {
		if t.kind == "block" {
			return blockClosed(t.id)
		}
		return outer.Payload, nil, true
	}
	if ev.Type != "session_event" {
		return nil, nil, false
	}
	e := ev.Payload.Event
	var inner struct {
		Event struct {
			Payload json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	_ = json.Unmarshal(outer.Payload, &inner)
	switch t.kind {
	case "block":
		if e.Payload.BlockID != t.id {
			return nil, nil, false
		}
		switch {
		case e.Type == "block_event" && e.Payload.Name == "child_exited":
			return e.Payload.Payload, exitStatus(e.Payload.Payload), true
		case e.Type == "block_closed":
			_, err, _ := blockClosed(t.id)
			return inner.Event.Payload, err, true
		}
	case "window":
		if e.Type == "window_closed" && e.Payload.WindowID == t.id {
			return inner.Event.Payload, nil, true
		}
	}
	return nil, nil, false
}

// blockClosed ends a wait whose block closed before its program exited.
func blockClosed(id string) (json.RawMessage, error, bool) {
	payload, _ := json.Marshal(map[string]string{"block_id": id})
	return payload, exitErr(1, fmt.Errorf("block …%s closed", shortID(id))), true
}

// exitStatus turns an exit record ({exit_code, error?}) into the command's
// result: 0 is success; a code is kept modulo 256, as shells do; a
// negative one (a signal, or an unknown status) gives 1. The message is the
// record's error, else "exit status N".
func exitStatus(rec json.RawMessage) error {
	var x struct {
		ExitCode int    `json:"exit_code"`
		Error    string `json:"error"`
	}
	_ = json.Unmarshal(rec, &x)
	if x.ExitCode == 0 {
		return nil
	}
	code := x.ExitCode
	if code < 0 {
		code = 1
	} else if code %= 256; code == 0 {
		return nil
	}
	msg := x.Error
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", x.ExitCode)
	}
	return exitErr(code, errors.New(msg))
}

func newRunCmd(g *globals) *cobra.Command {
	var sess, win, blk, dir string
	var ratio int
	var asJSON, wait bool
	var tl terminalLaunch
	c := &cobra.Command{Use: "run [flags] -- COMMAND...", Short: "Start a program in a fresh window",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir == "" {
				// -w, -b and --ratio say where a split goes (CLI-SHELL-001).
				for _, name := range []string{"window", "block", "ratio"} {
					if cmd.Flags().Changed(name) {
						return exitErr(exitUsage, fmt.Errorf("--%s needs --split", name))
					}
				}
			}
			if err := tl.check(args); err != nil {
				return err
			}
			if dir != "" {
				return doSplit(cmd, g, sess, win, blk, dir, ratio, args, &tl, asJSON, wait)
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				ctx = context.WithoutCancel(ctx) // --wait is not bound by --timeout
				return newWindow(ctx, cmd, c, sess, "", args, &tl, asJSON, wait, true)
			})
		}}
	c.Flags().StringVar(&dir, "split", "", "split a pane instead, putting the new one in `DIRECTION` from it (right, left, above or below)")
	c.Flags().IntVar(&ratio, "ratio", 50, "with --split, the `PCT` percent of the space the new pane gets")
	c.Flags().StringVarP(&blk, "block", "b", "", "with --split, split pane `BLOCK` (default: the focused one)")
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "with --split, split the focused pane of window `WINDOW`")
	tl.flags(c, true, true)
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().BoolVar(&wait, "wait", false, "wait for the command and exit with its status")
	return c
}

// blockCallRequest is the block.method request of `block call`: without
// ARGS it has no "args" (CLI-FOCUS-001).
func blockCallRequest(t *target, method string, args map[string]any) map[string]any {
	req := map[string]any{"session_id": t.SessionID, "block_id": t.BlockID, "method": method}
	if args != nil {
		req["args"] = args
	}
	return req
}

func newSplitCmd(g *globals) *cobra.Command {
	var sess, win, blk, dir string
	var ratio int
	var asJSON, wait bool
	var tl terminalLaunch
	c := &cobra.Command{Use: "split [flags] [-- COMMAND...]", Short: "Split a pane",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := tl.check(args); err != nil {
				return err
			}
			return doSplit(cmd, g, sess, win, blk, dir, ratio, args, &tl, asJSON, wait)
		}}
	c.Flags().StringVar(&dir, "split", "right", "put the new pane in `DIRECTION` from the split one (right, left, above or below)")
	c.Flags().IntVar(&ratio, "ratio", 50, "the `PCT` percent of the space the new pane gets")
	c.Flags().StringVarP(&blk, "block", "b", "", "split pane `BLOCK` (default: the focused one)")
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "split the focused pane of window `WINDOW`")
	tl.flags(c, true, true)
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	c.Flags().BoolVar(&wait, "wait", false, "wait for the command and exit with its status")
	return c
}

func doSplit(cmd *cobra.Command, g *globals, sess, win, blk, dir string, ratio int, argv []string, tl *terminalLaunch, asJSON, wait bool) error {
	return splitBlock(cmd, g, sess, win, blk, dir, ratio, tl.block(argv), tl.host, tl.focus, asJSON, wait)
}
func splitBlock(cmd *cobra.Command, g *globals, sess, win, blk, dir string, ratio int, block map[string]any, host string, focus, asJSON, wait bool) error {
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
		return exitErr(exitUsage, fmt.Errorf("ratio must be between 1 and 99"))
	}
	// --ratio is the new pane's share; the wire ratio is the before part's.
	r := float64(ratio) / 100
	if side == "after" {
		r = float64(100-ratio) / 100
	}
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
		t, err := resolveBlockIn(ctx, c, sess, win, blk)
		if err != nil {
			return err
		}
		var st map[string]any
		_ = c.Call(ctx, "server.status", nil, &st)
		if err := attach(ctx, c, t.SessionID); err != nil {
			return err
		}
		if err := setBlockHost(ctx, c, block, host); err != nil {
			return err
		}
		raw, err := c.CallRaw(ctx, "session.new_split", newSplitRequest(t.SessionID, t.BlockID, direction, side, r, block, focus))
		if err != nil {
			return err
		}
		var out struct {
			BlockIDs []string `json:"block_ids"`
		}
		_ = json.Unmarshal(raw, &out)
		if len(out.BlockIDs) == 0 {
			return fmt.Errorf("split returned no block IDs")
		}
		if asJSON {
			if err := printRaw(cmd.OutOrStdout(), raw); err != nil {
				return err
			}
		} else {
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
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
	var submit bool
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
				if submit {
					if strings.HasSuffix(text, "\n") {
						text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
					}
					return submitText(ctx, c, t, text)
				}
				return blockMethod(ctx, c, t, "write", map[string]string{"data": text}, nil)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&blk, "block", "b", "", "act on pane BLOCK")
	c.Flags().StringP("window", "w", "", "act on window WINDOW (its focused pane unless -b names one)")
	c.Flags().BoolVar(&submit, "submit", false, "paste the text, removing one final newline, then press Enter")
	return c
}

func submitText(ctx context.Context, c *clientcore.Conn, t *target, text string) error {
	if c.Welcome.APIRevision >= 77 {
		return blockMethod(ctx, c, t, "input", map[string]any{"parts": []map[string]string{{"paste": text}, {"key": "enter"}}}, nil)
	}
	// Earlier servers accept direct events. Never retry a failed write,
	// as a second Enter might run a command twice.
	event := func(name string, v any) error {
		return c.Call(ctx, "block.event", map[string]any{
			"session_id": t.SessionID, "block_id": t.BlockID, "event": map[string]any{"type": name, "payload": v},
		}, nil)
	}
	if err := event("paste", map[string]string{"text": text}); err != nil {
		return err
	}
	k, _ := clientcore.ParseKey("enter")
	for _, action := range []string{"press", "release"} {
		k.Action = action
		if err := event("key", k); err != nil {
			return err
		}
	}
	return nil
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
						if err := c.Call(ctx, "client.key", map[string]any{
							"session_id": t.SessionID, "key": k.WithAction(action), "block_id": t.BlockID,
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

// ---- layout -------------------------------------------------------------------

// focus and zoom live in layout_cmds.go.

// ---- blocks -------------------------------------------------------------------

func newBlockCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "block", Short: "Manage panes"}
	var sess string
	ls := newBlockLsCmd(g)           // list_cmds.go
	inspect := newBlockInspectCmd(g) // list_cmds.go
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
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
			var a map[string]any
			if len(args) == 2 {
				m, err := readArgsObject(cmd, args[1])
				if err != nil {
					return err
				}
				a = m
			}
			return blockCmd(cmd, g, sess, blk, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				raw, err := c.CallRaw(ctx, "block.method", blockCallRequest(t, args[0], a))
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
	cmd.AddCommand(blockLayoutCmds(g)...) // layout_cmds.go
	sessionFlags(cmd, &sess)
	return cmd
}

func blockArgCmd(cmd *cobra.Command, g *globals, sess string, args []string, fn func(ctx context.Context, c *clientcore.Conn, t *target) error) error {
	blk := ""
	if len(args) > 0 {
		blk = args[0]
	}
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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
	var sess, win string
	var forDur time.Duration
	var asJSON bool
	c := &cobra.Command{Use: "wait TARGET", Short: "Wait for a pane's program, a window or a session to end", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return usageErr("target must not be empty")
			}
			ctx := context.Background()
			c, err := g.dial(ctx, true)
			if err != nil {
				return err
			}
			defer c.Close()
			rctx, cancel := g.ctx(ctx)
			defer cancel()
			t, err := resolveWaitTarget(rctx, c, sess, win, args[0])
			if err != nil {
				return err
			}
			if err := attach(rctx, c, t.SessionID); err != nil {
				return err
			}
			wt := waitTarget{kind: t.Kind, sessionID: t.SessionID}
			switch t.Kind {
			case "session":
				wt.id = t.SessionID
			case "window":
				wt.id = t.WindowID
				// The reference reads the view before it waits.
				if err := c.Call(rctx, "session.view", map[string]string{"session_id": t.SessionID}, nil); err != nil {
					return err
				}
			default:
				wt.kind, wt.id = "block", t.BlockID
				_ = c.Call(rctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID}, nil)
				var proc struct {
					LastExit json.RawMessage `json:"last_exit"`
				}
				if err := blockMethod(rctx, c, t, "process", map[string]any{}, &proc); err != nil {
					return err
				}
				if len(proc.LastExit) > 0 && string(proc.LastExit) != "null" {
					return waitResult(cmd, asJSON, proc.LastExit, exitStatus(proc.LastExit))
				}
			}
			payload, err := waitFor(c, wt, forDur)
			if payload == nil {
				return err
			}
			return waitResult(cmd, asJSON, payload, err)
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
	c.Flags().StringVarP(&win, "window", "w", "", "look for TARGET in window WINDOW")
	c.Flags().DurationVar(&forDur, "for", 0, "stop waiting after DURATION")
	c.Flags().BoolVar(&asJSON, "json", false, "print the record that finished the wait, as JSON")
	return c
}

// resolveWaitTarget resolves wait's TARGET (EVT-WAIT-001): in window -w
// it is a block; in session -s a block or a window; otherwise a block, a
// window or a session.
func resolveWaitTarget(ctx context.Context, c *clientcore.Conn, sess, win, q string) (*target, error) {
	if win != "" {
		return resolveBlockIn(ctx, c, sess, win, q)
	}
	kinds, what := []string{"block", "window", "session"}, "block, window, or session"
	if sess != "" {
		kinds, what = []string{"block", "window"}, "block or window"
	}
	r, err := resolve(ctx, c, kinds, q, sess)
	if err != nil {
		return nil, err
	}
	if r.Status != "resolved" {
		return nil, r.failure(what)
	}
	return r.Target, nil
}

// waitResult prints the payload that ended a wait (with --json, as one
// line) and returns the result.
func waitResult(cmd *cobra.Command, asJSON bool, payload json.RawMessage, result error) error {
	if asJSON {
		var b bytes.Buffer
		if json.Compact(&b, payload) == nil {
			fmt.Fprintln(cmd.OutOrStdout(), b.String())
		}
	}
	return result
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
			c, err := g.dial(ctx, true)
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
	var listJSON, quiet bool
	list := &cobra.Command{Use: "list", Short: "List API methods", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "help.all", nil)
				if err != nil {
					return err
				}
				if listJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				printAPIList(cmd.OutOrStdout(), raw, quiet)
				return nil
			})
		}}
	list.Flags().BoolVarP(&quiet, "quiet", "q", false, "print method names only")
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
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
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

// printAPIList prints help.all as two tables, control methods and then
// block methods by creator, or with quiet only the names (CLI-API-003).
func printAPIList(w io.Writer, raw json.RawMessage, quiet bool) {
	type method struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Invoke      struct {
			Method string `json:"method"`
		} `json:"invoke"`
	}
	var out struct {
		Methods    []method `json:"methods"`
		BlockTypes []struct {
			Creator string   `json:"creator"`
			Methods []method `json:"methods"`
		} `json:"block_types"`
	}
	_ = json.Unmarshal(raw, &out)
	sort.Slice(out.Methods, func(i, j int) bool { return out.Methods[i].Name < out.Methods[j].Name })
	var rows, blockRows [][]string
	for _, m := range out.Methods {
		rows = append(rows, []string{m.Name, m.Description})
	}
	for _, bt := range out.BlockTypes {
		for _, m := range bt.Methods {
			full := m.Invoke.Method
			if full == "" {
				full = bt.Creator + "." + m.Name
			}
			blockRows = append(blockRows, []string{bt.Creator, full, m.Description})
		}
	}
	sort.SliceStable(blockRows, func(i, j int) bool {
		if blockRows[i][0] != blockRows[j][0] {
			return blockRows[i][0] < blockRows[j][0]
		}
		return blockRows[i][1] < blockRows[j][1]
	})
	if quiet {
		for _, r := range rows {
			fmt.Fprintln(w, r[0])
		}
		for _, r := range blockRows {
			fmt.Fprintln(w, r[1])
		}
		return
	}
	table(w, "METHOD\tDESCRIPTION", rows)
	if len(blockRows) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Block methods:")
		table(w, "CREATOR\tMETHOD\tDESCRIPTION", blockRows)
	}
}
