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
	"path/filepath"
	"sort"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// listFlags are the output flags every listing takes (CLI-LS-001).
type listFlags struct {
	asJSON bool
	quiet  bool
	short  bool
}

func (f *listFlags) add(c *cobra.Command, what string) {
	c.Flags().BoolVar(&f.asJSON, "json", false, "write the "+what+" as JSON")
	c.Flags().BoolVarP(&f.quiet, "quiet", "q", false, "print nothing but full IDs, one per line")
	c.Flags().BoolVar(&f.short, "short", true, "shorten IDs (--short=false prints them whole)")
	c.MarkFlagsMutuallyExclusive("json", "quiet")
}

// id is how a table shows an ID: its last six digits unless --short=false.
func (f *listFlags) id(full string) string {
	if f.short {
		return shortID(full)
	}
	return full
}

type sessionRef struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

func listSessionRefs(ctx context.Context, c *clientcore.Conn) ([]sessionRef, json.RawMessage, error) {
	raw, err := c.CallRaw(ctx, "session.list", nil)
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Sessions []sessionRef `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, err
	}
	return out.Sessions, raw, nil
}

// listSessions is ls and session ls (CLI-LS-001).
func listSessions(cmd *cobra.Command, g *globals, f *listFlags) error {
	return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
		ss, raw, err := listSessionRefs(ctx, c)
		if err != nil {
			return err
		}
		w := cmd.OutOrStdout()
		switch {
		case f.asJSON:
			return printRaw(w, raw)
		case f.quiet:
			for _, s := range ss {
				fmt.Fprintln(w, safe(s.SessionID))
			}
			return nil
		}
		var rows [][]string
		for _, s := range ss {
			rows = append(rows, []string{s.Label, f.id(s.SessionID)})
		}
		table(w, "LABEL\tID", rows)
		return nil
	})
}

// sameServer reports whether two server addresses name the same socket.
func sameServer(a, b string) bool {
	ea, err1 := clientcore.ParseEndpoint(a)
	eb, err2 := clientcore.ParseEndpoint(b)
	return err1 == nil && err2 == nil && filepath.Clean(ea.Address) == filepath.Clean(eb.Address)
}

// paneContext is the pane the command runs in, as a target.resolve
// context: NEMO_BLOCK/REX_BLOCK and NEMO_SESSION/REX_SESSION when they look
// like IDs of their kind, and only when NEMO_SERVER/REX_SERVER names the
// server in use (CLI-LS-004). It is nil otherwise.
func (g *globals) paneContext() map[string]string {
	srv := env("SERVER")
	if srv == "" {
		return nil
	}
	ep, _, err := g.endpoint()
	if err != nil || !sameServer(srv, ep.String()) {
		return nil
	}
	pc := map[string]string{}
	if b := env("BLOCK"); strings.HasPrefix(b, "block:") {
		pc["block_id"] = b
	}
	if s := env("SESSION"); strings.HasPrefix(s, "session:") {
		pc["session_id"] = s
	}
	if len(pc) == 0 {
		return nil
	}
	return pc
}

// resolveIn is resolve with a pane context (TREE-M-RESOLVE-006).
func resolveIn(ctx context.Context, c *clientcore.Conn, kind, query, scopeSession string, pc map[string]string) (resolveResult, error) {
	req := map[string]any{"kinds": []string{kind}, "queries": []string{query}}
	if pc != nil {
		req["context"] = pc
	}
	if scopeSession != "" {
		req["scope"] = map[string]string{"session": scopeSession}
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

// listScope is what window ls and block ls list (CLI-LS-003).
type listScope struct {
	sessions    []sessionRef
	every       bool   // listing every session, not one picked out
	showSession bool   // the table starts with a SESSION column
	windowID    string // -w: only this window
}

var errJSONOneSession = errors.New("--json describes a single session; choose it with -s SESSION")

func jsonNeedsOneSession(cmd *cobra.Command) error {
	return exitErr(exitUsage, fmt.Errorf("%s %w", cmd.CommandPath(), errJSONOneSession))
}

// scopeFor works out which sessions to list from -s, -A, -w and the pane
// context (CLI-LS-003, CLI-LS-004).
func scopeFor(ctx context.Context, c *clientcore.Conn, g *globals, sessFlag, winFlag string, all bool) (*listScope, error) {
	pc := g.paneContext()
	sc := &listScope{}
	one := ""
	if !all {
		if sessFlag != "" {
			sid, err := resolveSession(ctx, c, sessFlag)
			if err != nil {
				return nil, err
			}
			one = sid
		} else {
			r, err := resolveIn(ctx, c, "session", "", "", pc)
			if err != nil {
				return nil, err
			}
			switch r.Status {
			case "resolved":
				one = r.Target.SessionID
			case "ambiguous":
				// Several sessions and none picked out: list them all.
			default:
				return nil, r.failure("session")
			}
		}
	}
	ss, _, err := listSessionRefs(ctx, c)
	if err != nil {
		return nil, err
	}
	if one == "" {
		sc.every, sc.sessions, sc.showSession = true, ss, len(ss) > 1
	} else {
		for _, s := range ss {
			if s.SessionID == one {
				sc.sessions = append(sc.sessions, s)
			}
		}
	}
	if winFlag != "" {
		scope := one
		if scope == "" {
			scope = sessFlag
		}
		r, err := resolveIn(ctx, c, "window", winFlag, scope, pc)
		if err != nil {
			return nil, err
		}
		if r.Status != "resolved" {
			return nil, r.failure("window")
		}
		sc.windowID = r.Target.WindowID
		var keep []sessionRef
		for _, s := range sc.sessions {
			if s.SessionID == r.Target.SessionID {
				keep = append(keep, s)
			}
		}
		sc.sessions = keep
	}
	return sc, nil
}

// views reads the view of each listed session: by attaching to the one
// session, or after following every session (CLI-LS-003).
func views(ctx context.Context, c *clientcore.Conn, sc *listScope) ([]json.RawMessage, error) {
	if sc.every {
		if err := c.Call(ctx, "session.attach_all", map[string]string{"event_scope": "session"}, nil); err != nil {
			return nil, err
		}
	}
	var out []json.RawMessage
	for _, s := range sc.sessions {
		if !sc.every {
			var att struct {
				View json.RawMessage `json:"view"`
			}
			if err := c.Call(ctx, "session.attach", map[string]string{"session_id": s.SessionID}, &att); err != nil {
				return nil, err
			}
			out = append(out, att.View)
			continue
		}
		raw, err := c.CallRaw(ctx, "session.view", map[string]string{"session_id": s.SessionID})
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

// lsView is the part of a view the listings read.
type lsView struct {
	Active  string `json:"active_window_id"`
	Windows []struct {
		ID     string `json:"window_id"`
		Label  string `json:"label"`
		Layers []struct {
			Blocks []json.RawMessage `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

// withWindows makes sure a view printed as JSON lists its windows, as an
// empty array for a session without any (CLI-LS-002).
func withWindows(view json.RawMessage) json.RawMessage {
	var probe map[string]json.RawMessage
	if json.Unmarshal(view, &probe) != nil {
		return view
	}
	if _, ok := probe["windows"]; ok {
		return view
	}
	t := bytes.TrimRight(view, " \n\t")
	if !bytes.HasSuffix(t, []byte("}")) {
		return view
	}
	out := append([]byte{}, t[:len(t)-1]...)
	if len(probe) > 0 {
		out = append(out, ',')
	}
	return append(out, []byte(`"windows":[]}`)...)
}

func newWindowLsCmd(g *globals) *cobra.Command {
	var sess string
	var all bool
	var f listFlags
	c := &cobra.Command{Use: "ls", Short: "List windows", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all && f.asJSON {
				return jsonNeedsOneSession(cmd)
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				sc, err := scopeFor(ctx, c, g, sess, "", all)
				if err != nil {
					return err
				}
				if sc.every && f.asJSON {
					return jsonNeedsOneSession(cmd)
				}
				return windowRows(ctx, cmd.OutOrStdout(), c, sc, &f)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().BoolVarP(&all, "all", "A", false, "list the windows of all sessions")
	f.add(c, "view")
	return c
}

func windowRows(ctx context.Context, w io.Writer, c *clientcore.Conn, sc *listScope, f *listFlags) error {
	header := "#\tLABEL\tID\tBLOCKS\tACTIVE"
	if sc.showSession {
		header = "SESSION\t" + header
	}
	vs, err := views(ctx, c, sc)
	if err != nil {
		return err
	}
	var rows [][]string
	for i, s := range sc.sessions {
		raw := vs[i]
		var v lsView
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if f.asJSON {
			return printRaw(w, withWindows(raw))
		}
		for i, win := range v.Windows {
			if f.quiet {
				fmt.Fprintln(w, safe(win.ID))
				continue
			}
			n := 0
			for _, l := range win.Layers {
				n += len(l.Blocks)
			}
			act := ""
			if win.ID == v.Active {
				act = "*"
			}
			row := []string{fmt.Sprint(i + 1), win.Label, f.id(win.ID), fmt.Sprint(n), act}
			if sc.showSession {
				row = append([]string{s.Label}, row...)
			}
			rows = append(rows, row)
		}
	}
	if !f.quiet {
		table(w, header, rows)
	}
	return nil
}

func newBlockLsCmd(g *globals) *cobra.Command {
	var sess, win string
	var all bool
	var f listFlags
	c := &cobra.Command{Use: "ls", Short: "List panes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all && f.asJSON {
				return jsonNeedsOneSession(cmd)
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				sc, err := scopeFor(ctx, c, g, sess, win, all)
				if err != nil {
					return err
				}
				if sc.every && f.asJSON {
					return jsonNeedsOneSession(cmd)
				}
				return blockRows(ctx, cmd.OutOrStdout(), c, sc, &f)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "list only the panes of window `WINDOW`")
	c.Flags().BoolVarP(&all, "all", "A", false, "list the panes of all sessions")
	f.add(c, "panes")
	return c
}

type lsBlock struct {
	BlockID   string `json:"block_id"`
	Label     string `json:"label"`
	Flavor    string `json:"flavor"`
	Placement string `json:"placement"`
	WindowID  string `json:"window_id"`
	Owner     string `json:"owner"`
}

func blockRows(ctx context.Context, w io.Writer, c *clientcore.Conn, sc *listScope, f *listFlags) error {
	header := "WINDOW\tID\tFLAVOR\tLABEL\tPLACEMENT\tOWNER"
	if sc.showSession {
		header = "SESSION\t" + header
	}
	vs, err := views(ctx, c, sc)
	if err != nil {
		return err
	}
	var rows [][]string
	for i, s := range sc.sessions {
		var v lsView
		if err := json.Unmarshal(vs[i], &v); err != nil {
			return err
		}
		raw, err := c.CallRaw(ctx, "session.list_blocks", map[string]string{"session_id": s.SessionID})
		if err != nil {
			return err
		}
		var list struct {
			Blocks []json.RawMessage `json:"blocks"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		ord := map[string]int{}
		for i, win := range v.Windows {
			ord[win.ID] = i + 1
		}
		kept := []json.RawMessage{}
		for _, br := range list.Blocks {
			var b lsBlock
			if json.Unmarshal(br, &b) != nil {
				continue
			}
			if sc.windowID != "" && b.WindowID != sc.windowID {
				continue
			}
			kept = append(kept, br)
			if f.quiet {
				fmt.Fprintln(w, safe(b.BlockID))
				continue
			}
			winCol := "-" // a detached block (TREE-DETACHED-001)
			if b.WindowID != "" {
				winCol = fmt.Sprint(ord[b.WindowID])
			}
			owner := "-"
			if b.Owner != "" {
				owner = f.id(b.Owner)
			}
			row := []string{winCol, f.id(b.BlockID), b.Flavor, b.Label, b.Placement, owner}
			if sc.showSession {
				row = append([]string{s.Label}, row...)
			}
			rows = append(rows, row)
		}
		if f.asJSON {
			if sc.windowID == "" {
				return printRaw(w, raw)
			}
			out, err := json.Marshal(map[string]any{"blocks": kept})
			if err != nil {
				return err
			}
			return printRaw(w, out)
		}
	}
	if !f.quiet {
		table(w, header, rows)
	}
	return nil
}

// ---- block inspect ------------------------------------------------------------

func newBlockInspectCmd(g *globals) *cobra.Command {
	var sess string
	var asJSON bool
	c := &cobra.Command{Use: "inspect [BLOCK]", Short: "Describe a pane", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return blockArgCmd(cmd, g, sess, args, func(ctx context.Context, c *clientcore.Conn, t *target) error {
				raw, err := c.CallRaw(ctx, "session.describe_block", map[string]string{"session_id": t.SessionID, "block_id": t.BlockID})
				if err != nil {
					return err
				}
				var d struct {
					Block json.RawMessage `json:"block"`
					API   json.RawMessage `json:"api"`
				}
				if err := json.Unmarshal(raw, &d); err != nil {
					return err
				}
				if asJSON {
					sid, _ := json.Marshal(t.SessionID)
					var b bytes.Buffer
					b.WriteString(`{"session_id":`)
					b.Write(sid)
					b.WriteString(`,"block":`)
					b.Write(orNull(d.Block))
					b.WriteString(`,"api":`)
					b.Write(orNull(d.API))
					b.WriteString("}")
					return printRaw(cmd.OutOrStdout(), b.Bytes())
				}
				return printBlockInspect(cmd.OutOrStdout(), t.SessionID, d.Block, d.API)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().StringP("window", "w", "", "look for the pane in window `WINDOW`")
	c.Flags().BoolVar(&asJSON, "json", false, "write the pane and its API as JSON")
	return c
}

func orNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

// printBlockInspect writes block inspect's text form (CLI-BLOCK-INSPECT-001).
func printBlockInspect(w io.Writer, sessionID string, blockRaw, apiRaw json.RawMessage) error {
	var b struct {
		lsBlock
		Creator string `json:"creator_name"`
		HostID  string `json:"host_id"`
	}
	_ = json.Unmarshal(blockRaw, &b)
	var api struct {
		Methods map[string]struct {
			Description string `json:"description"`
			Actions     []struct {
				Name  string `json:"name"`
				Title string `json:"title"`
			} `json:"actions"`
		} `json:"methods"`
		Events map[string]json.RawMessage `json:"events"`
	}
	_ = json.Unmarshal(apiRaw, &api)
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	owner := "-"
	if b.Owner != "" {
		owner = "…" + shortID(b.Owner)
	}
	var out strings.Builder
	for _, l := range [][2]string{
		{"block", b.BlockID}, {"session", sessionID}, {"label", b.Label}, {"creator", b.Creator},
		{"flavor", b.Flavor}, {"host", b.HostID}, {"placement", b.Placement}, {"owner", owner},
		{"window", dash(b.WindowID)}, {"methods", fmt.Sprint(len(api.Methods))}, {"events", fmt.Sprint(len(api.Events))},
	} {
		fmt.Fprintf(&out, "%s: %s\n", l[0], safe(l[1]))
	}
	out.WriteString("\n")
	if _, err := io.WriteString(w, out.String()); err != nil {
		return err
	}
	names := make([]string, 0, len(api.Methods))
	for n := range api.Methods {
		names = append(names, n)
	}
	sort.Strings(names)
	var rows [][]string
	for _, n := range names {
		m := api.Methods[n]
		rows = append(rows, []string{n, m.Description})
		for _, a := range m.Actions {
			rows = append(rows, []string{"  action " + a.Name, a.Title})
		}
	}
	table(w, "METHOD\tDESCRIPTION", rows)
	events := make([]string, 0, len(api.Events))
	for n := range api.Events {
		events = append(events, n)
	}
	sort.Strings(events)
	out.Reset()
	out.WriteString("\nEVENT\n")
	for _, e := range events {
		out.WriteString(safe(e) + "\n")
	}
	_, err := io.WriteString(w, out.String())
	return err
}
