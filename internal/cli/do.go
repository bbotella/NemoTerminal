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
	"sort"
	"strings"
	"syscall"
	"time"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/spf13/cobra"
)

// doOpts are the flags of "nemo do" (LUA-DO-001).
type doOpts struct {
	argsJSON string
	session  string
	block    string
	origin   string
	eval     string
	action   string
	all      bool
	forDur   time.Duration
	failFast bool
	asJSON   bool
}

func newDoCmd(g *globals) *cobra.Command {
	var o doOpts
	c := &cobra.Command{
		// The usage grammar is the reference's, for compatibility (CLI-USAGE-001).
		Use:   "do (ACTION | SCRIPT | -e CODE)" + " [KEY=VALUE...]",
		Short: "Invoke a named action, or execute Lua from a file or -e",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDo(cmd, g, &o, args)
		},
	}
	f := c.Flags()
	f.StringVar(&o.argsJSON, "args", "", "action arguments given as one JSON object; @FILE reads a file and - reads stdin")
	f.StringVarP(&o.session, "session", "s", "", "use session SESSION")
	f.StringVarP(&o.block, "block", "b", "", "target BLOCK instead of whichever block has focus")
	f.StringVar(&o.origin, "origin", "cli", "origin to claim for the call (one of key, palette, api, cli)")
	f.StringVarP(&o.eval, "eval", "e", "", "execute the Lua source CODE given inline")
	f.StringVarP(&o.action, "action", "a", "", "after loading the script, invoke its rex.action called NAME")
	f.BoolVar(&o.all, "all", false, "receive events of all sessions, not just the current one")
	f.DurationVar(&o.forDur, "for", 0, "give up waiting for events once DURATION has passed")
	f.BoolVar(&o.failFast, "fail-fast", false, "quit as soon as any rex.on handler raises an error")
	f.BoolVar(&o.asJSON, "json", false, "print the result as JSON")
	return c
}

// isScript reports whether the argument of "do" names a script: a path
// ending in .lua or containing a slash, or "-" (LUA-DO-001).
func isScript(arg string) bool {
	return arg == "-" || strings.HasSuffix(arg, ".lua") || strings.Contains(arg, "/")
}

func runDo(cmd *cobra.Command, g *globals, o *doOpts, args []string) error {
	var target string
	rest := args
	if o.eval == "" {
		if len(args) == 0 {
			return exitErr(exitUsage, errors.New("requires an action, a script or -e CODE"))
		}
		target, rest = args[0], args[1:]
	}
	script := o.eval != "" || isScript(target)
	var src, chunk string
	if script {
		switch {
		case o.eval != "":
			src, chunk = o.eval, "-e"
		case target == "-":
			b, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			src, chunk = string(b), "-"
		default:
			b, err := os.ReadFile(target)
			if err != nil {
				return err
			}
			src, chunk = string(b), target
		}
	}
	var argsObj map[string]any
	if o.argsJSON != "" {
		m, err := readArgsJSON(cmd, o.argsJSON)
		if err != nil {
			return exitErr(exitUsage, err)
		}
		argsObj = m
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dctx, cancel := g.ctx(ctx)
	c, err := g.dial(dctx, true)
	cancel()
	if err != nil {
		return err
	}
	defer c.Close()
	cc := &nlua.ConnCaller{Conn: c}
	if script {
		if argsObj == nil {
			argsObj = map[string]any{}
			for _, kv := range rest {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return exitErr(exitUsage, fmt.Errorf("argument %q must be written KEY=VALUE", kv))
				}
				argsObj[k] = scriptValue(v)
			}
		}
		return runScript(ctx, cmd, g, o, cc, chunk, src, argsObj)
	}
	return runAction(ctx, cmd, g, o, cc, target, rest, argsObj)
}

func readArgsJSON(cmd *cobra.Command, s string) (map[string]any, error) {
	b := []byte(s)
	switch {
	case s == "-":
		var err error
		if b, err = io.ReadAll(cmd.InOrStdin()); err != nil {
			return nil, err
		}
	case strings.HasPrefix(s, "@"):
		var err error
		if b, err = os.ReadFile(s[1:]); err != nil {
			return nil, err
		}
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, fmt.Errorf("--args is not a JSON object")
	}
	return m, nil
}

// scriptValue types a script argument by how it is written: JSON numbers,
// booleans, null, arrays and objects are decoded, anything else stays a
// string (LUA-DO-002).
func scriptValue(v string) any {
	dec := json.NewDecoder(strings.NewReader(v))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil || dec.More() {
		return v
	}
	if _, isStr := x.(string); isStr {
		return v
	}
	return x
}

// counted runs a call through the caller so that request numbering stays
// in step with the connection.
func counted(ctx context.Context, cc *nlua.ConnCaller, fn func(context.Context, *clientcore.Conn) error) error {
	cc.Offset++
	return fn(ctx, cc.Conn)
}

// scriptContext resolves the session, block and client a script runs in:
// -b names the block (in -s), else -s the session; with neither, the pane
// the command runs in, its block if it has one (CLI-CTX-001).
func scriptContext(ctx context.Context, g *globals, o *doOpts, cc *nlua.ConnCaller) (sid, label, bid string, err error) {
	pc := paneOf(cc.Conn)
	switch {
	case o.block != "" || (o.session == "" && pc["block_id"] != ""):
		var t *target
		if err = counted(ctx, cc, func(ctx context.Context, c *clientcore.Conn) error {
			var e error
			t, e = resolveBlock(ctx, c, o.session, o.block)
			return e
		}); err != nil {
			return
		}
		sid, bid = t.SessionID, t.BlockID
	case o.session != "" || pc["session_id"] != "":
		var r resolveResult
		if err = counted(ctx, cc, func(ctx context.Context, c *clientcore.Conn) error {
			var e error
			r, e = resolve(ctx, c, []string{"session"}, o.session, "")
			return e
		}); err != nil {
			return
		}
		if r.Status == "resolved" {
			sid, label = r.Target.SessionID, r.Target.Label
		} else {
			// A block ID names its session.
			var r2 resolveResult
			if o.session != "" {
				if e := counted(ctx, cc, func(ctx context.Context, c *clientcore.Conn) error {
					var e error
					r2, e = resolve(ctx, c, []string{"block"}, o.session, "")
					return e
				}); e != nil {
					return "", "", "", e
				}
			}
			if r2.Status != "resolved" {
				return "", "", "", r.failure("session")
			}
			sid = r2.Target.SessionID
		}
	default:
		return
	}
	err = counted(ctx, cc, func(ctx context.Context, c *clientcore.Conn) error { return attach(ctx, c, sid) })
	return
}

func runScript(ctx context.Context, cmd *cobra.Command, g *globals, o *doOpts, cc *nlua.ConnCaller, chunk, src string, args map[string]any) error {
	rctx, cancel := g.ctx(ctx)
	sid, label, bid, err := scriptContext(rctx, g, o, cc)
	cancel()
	if err != nil {
		return err
	}
	clientID := g.client // only -C: NEMO_CLIENT/REX_CLIENT are not read, as observed
	dir := ""
	if o.eval == "" {
		dir = nlua.ScriptDir(chunk)
	}
	s := nlua.NewScript(nlua.ScriptOptions{
		Caller: cc, Events: cc.Conn.Events(),
		SessionID: sid, SessionLabel: label, BlockID: bid, ClientID: clientID,
		Args: args, All: o.all, For: o.forDur, FailFast: o.failFast,
		Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(), Dir: dir,
	})
	defer s.Close()
	res := s.Run(ctx, chunk, src)
	if res.Err == nil && res.Code == 0 && o.action != "" {
		res = s.RunAction(ctx, o.action, args)
	}
	if res.HasValue && res.Err == nil {
		if err := printResult(cmd.OutOrStdout(), res.Value, o.asJSON); err != nil {
			return err
		}
	}
	switch {
	case res.Err != nil:
		return exitErr(max(res.Code, 1), res.Err)
	case res.Code != 0:
		return silentExit(res.Code)
	}
	return nil
}

func printResult(w io.Writer, v any, indent bool) error {
	b, err := nlua.MarshalJSON(v, indent)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

// ---- actions ---------------------------------------------------------------

type keymapReply struct {
	Actions []nlua.KeymapAction `json:"actions"`
}

// actionArgs types KEY=VALUE arguments against the action's schema
// (LUA-DO-002).
func actionArgs(a *nlua.KeymapAction, kvs []string) (map[string]any, error) {
	var props map[string]any
	closed := false
	if s, ok := a.Args.(map[string]any); ok {
		props, _ = s["properties"].(map[string]any)
		if ap, ok := s["additionalProperties"].(bool); ok && !ap {
			closed = true
		}
	}
	out := map[string]any{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, exitErr(exitUsage, fmt.Errorf("argument %q must be written KEY=VALUE", kv))
		}
		p, known := props[k]
		if !known && closed {
			return nil, exitErr(exitUsage, fmt.Errorf("no argument named %q; the action takes %s", k, argSummary(a.Args)))
		}
		typ := ""
		if pm, ok := p.(map[string]any); ok {
			typ, _ = pm["type"].(string)
		}
		if typ == "string" {
			out[k] = v
			continue
		}
		val := scriptValue(v)
		switch typ {
		case "number", "integer":
			if _, ok := val.(json.Number); !ok {
				return nil, exitErr(exitUsage, fmt.Errorf("argument %q must be a number", k))
			}
		case "boolean":
			if _, ok := val.(bool); !ok {
				return nil, exitErr(exitUsage, fmt.Errorf("argument %q must be true or false", k))
			}
		}
		out[k] = val
	}
	return out, nil
}

// argSummary lists an action's arguments, required first, optional ones
// marked with "?" (CFG-CLI-004).
func argSummary(schema any) string {
	s, ok := schema.(map[string]any)
	if !ok {
		return ""
	}
	props, _ := s["properties"].(map[string]any)
	if len(props) == 0 {
		if t, _ := s["type"].(string); t != "" {
			return t
		}
		return ""
	}
	req := map[string]bool{}
	if r, ok := s["required"].([]any); ok {
		for _, x := range r {
			if n, ok := x.(string); ok {
				req[n] = true
			}
		}
	}
	var must, opt []string
	for n := range props {
		if req[n] {
			must = append(must, n)
		} else {
			opt = append(opt, n+"?")
		}
	}
	sort.Strings(must)
	sort.Strings(opt)
	return strings.Join(append(must, opt...), ", ")
}

func runAction(ctx context.Context, cmd *cobra.Command, g *globals, o *doOpts, cc *nlua.ConnCaller, name string, kvs []string, argsObj map[string]any) error {
	rctx, cancel := g.ctx(ctx)
	defer cancel()
	var km keymapReply
	raw, err := cc.Call(rctx, "client.keymap", map[string]any{"server_actions": "all"})
	if err != nil {
		return err
	}
	_ = json.Unmarshal(raw, &km)
	var act *nlua.KeymapAction
	for i := range km.Actions {
		if km.Actions[i].Name == name {
			act = &km.Actions[i]
		}
	}
	if act == nil {
		if strings.Contains(name, ".") {
			return clientAction(rctx, g, cc, name, kvs, argsObj)
		}
		return fmt.Errorf("no action named %q (\"nemo actions\" shows the available ones)", name)
	}
	args := argsObj
	if args == nil && len(kvs) > 0 {
		if args, err = actionArgs(act, kvs); err != nil {
			return err
		}
	}
	payload := map[string]any{"action": name, "origin": o.origin}
	if args != nil {
		payload["args"] = args
	}
	if act.Kind == "block" {
		// A block action acts on -b in -s, else on the server's default
		// block: the pane's own (CLI-CTX-001), else the focused one.
		var t *target
		if err := counted(rctx, cc, func(ctx context.Context, c *clientcore.Conn) error {
			var e error
			t, e = resolveBlock(ctx, c, o.session, o.block)
			return e
		}); err != nil {
			return err
		}
		if err := counted(rctx, cc, func(ctx context.Context, c *clientcore.Conn) error { return attach(ctx, c, t.SessionID) }); err != nil {
			return err
		}
		payload["session_id"], payload["block_id"] = t.SessionID, t.BlockID
	} else if o.session != "" || o.block != "" {
		sid, _, bid, err := scriptContext(rctx, g, o, cc)
		if err != nil {
			return err
		}
		if sid != "" {
			payload["session_id"] = sid
		}
		if bid != "" {
			payload["block_id"] = bid
		}
	}
	raw, err = cc.Call(rctx, "client.action", payload)
	if err != nil {
		var pe *proto.Error
		if errors.As(err, &pe) {
			return errors.New(pe.Message)
		}
		return err
	}
	var reply struct {
		Result        json.RawMessage     `json:"result"`
		ClientActions []nlua.ClientAction `json:"client_actions"`
	}
	_ = json.Unmarshal(raw, &reply)
	if len(reply.Result) > 0 {
		if err := printRawResult(cmd.OutOrStdout(), reply.Result, o.asJSON); err != nil {
			return err
		}
	}
	if len(reply.ClientActions) > 0 {
		clientID, err := targetClient(rctx, g, cc)
		if err != nil {
			return fmt.Errorf("%s ran, but its client action was not delivered: no client is targeted. Use -C.", name)
		}
		for _, ca := range reply.ClientActions {
			p := map[string]any{"client_id": clientID, "action": ca.Action}
			if ca.Args != nil {
				p["args"] = ca.Args
			}
			if _, err := cc.Call(rctx, "client.perform", p); err != nil {
				return err
			}
		}
	}
	return nil
}

// printRawResult prints a result as the server sent it: compact, or
// indented with sorted keys for --json.
func printRawResult(w io.Writer, raw json.RawMessage, indent bool) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	return printResult(w, v, indent)
}

// targetClient resolves -C; without it the server picks the default app
// client (LUA-DO-002). NEMO_CLIENT/REX_CLIENT are not read, as observed.
func targetClient(ctx context.Context, g *globals, cc *nlua.ConnCaller) (string, error) {
	q := g.client
	raw, err := cc.Call(ctx, "target.resolve", map[string]any{"kinds": []string{"client"}, "queries": []string{q}})
	var out struct {
		Results []struct {
			Status string `json:"status"`
			Target struct {
				ClientID string `json:"client_id"`
			} `json:"target"`
		} `json:"results"`
	}
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	if len(out.Results) != 1 || out.Results[0].Status != "resolved" || out.Results[0].Target.ClientID == "" {
		name := fmt.Sprintf("%q", q)
		if q == "" {
			name = "default"
		}
		return "", exitErr(exitTarget, fmt.Errorf("client target %s not found: no app client is connected", name))
	}
	return out.Results[0].Target.ClientID, nil
}

// clientAction has a connected app client carry out an action that the
// client itself defines.
func clientAction(ctx context.Context, g *globals, cc *nlua.ConnCaller, name string, kvs []string, argsObj map[string]any) error {
	clientID, err := targetClient(ctx, g, cc)
	if err != nil {
		return err
	}
	args := argsObj
	if args == nil && len(kvs) > 0 {
		if args, err = actionArgs(&nlua.KeymapAction{Name: name}, kvs); err != nil {
			return err
		}
	}
	p := map[string]any{"client_id": clientID, "action": name}
	if args != nil {
		p["args"] = args
	}
	_, err = cc.Call(ctx, "client.perform", p)
	return err
}
