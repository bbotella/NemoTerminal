// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// nemo hosts (spec/features/019-remote-hosts, HOSTS-CLI-*): the host list of
// your home server, and -S LABEL.

// ---- the home server --------------------------------------------------------

type homeInfo struct {
	ep          clientcore.Endpoint
	thisMachine bool
	label       string
}

// home is the server whose host list counts: NEMO_HOME or REX_HOME, else
// this machine's own (HOSTS-CLI-001). -S and NEMO_SERVER do not change it.
func (g *globals) home() (homeInfo, error) {
	s := env("HOME")
	if s == "" {
		return homeInfo{ep: defaultEndpoint(), thisMachine: true}, nil
	}
	ep, err := parseAddress(s)
	if err != nil {
		return homeInfo{}, exitErr(exitUsage, fmt.Errorf("NEMO_HOME: %w", err))
	}
	h := homeInfo{ep: ep, thisMachine: ep == defaultEndpoint()}
	if !h.thisMachine {
		if ep.Network == localipc.Network {
			h.label = filepath.Base(ep.Address)
		} else {
			h.label = strings.TrimPrefix(ep.Address, "ssh://")
		}
	}
	return h, nil
}

// parseAddress reads an address and fills in where ssh forwards go.
func parseAddress(s string) (clientcore.Endpoint, error) {
	ep, err := clientcore.ParseEndpoint(s)
	if ep.Network == "plugin" || ep.Network == "web" {
		ep.NetworkSocket = defaultEndpoint().Address
	}
	if ep.Network == "ssh" {
		ep.SSHDir = filepath.Join(defaultRuntimeDir(), "ssh")
		ep.SSHCache = filepath.Join(ep.SSHDir, "sockets.json")
	}
	return ep, err
}

// isLabel tells a host label from an address (HOSTS-CLI-006).
func isLabel(s string) bool {
	return s != "" && !strings.HasPrefix(s, localipc.PipePrefix) && !strings.Contains(s, ":") && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, ".")
}

func (g *globals) dialHome(ctx context.Context) (*clientcore.Conn, homeInfo, error) {
	h, err := g.home()
	if err != nil {
		return nil, h, err
	}
	c, err := g.dialEndpoint(ctx, h.ep, h.thisMachine, true)
	return c, h, err
}

// ---- the list ---------------------------------------------------------------

type hostEntry struct {
	paired []string
	raw    json.RawMessage
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Eps    []string `json:"endpoints"`
	Source string   `json:"source"`
}

type hostList struct {
	Hosts []hostEntry
	Diags []struct {
		Severity string `json:"severity"`
		Source   string `json:"source"`
		Message  string `json:"message"`
	}
}

func fetchHosts(ctx context.Context, c *clientcore.Conn) (*hostList, error) {
	raw, err := c.CallRaw(ctx, "hosts.list", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Hosts       []json.RawMessage `json:"hosts"`
		Diagnostics json.RawMessage   `json:"diagnostics"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	l := &hostList{}
	_ = json.Unmarshal(r.Diagnostics, &l.Diags)
	for _, h := range r.Hosts {
		e := hostEntry{raw: h}
		_ = json.Unmarshal(h, &e)
		l.Hosts = append(l.Hosts, e)
	}
	return l, nil
}

func (l *hostList) find(label string) *hostEntry {
	for i := range l.Hosts {
		if strings.EqualFold(l.Hosts[i].Label, label) {
			return &l.Hosts[i]
		}
	}
	return nil
}

func noSuchHost(label string) error {
	return exitErr(1, fmt.Errorf("no host has that label: %q", label))
}

// ---- -S LABEL ---------------------------------------------------------------

// dialLabel reaches the host called label: each of its endpoints in turn,
// the first that answers (HOSTS-CLI-006).
func (g *globals) dialLabel(ctx context.Context, label string) (*clientcore.Conn, error) {
	hc, _, err := g.dialHome(ctx)
	if err != nil {
		return nil, err
	}
	list, err := fetchHosts(ctx, hc)
	hc.Close()
	if err != nil {
		return nil, err
	}
	h := list.find(label)
	if h == nil {
		return nil, &unreachable{fmt.Errorf("no host has the label %q, and nemo reaches other servers only by a socket path or an ssh:// address", label)}
	}
	var msgs []string
	info := g.clientInfo()
	for _, s := range h.Eps {
		ep, err := parseAddress(s)
		if err == nil {
			var c *clientcore.Conn
			if c, err = clientcore.Dial(ctx, ep, info); err == nil {
				g.resolved = &ep
				rememberPane(c, g.paneContext())
				return c, nil
			}
		}
		msgs = append(msgs, fmt.Sprintf("  %s: %s", s, checkDetail(err)))
	}
	return nil, &unreachable{fmt.Errorf("host %q could not be reached:\n%s", h.Label, strings.Join(msgs, "\n"))}
}

// ---- commands -----------------------------------------------------------------

func newHostsCmd(g *globals) *cobra.Command {
	var asJSON bool
	list := func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := g.ctx(cmd.Context())
		defer cancel()
		c, h, err := g.dialHome(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		l, err := fetchHosts(ctx, c)
		if err != nil {
			return err
		}
		if h.thisMachine {
			for i, entry := range l.Hosts {
				for _, ep := range entry.Eps {
					if clientcore.BrokerName(ep) != "pair" {
						continue
					}
					var check struct {
						Here bool `json:"here"`
					}
					if c.Call(ctx, "nemo.pair.here", map[string]string{"endpoint": ep}, &check) == nil && check.Here {
						l.Hosts[i].paired = append(l.Hosts[i].paired, ep)
					}
				}
			}
		}
		return printHosts(cmd, h, l, asJSON)
	}
	cmd := &cobra.Command{
		Use:   "hosts",
		Short: "Keep a list of other servers, each under a label",
		Long: "Your home server keeps a list of other servers, by label; give a label to -S to reach one.\n" +
			"Your home is this machine's server unless NEMO_HOME (or REX_HOME) names another. This\n" +
			"command always works on the home's list, whatever -S or NEMO_SERVER say.",
		Args: cobra.NoArgs,
		RunE: list,
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	lc := &cobra.Command{Use: "list", Short: "List your hosts", Args: cobra.NoArgs, RunE: list}
	lc.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	cmd.AddCommand(lc, newHostsAddCmd(g), newHostsEditCmd(g), newHostsRemoveCmd(g), newHostsCheckCmd(g))
	return cmd
}

func printHosts(cmd *cobra.Command, h homeInfo, l *hostList, asJSON bool) error {
	warnings := []string{}
	for _, d := range l.Diags {
		warnings = append(warnings, strings.TrimPrefix(d.Source+": ", ": ")+d.Message)
	}
	if asJSON {
		type item struct {
			Host   json.RawMessage `json:"host"`
			From   string          `json:"from"`
			Held   bool            `json:"held"`
			Paired []string        `json:"paired_here,omitempty"`
		}
		items := []item{}
		for _, e := range l.Hosts {
			items = append(items, item{Host: e.raw, From: "home", Held: false, Paired: e.paired})
		}
		return printJSON(cmd.OutOrStdout(), map[string]any{
			"home":     map[string]any{"label": h.label, "endpoint": h.ep.String(), "this_machine": h.thisMachine, "reached": true},
			"hosts":    items,
			"warnings": warnings,
		})
	}
	for _, w := range warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	if len(l.Hosts) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No hosts. Add one with: nemo hosts add LABEL ENDPOINT")
		return nil
	}
	header := "LABEL\tENDPOINTS\tSOURCE"
	if !h.thisMachine {
		header = "LABEL\tENDPOINTS\tFROM\tSOURCE"
	}
	var rows [][]string
	for _, e := range l.Hosts {
		src := e.Source
		if src == "" {
			src = "stored"
		}
		row := []string{e.Label, strings.Join(e.Eps, ", ")}
		if !h.thisMachine {
			row = append(row, h.label)
		}
		rows = append(rows, append(row, src))
	}
	table(cmd.OutOrStdout(), header, rows)
	return nil
}

// putHost stores raw on the home server, saying so on success.
func putHost(ctx context.Context, cmd *cobra.Command, c *clientcore.Conn, h homeInfo, raw json.RawMessage, verb, label string) error {
	if _, err := c.CallRaw(ctx, "hosts.put", map[string]any{"host": raw}); err != nil {
		return err
	}
	if h.thisMachine {
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s.\n", verb, label)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s to %s.\n", verb, label, h.label)
	}
	return nil
}

func newHostsAddCmd(g *globals) *cobra.Command {
	var icon string
	c := &cobra.Command{
		Use:   "add LABEL ENDPOINT...",
		Short: "Put a new host in the home's list",
		Long:  "Store a host under LABEL; clients try its ENDPOINTs (socket paths, unix://PATH or ssh://…) in order.",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			conn, h, err := g.dialHome(ctx)
			if err != nil {
				return err
			}
			defer conn.Close()
			l, err := fetchHosts(ctx, conn)
			if err != nil {
				return err
			}
			label, eps := args[0], args[1:]
			if other := l.find(label); other != nil {
				return exitErr(1, fmt.Errorf("a host named %q already exists (%s).\nRename it, or use: nemo hosts edit %s --endpoint %s",
					other.Label, strings.Join(other.Eps, ", "), other.Label, strings.Join(eps, " --endpoint ")))
			}
			raw := newHostRecord(label, eps, icon)
			return putHost(ctx, cmd, conn, h, raw, "Added", label)
		},
	}
	c.Flags().StringVar(&icon, "icon", "", "name an `ICON` for clients to draw beside the host")
	return c
}

// newHostRecord is a new host as a client stores it (HOSTS-CLI-003).
func newHostRecord(label string, eps []string, icon string) json.RawMessage {
	from, _ := os.Hostname()
	raw, _ := json.Marshal(struct {
		ID        string   `json:"id"`
		Label     string   `json:"label"`
		Endpoints []string `json:"endpoints"`
		Icon      string   `json:"icon,omitempty"`
		AddedFrom string   `json:"added_from,omitempty"`
	}{"host:" + uuid.Must(uuid.NewV7()).String(), label, eps, icon, from})
	return raw
}

func newHostsEditCmd(g *globals) *cobra.Command {
	var newLabel, icon string
	var endpoints []string
	c := &cobra.Command{
		Use:   "edit LABEL",
		Short: "Change a host",
		Long: "Edit the host whose label is LABEL (case does not matter). Each --endpoint given takes the\n" +
			"place of the whole old list. Editing a host from init.lua stores an edited copy that wins over the line.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f := cmd.Flags()
			if !f.Changed("label") && !f.Changed("endpoint") && !f.Changed("icon") {
				return exitErr(exitUsage, errors.New("give --label, --endpoint or --icon to say what to change"))
			}
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			conn, _, err := g.dialHome(ctx)
			if err != nil {
				return err
			}
			defer conn.Close()
			l, err := fetchHosts(ctx, conn)
			if err != nil {
				return err
			}
			e := l.find(args[0])
			if e == nil {
				return noSuchHost(args[0])
			}
			obj, err := orderedFields(e.raw)
			if err != nil {
				return err
			}
			obj = obj.without("source")
			label := e.Label
			if f.Changed("label") {
				label = newLabel
				obj = obj.with("label", newLabel)
			}
			if f.Changed("endpoint") {
				obj = obj.with("endpoints", endpoints)
			}
			if f.Changed("icon") {
				if icon == "" {
					obj = obj.without("icon")
				} else {
					obj = obj.with("icon", icon)
				}
			}
			raw, _ := json.Marshal(obj)
			if _, err := conn.CallRaw(ctx, "hosts.put", map[string]any{"host": json.RawMessage(raw)}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Changed %s.\n", label)
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&newLabel, "label", "", "rename the host to `NEW`")
	f.StringArrayVar(&endpoints, "endpoint", nil, "an `ENDPOINT` for the host; give it again for more, in order")
	f.StringVar(&icon, "icon", "", "name an `ICON` for clients to draw beside the host (\"\" drops it)")
	return c
}

func newHostsRemoveCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "remove LABEL",
		Short: "Remove a host",
		Long:  "Drop the host whose label is LABEL (case does not matter). One from init.lua is hidden from then on.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			conn, _, err := g.dialHome(ctx)
			if err != nil {
				return err
			}
			defer conn.Close()
			l, err := fetchHosts(ctx, conn)
			if err != nil {
				return err
			}
			e := l.find(args[0])
			if e == nil {
				return noSuchHost(args[0])
			}
			if _, err := conn.CallRaw(ctx, "hosts.remove", map[string]any{"id": e.ID}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s.\n", e.Label)
			return nil
		},
	}
}

type checkAttempt struct {
	Endpoint string `json:"endpoint"`
	Error    string `json:"error,omitempty"`
}

// checkResult is one host's line of hosts check. Status is a token in
// JSON (reachable, unreachable_from_here or down) and words in the table.
type checkResult struct {
	Label    string         `json:"label"`
	ID       string         `json:"id"`
	Status   string         `json:"status"`
	Detail   string         `json:"detail,omitempty"`
	Endpoint string         `json:"endpoint,omitempty"` // the one that answered
	Attempts []checkAttempt `json:"attempts"`
	shown    string         // the table's ENDPOINT: the one that answered, else the first tried
}

var checkWords = map[string]string{"unreachable_from_here": "not reachable from here"}

func newHostsCheckCmd(g *globals) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "check [LABEL...]",
		Short: "Try to connect to each host, and say what answered",
		Long: "Connect to all hosts in parallel, or just the LABELs given, allowing --timeout per address.\n" +
			"Each comes out reachable; down, when its machine took the connection but no server spoke;\n" +
			"or \"not reachable from here\" when nothing did. It exits 0 even when no host answers.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			conn, _, err := g.dialHome(ctx)
			if err != nil {
				return err
			}
			l, err := fetchHosts(ctx, conn)
			conn.Close()
			if err != nil {
				return err
			}
			hosts := l.Hosts
			if len(args) > 0 {
				hosts = nil
				for _, a := range args {
					e := l.find(a)
					if e == nil {
						return noSuchHost(a)
					}
					hosts = append(hosts, *e)
				}
			}
			results := make([]checkResult, len(hosts))
			var wg sync.WaitGroup
			for i, h := range hosts {
				wg.Add(1)
				go func(i int, h hostEntry) {
					defer wg.Done()
					results[i] = checkHost(cmd.Context(), g, h)
				}(i, h)
			}
			wg.Wait()
			sort.SliceStable(results, func(i, j int) bool { return strings.ToLower(results[i].Label) < strings.ToLower(results[j].Label) })
			if asJSON {
				return printJSON(cmd.OutOrStdout(), map[string]any{"hosts": results})
			}
			var rows [][]string
			for _, r := range results {
				status := r.Status
				if w, ok := checkWords[status]; ok {
					status = w
				}
				rows = append(rows, []string{r.Label, status, r.shown, r.Detail})
			}
			table(cmd.OutOrStdout(), "LABEL\tSTATUS\tENDPOINT\tDETAIL", rows)
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "write JSON")
	return c
}

// checkHost tries a host's endpoints in turn (HOSTS-CLI-005).
func checkHost(parent context.Context, g *globals, h hostEntry) checkResult {
	r := checkResult{Label: h.Label, ID: h.ID, Status: "unreachable_from_here", Attempts: []checkAttempt{}}
	for _, s := range h.Eps {
		ctx, cancel := context.WithTimeout(parent, g.timeout)
		ep, err := parseAddress(s)
		if err == nil {
			var c *clientcore.Conn
			if c, err = clientcore.Dial(ctx, ep, clientcore.DefaultClientInfo(Version)); err == nil {
				c.Close()
			}
		}
		cancel()
		if err == nil {
			r.Status, r.Endpoint, r.shown, r.Detail = "reachable", s, s, ""
			r.Attempts = append(r.Attempts, checkAttempt{Endpoint: s})
			return r
		}
		r.Attempts = append(r.Attempts, checkAttempt{Endpoint: s, Error: err.Error()})
		if why, ok := noServer(err); ok && r.Status != "down" {
			r.Status, r.shown, r.Detail = "down", s, why
		} else if r.shown == "" {
			r.shown, r.Detail = s, checkDetail(err)
		}
	}
	return r
}

// checkDetail says in a few words why an endpoint did not answer.
func checkDetail(err error) string {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return "no socket at this path"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "nothing listens at this path"
	}
	var se *clientcore.SSHError
	if errors.As(err, &se) {
		return se.Msg
	}
	return err.Error()
}

// noServer tells whether ssh reached the machine but found no server there
// to talk to; only then is the host down (HOSTS-CLI-005).
func noServer(err error) (string, bool) {
	var se *clientcore.SSHError
	if !errors.As(err, &se) {
		return "", false
	}
	switch {
	case strings.HasPrefix(se.Msg, "no server"):
		return "no server is running", true
	case strings.HasPrefix(se.Msg, "neither nemo nor rex"):
		return "neither nemo nor rex is installed", true
	}
	return "", false
}

// ---- an object that keeps its members' order -------------------------------

type member struct {
	k string
	v json.RawMessage
}

type orderedObj []member

func orderedFields(raw json.RawMessage) (orderedObj, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var o orderedObj
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		o = append(o, member{k.(string), v})
	}
	return o, nil
}

func (o orderedObj) with(k string, v any) orderedObj {
	b, _ := json.Marshal(v)
	for i := range o {
		if o[i].k == k {
			o[i].v = b
			return o
		}
	}
	return append(o, member{k, b})
}

func (o orderedObj) without(k string) orderedObj {
	out := o[:0:0]
	for _, m := range o {
		if m.k != k {
			out = append(out, m)
		}
	}
	return out
}

func (o orderedObj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.k)
		b.Write(k)
		b.WriteByte(':')
		b.Write(m.v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
