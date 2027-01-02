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
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// listFlags are the output flags every listing takes (CLI-LS-001).
type listFlags struct {
	host   string
	local  bool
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
// context: NEMO_BLOCK/REX_BLOCK and NEMO_SESSION/REX_SESSION when each is an
// ID of its kind (a UUID after "block:" or "session:", sent in its canonical
// form), and only when NEMO_SERVER/REX_SERVER names the server in use
// (CLI-CTX-001). It is nil otherwise.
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
	if b := paneID("block", env("BLOCK")); b != "" {
		pc["block_id"] = b
	}
	if s := paneID("session", env("SESSION")); s != "" {
		pc["session_id"] = s
	}
	if len(pc) == 0 {
		return nil
	}
	return pc
}

// paneID is v in canonical form when it is KIND: followed by a UUID in any
// form uuid.Parse takes, and "" otherwise.
func paneID(kind, v string) string {
	rest, ok := strings.CutPrefix(v, kind+":")
	if !ok {
		return ""
	}
	u, err := uuid.Parse(rest)
	if err != nil {
		return ""
	}
	return kind + ":" + u.String()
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
			r, err := resolve(ctx, c, []string{"session"}, "", "")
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
		r, err := resolve(ctx, c, []string{"window"}, winFlag, scope)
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
				filter := f
				filter.host, err = blockHost(ctx, c, f.host)
				if err != nil {
					return err
				}
				return blockRows(ctx, cmd.OutOrStdout(), c, sc, &filter)
			})
		}}
	c.Flags().StringVarP(&sess, "session", "s", "", "act on session `SESSION`")
	c.Flags().StringVarP(&win, "window", "w", "", "list only the panes of window `WINDOW`")
	c.Flags().BoolVarP(&all, "all", "A", false, "list the panes of all sessions")
	c.Flags().StringVarP(&f.host, "host", "H", "", "list blocks on HOST")
	c.Flags().BoolVar(&f.local, "local", false, "list only local blocks")
	c.MarkFlagsMutuallyExclusive("host", "local")
	f.add(c, "panes")
	return c
}

type lsBlock struct {
	Host         string
	Availability *struct{ State string }
	BlockID      string `json:"block_id"`
	Label        string `json:"label"`
	Flavor       string `json:"flavor"`
	Placement    string `json:"placement"`
	WindowID     string `json:"window_id"`
	Owner        string `json:"owner"`
}

func blockRows(ctx context.Context, w io.Writer, c *clientcore.Conn, sc *listScope, f *listFlags) error {
	header := "WINDOW\tID\tFLAVOR\tLABEL\tPLACEMENT\tSTATE\tOWNER"
	showHost := false
	var hostLabels map[string]string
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
			if f.host != "" && b.Host != f.host || f.local && b.Host != "" {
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
			state := "running"
			if b.Availability != nil && b.Availability.State != "" {
				state = b.Availability.State
			}
			row := []string{winCol, f.id(b.BlockID), b.Flavor, b.Label}
			if b.Host != "" && !showHost {
				showHost = true
				hostLabels = serverHostLabels(ctx, c)
				header = strings.Replace(header, "\tPLACEMENT", "\tHOST\tPLACEMENT", 1)
				for i := range rows {
					j := len(rows[i]) - 3
					rows[i] = append(rows[i], "")
					copy(rows[i][j+1:], rows[i][j:])
					rows[i][j] = "-"
				}
			}
			if showHost {
				host := "-"
				if b.Host != "" {
					host = hostLabels[b.Host]
					if host == "" {
						host = f.id(b.Host)
					}
				}
				row = append(row, host)
			}
			row = append(row, b.Placement, state, owner)
			if sc.showSession {
				row = append([]string{s.Label}, row...)
			}
			rows = append(rows, row)
		}
		if f.asJSON {
			if sc.windowID == "" && f.host == "" && !f.local {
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
				var live *inspectShortcuts
				var api inspectAPI
				if json.Unmarshal(d.API, &api) == nil {
					if _, ok := api.Methods["shortcuts"]; ok {
						var v inspectShortcuts
						req := map[string]any{"session_id": t.SessionID, "block_id": t.BlockID, "method": "shortcuts", "args": map[string]any{}}
						if c.Call(ctx, "block.method", req, &v) == nil {
							live = &v
						}
					}
				}
				var rb struct{ Host string }
				if json.Unmarshal(d.Block, &rb) == nil && rb.Host != "" {
					api.hostLabel = serverHostLabels(ctx, c)[rb.Host]
				}
				return printBlockDetails(cmd.OutOrStdout(), t.SessionID, d.Block, api, live)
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
	var api inspectAPI
	if err := json.Unmarshal(apiRaw, &api); err != nil {
		return err
	}
	return printBlockDetails(w, sessionID, blockRaw, api, nil)
}

func printBlockDetails(w io.Writer, sessionID string, blockRaw json.RawMessage, api inspectAPI, live *inspectShortcuts) error {
	var b struct {
		lsBlock
		Creator string `json:"creator_name"`
		HostID  string `json:"host_id"`
	}
	_ = json.Unmarshal(blockRaw, &b)
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	host := b.Host
	if api.hostLabel != "" {
		host = api.hostLabel + " (" + host + ")"
	}
	owner := "-"
	if b.Owner != "" {
		owner = "…" + shortID(b.Owner)
	}
	var out strings.Builder
	for _, l := range [][2]string{
		{"block", b.BlockID}, {"session", sessionID}, {"label", b.Label}, {"creator", b.Creator},
		{"flavor", b.Flavor}, {"host", dash(host)}, {"host_id", dash(b.HostID)}, {"placement", b.Placement}, {"owner", owner},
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
	api.printActions(w, b.Creator, names, live)
	var rows [][]string
	for _, n := range names {
		rows = append(rows, []string{n, api.Methods[n].Description})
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
