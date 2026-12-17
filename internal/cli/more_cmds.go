// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

// Commands added for parity with the reference CLI: api describe, session
// new, window inspect, block types/new/stream and the block forms of send,
// send-key and capture, client ls/inspect; plus the helpers that several
// commands share (window scope, ARGS objects, result printing, the
// no-server message). Requirements: CLI-API-*, CLI-CLIENT-*, CLI-CONN-001,
// CLI-STUB-001, CLI-WINDOW-INSPECT-001, CLI-SESSION-NEW-001,
// CLI-BLOCK-TYPES-001, CLI-USAGE-001, CLI-IO-*.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// addMoreCommands adds this file's commands to the tree newRoot built.
func addMoreCommands(g *globals, root *cobra.Command) {
	sub := func(parent *cobra.Command, name string) *cobra.Command {
		for _, c := range parent.Commands() {
			if c.Name() == name {
				return c
			}
		}
		return nil
	}
	if s := sub(root, "session"); s != nil {
		n := newNewCmd(g)
		n.Short = "Create a session (the same as nemo new)"
		s.AddCommand(n)
	}
	if w := sub(root, "window"); w != nil {
		w.AddCommand(newWindowInspectCmd(g))
	}
	if b := sub(root, "block"); b != nil {
		send, key, capture := newSendCmd(g), newSendKeyCmd(g), newCaptureCmd(g)
		b.AddCommand(send, key, capture, newBlockTypesCmd(g),
			notImplementedCmd("new FLAVOR", "Create a block (not available yet)"),
			notImplementedCmd("stream BLOCK [DATA_REF]", "Stream a block's data (not available yet)"))
	}
	if a := sub(root, "api"); a != nil {
		a.AddCommand(newAPIDescribeCmd(g))
		if l := sub(a, "list"); l != nil {
			// The list prints names only already; -q asks for exactly that.
			l.Flags().BoolP("quiet", "q", false, "print method names only")
		}
	}
	root.AddCommand(newClientCmd(g))
	fixGroups(root)
	addListAliases(root)
}

// addListAliases lets every ls be spelt list, and api list be spelt ls, as
// in the reference (CLI-USAGE-001).
func addListAliases(c *cobra.Command) {
	for _, s := range c.Commands() {
		addListAliases(s)
	}
	switch {
	case c.Name() == "ls" && len(c.Aliases) == 0:
		c.Aliases = []string{"list"}
	case c.Name() == "list" && c.Parent() != nil && c.Parent().Name() == "api" && len(c.Aliases) == 0:
		c.Aliases = []string{"ls"}
	}
}

// fixGroups gives commands that group subcommands the reference's usage line
// and turns an unknown subcommand into a usage error (CLI-USAGE-001).
func fixGroups(root *cobra.Command) {
	tmpl := strings.Replace(root.UsageTemplate(),
		"{{if .Runnable}}\n  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}\n  {{.CommandPath}} [command]{{end}}",
		"{{if .HasAvailableSubCommands}}\n  {{.CommandPath}} [command] [flags]{{else if .Runnable}}\n  {{.UseLine}}{{end}}", 1)
	root.SetUsageTemplate(tmpl)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, s := range c.Commands() {
			walk(s)
		}
		if c == root || !c.HasSubCommands() || c.Runnable() {
			return
		}
		c.Args = cobra.ArbitraryArgs
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return cmd.Help()
		}
	}
	walk(root)
}

// usageLine is the line printUsageHint shows for a command.
func usageLine(cmd *cobra.Command) string {
	if cmd.HasAvailableSubCommands() {
		return cmd.CommandPath() + " [command] [flags]"
	}
	return cmd.UseLine()
}

// notImplementedCmd stands for a command the reference lists but has not
// implemented (CLI-STUB-001).
func notImplementedCmd(use, short string) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return fmt.Errorf("command %q is not implemented", cmd.CommandPath())
		}}
}

// ---- no server (CLI-CONN-001) ---------------------------------------------

// noServerError rewrites a failed dial into a message that says what to do.
func noServerError(ep clientcore.Endpoint, isDefault, autostartOff bool, err error) error {
	// EINVAL is what connect gives for a path too long for a socket.
	if ep.Network != "unix" || !(errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EINVAL)) {
		return err
	}
	switch {
	case isDefault && autostartOff:
		return fmt.Errorf("no nemo server is listening on %s, and --autostart=false stops nemo from starting one", ep.Address)
	case isDefault:
		return fmt.Errorf("no nemo server is listening on %s; start one with: nemo server run", ep.Address)
	}
	return fmt.Errorf("no nemo server is listening on %s. nemo starts a server by itself only on your default socket, in %s, so it did not start one for this path.\nTo serve this path, run: nemo server run --listen %s",
		ep.Address, filepath.Dir(defaultEndpoint().Address), ep.Address)
}

// ---- shared helpers ---------------------------------------------------------

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// printReply prints a method's JSON result: indented on a terminal, one
// compact line otherwise, keeping the server's key order (CLI-API-002).
func printReply(w io.Writer, raw []byte) error {
	if isTerminal(w) {
		return printRaw(w, raw)
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return err
	}
	b.WriteByte('\n')
	_, err := w.Write(b.Bytes())
	return err
}

// readArgsObject reads ARGS: inline JSON, @PATH or - for stdin. It must be a
// JSON object; errors are usage errors (CLI-API-002).
func readArgsObject(cmd *cobra.Command, arg string) (map[string]any, error) {
	data := []byte(arg)
	switch {
	case arg == "-":
		b, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, exitErr(exitUsage, fmt.Errorf("reading ARGS from stdin: %w", err))
		}
		data = b
	case strings.HasPrefix(arg, "@"):
		b, err := os.ReadFile(arg[1:])
		if err != nil {
			return nil, exitErr(exitUsage, fmt.Errorf("reading ARGS from file %q: %w", arg[1:], err))
		}
		data = b
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, exitErr(exitUsage, fmt.Errorf("ARGS is not valid JSON: %w", err))
	}
	if dec.More() {
		return nil, exitErr(exitUsage, errors.New("ARGS holds more than one JSON value"))
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, exitErr(exitUsage, errors.New("ARGS has to be a JSON object"))
	}
	return m, nil
}

// resolveOneScoped is target.resolve with a full scope object.
func resolveOneScoped(ctx context.Context, c *clientcore.Conn, kinds []string, query string, scope map[string]string) (resolveResult, error) {
	req := map[string]any{"kinds": kinds, "queries": []string{query}}
	if len(scope) > 0 {
		req["scope"] = scope
	}
	var out struct {
		Results []resolveResult `json:"results"`
	}
	if err := c.Call(ctx, "target.resolve", req, &out); err != nil {
		return resolveResult{}, err
	}
	if len(out.Results) != 1 {
		return resolveResult{}, fmt.Errorf("target.resolve returned %d results", len(out.Results))
	}
	return out.Results[0], nil
}

func queryName(q string) string {
	if q == "" {
		return "default"
	}
	return fmt.Sprintf("%q", q)
}

// resolveBlockIn is resolveBlock with an optional window (-w): the block is
// looked for inside that window, and defaults to its focused block
// (CLI-IO-002).
func resolveBlockIn(ctx context.Context, c *clientcore.Conn, sess, win, blk string) (*target, error) {
	if win == "" {
		return resolveBlock(ctx, c, sess, blk)
	}
	// One request with a window scope, as the reference sends it.
	scope := map[string]string{"window": win}
	if s := sessionQuery(sess); s != "" {
		scope["session"] = s
	}
	r, err := resolveOneScoped(ctx, c, []string{"block"}, blk, scope)
	if err != nil {
		return nil, err
	}
	if r.Status != "resolved" && strings.HasPrefix(r.Reason, "window scope:") {
		// The window itself was not found or is ambiguous.
		return nil, exitErr(exitTarget, fmt.Errorf("block target %s not found: window %q %s", queryName(blk), win,
			strings.TrimPrefix(r.Reason, fmt.Sprintf("window scope: window %q ", win))))
	}
	if r.Status != "resolved" {
		return nil, exitErr(exitTarget, fmt.Errorf("block target %s %s", queryName(blk), statusText(r.Status)))
	}
	return r.Target, nil
}

// windowFlag reads -w where the command has it.
func windowFlag(cmd *cobra.Command) string {
	w, _ := cmd.Flags().GetString("window")
	return w
}

// resolveWindowDefault resolves a window query; an empty one is the window
// holding NEMO_BLOCK/REX_BLOCK, else the active window of the default
// session (CLI-RENAME-001).
func resolveWindowDefault(ctx context.Context, c *clientcore.Conn, sess, q string) (*target, error) {
	if q == "" && sess == "" {
		if b := env("BLOCK"); b != "" {
			if r, err := resolve(ctx, c, []string{"block"}, b, ""); err == nil && r.Status == "resolved" {
				if w, err := resolve(ctx, c, []string{"window"}, r.Target.WindowID, r.Target.SessionID); err == nil && w.Status == "resolved" {
					return w.Target, nil
				}
			}
		}
	}
	r, err := resolve(ctx, c, []string{"window"}, q, sessionQuery(sess))
	if err != nil {
		return nil, err
	}
	if r.Status != "resolved" {
		return nil, exitErr(exitTarget, fmt.Errorf("window target %s %s", queryName(q), statusText(r.Status)))
	}
	return r.Target, nil
}

// ---- window inspect -----------------------------------------------------------

func newWindowInspectCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "inspect [WINDOW]", Short: "Show one window and its panes", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := ""
			if len(args) > 0 {
				q = args[0]
			}
			sess, _ := cmd.Flags().GetString("session")
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				t, err := resolveWindowDefault(ctx, c, sess, q)
				if err != nil {
					return err
				}
				var att struct {
					View json.RawMessage `json:"view"`
				}
				if err := c.Call(ctx, "session.attach", map[string]string{"session_id": t.SessionID}, &att); err != nil {
					return err
				}
				return printWindow(cmd.OutOrStdout(), att.View, t.SessionID, t.WindowID, asJSON)
			})
		}}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

// printWindow writes one window of a session view (CLI-WINDOW-INSPECT-001).
func printWindow(w io.Writer, view json.RawMessage, sessionID, windowID string, asJSON bool) error {
	var v struct {
		Active  string            `json:"active_window_id"`
		Windows []json.RawMessage `json:"windows"`
	}
	if err := json.Unmarshal(view, &v); err != nil {
		return err
	}
	for _, raw := range v.Windows {
		var win struct {
			ID      string `json:"window_id"`
			Label   string `json:"label"`
			Focused string `json:"focused_block_id"`
			Zoomed  string `json:"zoomed_block_id"`
			Layers  []struct {
				Blocks []struct {
					ID     string `json:"block_id"`
					Label  string `json:"label"`
					Flavor string `json:"flavor"`
				} `json:"blocks"`
			} `json:"layers"`
		}
		if json.Unmarshal(raw, &win) != nil || win.ID != windowID {
			continue
		}
		if asJSON {
			sid, _ := json.Marshal(sessionID)
			body := bytes.TrimSpace(raw)
			out := []byte(`{"session_id":` + string(sid))
			if len(body) > 2 {
				out = append(out, ',')
			}
			out = append(out, body[1:]...)
			return printRaw(w, out)
		}
		zoomed := win.Zoomed
		if zoomed == "" {
			zoomed = "-"
		}
		var rows [][]string
		for _, l := range win.Layers {
			for _, b := range l.Blocks {
				rows = append(rows, []string{b.ID, b.Label, b.Flavor, fmt.Sprint(b.ID == win.Focused)})
			}
		}
		fmt.Fprintf(w, "window: %s\nsession: %s\nlabel: %s\nactive: %v\nfocused-block: %s\nzoomed-block: %s\nblocks: %d\n\n",
			safe(win.ID), safe(sessionID), safe(win.Label), win.ID == v.Active, safe(win.Focused), safe(zoomed), len(rows))
		table(w, "BLOCK\tLABEL\tFLAVOR\tFOCUSED", rows)
		return nil
	}
	return exitErr(exitTarget, fmt.Errorf("window %s is not in the session", windowID))
}

// ---- block types ----------------------------------------------------------------

func newBlockTypesCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "types", Short: "List the kinds of block the server can create", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "block_creator.list", map[string]any{})
				if err != nil {
					return err
				}
				if asJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					Creators []struct {
						Flavors []struct {
							Flavor      string `json:"flavor"`
							Title       string `json:"title"`
							Description string `json:"description"`
						} `json:"flavors"`
					} `json:"creators"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				var rows [][]string
				for _, cr := range out.Creators {
					for _, f := range cr.Flavors {
						rows = append(rows, []string{f.Flavor, f.Title, f.Description})
					}
				}
				sort.SliceStable(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
				table(cmd.OutOrStdout(), "FLAVOR\tTITLE\tDESCRIPTION", rows)
				return nil
			})
		}}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

// ---- api describe -------------------------------------------------------------

func newAPIDescribeCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "describe METHOD", Short: "Show one API method's schemas and notes", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "help.all", nil)
				if err != nil {
					return err
				}
				entry, err := findMethod(raw, args[0])
				if err != nil {
					return err
				}
				if asJSON {
					return printReply(cmd.OutOrStdout(), entry)
				}
				return describeMethod(cmd.OutOrStdout(), entry, args[0])
			})
		}}
	c.Flags().BoolVar(&asJSON, "json", false, "write the method's help entry as JSON")
	return c
}

// findMethod finds a method in help.all: first among the methods, then the
// block methods by their full name (CLI-API-001).
func findMethod(help []byte, name string) (json.RawMessage, error) {
	var h struct {
		Methods    []json.RawMessage `json:"methods"`
		BlockTypes []struct {
			Methods []json.RawMessage `json:"methods"`
		} `json:"block_types"`
	}
	if err := json.Unmarshal(help, &h); err != nil {
		return nil, err
	}
	var key struct {
		Name   string `json:"name"`
		Invoke struct {
			Method string `json:"method"`
		} `json:"invoke"`
	}
	for _, m := range h.Methods {
		if json.Unmarshal(m, &key) == nil && key.Name == name {
			return m, nil
		}
	}
	for _, bt := range h.BlockTypes {
		for _, m := range bt.Methods {
			key.Invoke.Method = ""
			if json.Unmarshal(m, &key) == nil && key.Invoke.Method == name {
				return m, nil
			}
		}
	}
	return nil, exitErr(exitTarget, fmt.Errorf("API method %q not found; see nemo api list", name))
}

// describeMethod prints a help entry for people.
func describeMethod(w io.Writer, entry json.RawMessage, name string) error {
	var e struct {
		Description string            `json:"description"`
		Input       json.RawMessage   `json:"input_schema"`
		Args        json.RawMessage   `json:"args_schema"`
		Output      json.RawMessage   `json:"output_schema"`
		Request     json.RawMessage   `json:"request_example"`
		Response    json.RawMessage   `json:"response_example"`
		Notes       []json.RawMessage `json:"validation_notes"`
	}
	if err := json.Unmarshal(entry, &e); err != nil {
		return err
	}
	var b strings.Builder
	if e.Description != "" {
		b.WriteString(safe(e.Description) + "\n\n")
	}
	b.WriteString("Method: " + safe(name) + "\n")
	section := func(title string, raw json.RawMessage) {
		if len(raw) == 0 || string(raw) == "null" {
			return
		}
		b.WriteString("\n" + title + ":\n")
		var s string
		if json.Unmarshal(raw, &s) == nil {
			b.WriteString(safe(s) + "\n") // examples are stored as text
			return
		}
		var ind bytes.Buffer
		if json.Indent(&ind, raw, "", "  ") != nil {
			ind.Reset()
			ind.Write(raw)
		}
		b.WriteString(ind.String() + "\n")
	}
	input := e.Input
	if len(input) == 0 {
		input = e.Args
	}
	section("Input schema", input)
	section("Output schema", e.Output)
	section("Request example", e.Request)
	section("Response example", e.Response)
	if len(e.Notes) > 0 {
		b.WriteString("\nValidation notes:\n")
		for _, n := range e.Notes {
			var s string
			if json.Unmarshal(n, &s) != nil {
				s = string(n)
			}
			b.WriteString("- " + safe(s) + "\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ---- clients ------------------------------------------------------------------

type clientEntry struct {
	ID   string `json:"client_id"`
	Info struct {
		Kind     string `json:"kind"`
		Platform string `json:"platform"`
		Name     string `json:"name"`
		Version  string `json:"version"`
		Label    string `json:"label"`
	} `json:"info"`
	Principal struct {
		Display   string `json:"display"`
		Transport string `json:"transport"`
	} `json:"principal"`
	ConnectedAt string   `json:"connected_at"`
	State       string   `json:"connection_state"`
	SessionIDs  []string `json:"session_ids"`
}

func (e clientEntry) program() string {
	return strings.TrimSpace(e.Info.Name + " " + e.Info.Version)
}

func (e clientEntry) age(now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, e.ConnectedAt)
	if err != nil {
		return "-"
	}
	return age(now.Sub(t)) + " ago"
}

func newClientCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "client", Short: "Look at the programs connected to the server",
		Long: `Look at the programs connected to the server.

Every connection to the server is a client: an app, an attached terminal, or
a command such as this one. A client reports its kind, name and version when
it connects, and may carry a label for people to recognise it by.`}

	var sess string
	var all, asJSON, quiet, short bool
	ls := &cobra.Command{Use: "ls", Aliases: []string{"list"}, Short: "List the connected clients", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				req := map[string]any{}
				if sess != "" {
					sid, err := resolveSession(ctx, c, sess)
					if err != nil {
						return err
					}
					req["session_id"] = sid
				}
				raw, err := c.CallRaw(ctx, "client.list", req)
				if err != nil {
					return err
				}
				if asJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					Clients []clientEntry `json:"clients"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				now := time.Now()
				var rows [][]string
				for _, cl := range out.Clients {
					if cl.Info.Kind == "cli" && !all {
						continue
					}
					if quiet {
						fmt.Fprintln(cmd.OutOrStdout(), safe(cl.ID))
						continue
					}
					who := cl.Principal.Display + " over " + cl.Principal.Transport
					if cl.ID == c.Welcome.Client.ID {
						who += " (you)"
					}
					id := cl.ID
					if short {
						id = shortID(id)
					}
					rows = append(rows, []string{cl.Info.Label, cl.program(), cl.Info.Kind, who, cl.age(now), id})
				}
				if !quiet {
					table(cmd.OutOrStdout(), "LABEL\tCLIENT\tKIND\tPRINCIPAL\tAGE\tID", rows)
				}
				return nil
			})
		}}
	ls.Flags().StringVarP(&sess, "session", "s", "", "list only clients attached to session SESSION")
	ls.Flags().BoolVar(&all, "all", false, "also list command line clients")
	ls.Flags().BoolVar(&asJSON, "json", false, "write the server's reply as JSON")
	ls.Flags().BoolVarP(&quiet, "quiet", "q", false, "print full client IDs only")
	ls.Flags().BoolVar(&short, "short", true, "shorten IDs (--short=false prints them whole)")

	var inspJSON bool
	inspect := &cobra.Command{Use: "inspect [CLIENT]", Short: "Show one client", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := g.client
			if q == "" {
				q = env("CLIENT")
			}
			if len(args) > 0 {
				q = args[0]
			}
			return g.run(cmd, false, func(ctx context.Context, c *clientcore.Conn) error {
				raw, err := c.CallRaw(ctx, "target.resolve", map[string]any{"kinds": []string{"client"}, "queries": []string{q}})
				if err != nil {
					return err
				}
				var res struct {
					Results []struct {
						Status string `json:"status"`
						Target struct {
							ClientID string `json:"client_id"`
						} `json:"target"`
					} `json:"results"`
				}
				if err := json.Unmarshal(raw, &res); err != nil || len(res.Results) != 1 {
					return fmt.Errorf("unexpected target.resolve reply")
				}
				if st := res.Results[0].Status; st != "resolved" {
					if q == "" && st == "not_found" {
						return exitErr(exitTarget, errors.New("client target default not found: no client of kind app is connected"))
					}
					return exitErr(exitTarget, fmt.Errorf("client target %s %s", queryName(q), statusText(st)))
				}
				raw, err = c.CallRaw(ctx, "client.inspect", map[string]string{"client_id": res.Results[0].Target.ClientID})
				if err != nil {
					return err
				}
				if inspJSON {
					return printRaw(cmd.OutOrStdout(), raw)
				}
				var out struct {
					Client clientEntry `json:"client"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				return printClient(cmd.OutOrStdout(), out.Client, time.Now())
			})
		}}
	inspect.Flags().BoolVar(&inspJSON, "json", false, "write JSON")
	cmd.AddCommand(ls, inspect)
	return cmd
}

// printClient writes client inspect's text form (CLI-CLIENT-002).
func printClient(w io.Writer, cl clientEntry, now time.Time) error {
	label := cl.Info.Label
	if label == "" {
		label = "-"
	}
	sessions := "-"
	if len(cl.SessionIDs) > 0 {
		var s []string
		for _, id := range cl.SessionIDs {
			s = append(s, "…"+shortID(id))
		}
		sessions = strings.Join(s, ", ")
	}
	lines := [][2]string{
		{"label", label}, {"client", cl.program()}, {"kind", cl.Info.Kind}, {"platform", cl.Info.Platform},
		{"principal", cl.Principal.Display + " over " + cl.Principal.Transport},
		{"connected", cl.age(now)}, {"state", cl.State}, {"sessions", sessions}, {"id", cl.ID},
	}
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "%-12s%s\n", l[0]+":", safe(l[1]))
	}
	_, err := io.WriteString(w, b.String())
	return err
}
