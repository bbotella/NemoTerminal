// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

// Config file support (spec/features/012-config-lua) and server-side Lua
// actions (spec/features/015-lua-scripts). This file is named to sort after
// methods.go: its init adds to the dispatch table that methods.go creates.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

func init() {
	add := func(name string, h handler) {
		if _, ok := methods[name]; !ok {
			methods[name] = h
		}
	}
	add("client.keymap", (*Server).mClientKeymap)
	add("client.action", (*Server).mClientAction)
	add("client.perform", (*Server).mClientPerform)
	add("client.set_script", (*Server).mClientSetScript)
	add("server.config_reload", (*Server).mConfigReload)
	// server.status reports the live config generation and hash
	// (CFG-STATUS-001).
	if base, ok := methods["server.status"]; ok {
		methods["server.status"] = func(s *Server, c *conn, payload json.RawMessage) (any, *proto.Error) {
			res, perr := base(s, c, payload)
			if perr != nil {
				return res, perr
			}
			if m, ok := res.(obj); ok {
				gen, hash := s.configState().status()
				for i := range m {
					if m[i].k == "config" {
						m[i].v = o("generation", gen, "hash", hash)
					}
				}
			}
			return res, nil
		}
	}
}

// configState is the server's view of init.lua.
type configState struct {
	path string

	mu         sync.Mutex
	good       *nlua.Config // last load that ran to the end: bindings, actions
	last       *nlua.Config // last read: diagnostics, hash, exists
	generation int
}

var configStates sync.Map // *Server → *configState

// configState returns the server's config, loading it on first use
// (CFG-FILE-001). Server.New calls it so that the file is read at start.
func (s *Server) configState() *configState {
	if v, ok := configStates.Load(s); ok {
		return v.(*configState)
	}
	cs := &configState{path: s.cfg.ConfigPath}
	if v, loaded := configStates.LoadOrStore(s, cs); loaded {
		return v.(*configState)
	}
	cs.mu.Lock()
	cs.reloadLocked(s)
	cs.mu.Unlock()
	return cs
}

// loadConfig is the start-up hook: it reads the config file once.
func (s *Server) loadConfig() { s.configState() }

// reloadLocked reads the file again (CFG-RELOAD-001). Called with cs.mu
// held.
func (cs *configState) reloadLocked(s *Server) {
	cs.generation++
	var c *nlua.Config
	if cs.path == "" {
		c = nlua.LoadConfigSource("", "", nlua.LoadOptions{})
		c.Exists = false
	} else {
		opts := nlua.LoadOptions{Stdout: os.Stdout, HasEngine: vt.Available}
		if ch, ok := s.cfg.ResumePolicy.(ResumeSettingChecker); ok {
			opts.CheckSetting = ch.CheckSetting
		}
		c = nlua.LoadConfig(cs.path, opts)
	}
	cs.last = c
	// The resume rules follow every load that ran to its end; a failed one
	// leaves the last good rules in force (RESUME-RULE-068).
	if p, ok := s.cfg.ResumePolicy.(ConfiguredResumePolicy); ok && !c.Failed {
		c.Diagnostics = append(c.Diagnostics, p.ApplySettings(c.Settings)...)
	}
	for _, d := range c.Diagnostics {
		s.log.Warn("config: "+d.String(), "path", cs.path, "generation", cs.generation)
	}
	if !c.Failed {
		cs.good = c
	} else if cs.good == nil {
		cs.good = nlua.LoadConfigSource("", "", nlua.LoadOptions{})
	}
}

func (cs *configState) status() (int, string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.generation, cs.last.Hash
}

func (cs *configState) snapshot() (good, last *nlua.Config, gen int) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.good, cs.last, cs.generation
}

// ---- server.config_reload --------------------------------------------------

func diagList(ds []nlua.Diagnostic) []nlua.Diagnostic {
	if ds == nil {
		return []nlua.Diagnostic{}
	}
	return ds
}

func (s *Server) mConfigReload(c *conn, _ json.RawMessage) (any, *proto.Error) {
	cs := s.configState()
	cs.mu.Lock()
	cs.reloadLocked(s)
	gen, last := cs.generation, cs.last
	cs.mu.Unlock()
	// Every connected client learns that its keymap may have changed
	// (CFG-RELOAD-002).
	s.mu.Lock()
	for cc := range s.conns {
		cc.sendEvent(o("type", "keymap_changed", "payload", o("generation", gen, "hash", last.Hash)))
	}
	s.mu.Unlock()
	return o("generation", gen, "diagnostics", diagList(last.Diagnostics)), nil
}

// ---- client.keymap ---------------------------------------------------------

// implementedBlockMethods are the terminal block methods nemo answers, which
// are offered as block actions (CFG-KEYMAP-004).
var implementedBlockMethods = []string{"blob_read", "clear", "clipboard_read", "format", "input_mode", "modes", "ports",
	"process", "program_resume_records", "program_status", "pwd", "reset", "resize", "set_theme", "size", "title", "write"}

// blockActions lists the block actions of the terminal block type, sorted
// by name (CFG-KEYMAP-004). A method that offers actions of its own (clear
// and reset) is listed through them: name, title, description, category
// and keywords, and no arguments. Any other method is an action with its
// description and its arguments' schema.
func blockActions() []nlua.KeymapAction {
	specs := map[string]blockMethodSpec{}
	for _, m := range terminalMethods() {
		specs[m.Name] = m
	}
	var out []nlua.KeymapAction
	for _, name := range implementedBlockMethods {
		m, ok := specs[name]
		if !ok {
			continue
		}
		if len(m.Actions) > 0 {
			for _, a := range m.Actions {
				t := blockActionText[a.Name]
				out = append(out, nlua.KeymapAction{Name: TerminalCreator + "." + a.Name, Kind: "block", Title: t.title,
					Description: t.description, Category: a.Category, Keywords: t.keywords})
			}
			continue
		}
		args := nlua.Schema{"type": "object", "additionalProperties": false}
		if len(m.Args) > 0 {
			var sc map[string]any
			if json.Unmarshal(m.Args, &sc) == nil {
				args = nlua.Schema(sc)
			}
		}
		out = append(out, nlua.KeymapAction{Name: TerminalCreator + "." + name, Kind: "block",
			Description: blockMethodDescriptions[name], Args: args})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// knownBlockMethod reports whether the terminal block type defines method.
func knownBlockMethod(method string) bool {
	_, err := fs.Stat(apispec.FS, path.Join("blocks", TerminalCreator, method+".json"))
	return err == nil && !strings.HasPrefix(method, "_")
}

func (s *Server) mClientKeymap(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req nlua.KeymapRequest
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	cs := s.configState()
	good, last, gen := cs.snapshot()
	luaActions := good.LuaActions()
	var known map[string]nlua.KeymapAction
	if req.Actions != nil {
		known = map[string]nlua.KeymapAction{}
		for _, a := range req.Actions {
			known[a.Name] = a
		}
		for _, a := range luaActions {
			known[a.Name] = a
		}
		for _, a := range blockActions() {
			known[a.Name] = a
		}
	}
	km := good.Keymap(req, known)
	diags := append(append([]nlua.Diagnostic{}, last.Diagnostics...), km.Diagnostics...)
	out := o("bindings", km.Bindings, "diagnostics", diags)
	if req.ServerActions != "none" {
		out = append(out, kv{"actions", append(luaActions, blockActions()...)})
	}
	out = append(out, kv{"modes", km.Modes}, kv{"config", o("path", cs.path, "exists", last.Exists,
		"generation", gen, "instance_id", s.instanceID, "hash", last.Hash)})
	return out, nil
}

// ---- client.action -----------------------------------------------------------

// inprocCaller lets a Lua action call the API in-process, on behalf of the
// connection that invoked it (LUA-ACTION-003).
type inprocCaller struct {
	s *Server
	c *conn
}

// notFromActions are methods an action must not call: they would re-enter
// the config.
var notFromActions = map[string]bool{"client.action": true, "client.key": true, "server.config_reload": true, "client.set_script": true}

func (ic inprocCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if notFromActions[method] {
		return nil, fmt.Errorf("%s cannot be called from an action; use rex.invoke", method)
	}
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	res, perr := ic.s.dispatch(ic.c, method, raw)
	if perr != nil {
		return nil, errors.New(perr.Message)
	}
	return json.Marshal(res)
}

// focusedBlock returns the focused block of a session's active window.
func (s *Server) focusedBlock(c *conn, sessionID string) (string, *proto.Error) {
	raw, _ := json.Marshal(map[string]string{"session_id": sessionID})
	res, perr := s.dispatch(c, "session.view", raw)
	if perr != nil {
		return "", perr
	}
	b, _ := json.Marshal(res)
	var v struct {
		Active  string `json:"active_window_id"`
		Windows []struct {
			ID      string `json:"window_id"`
			Focused string `json:"focused_block_id"`
		} `json:"windows"`
	}
	_ = json.Unmarshal(b, &v)
	for _, w := range v.Windows {
		if w.ID == v.Active {
			return w.Focused, nil
		}
	}
	return "", nil
}

func (s *Server) mClientAction(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Action    string          `json:"action"`
		Args      json.RawMessage `json:"args"`
		BlockID   string          `json:"block_id"`
		Origin    string          `json:"origin"`
		Server    string          `json:"server"`
		SessionID string          `json:"session_id"`
		Servers   []struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"servers"`
	}
	if err := decodeInput(payload, &req, "client action request: decoding client.action input: "); err != nil {
		return nil, err
	}
	if req.Action == "" {
		return nil, proto.Errorf("bad_request", "client action request: action is required")
	}
	req.SessionID = absentSession(req.SessionID)
	var args map[string]any
	if a := strings.TrimSpace(string(req.Args)); a != "" && a != "null" {
		dec := json.NewDecoder(strings.NewReader(a))
		dec.UseNumber()
		if dec.Decode(&args) != nil || !strings.HasPrefix(a, "{") {
			return nil, proto.Errorf("bad_request", "client action request: args is not a JSON object")
		}
	}
	if req.Server != "" {
		found := false
		for _, sv := range req.Servers {
			if sv.Name == req.Server || sv.ID == req.Server {
				found = true
			}
		}
		if !found {
			return nil, proto.Errorf("bad_request", "client action request: server %q is not in servers", req.Server)
		}
	}
	if req.SessionID != "" && !strings.Contains(req.Action, ".") {
		// TREE-ATTACH-004: an action named for a session runs for a caller
		// attached to it; this is checked before the action is looked up.
		s.mu.Lock()
		sess, perr := s.session(req.SessionID)
		if perr == nil {
			perr = attachedErr(c, sess)
		}
		s.mu.Unlock()
		if perr != nil {
			return nil, perr
		}
	}
	good, _, _ := s.configState().snapshot()
	if good.Action(req.Action) != nil {
		// LUA-ACTION-001: API requests always carry ctx.origin "api"; with no
		// block given, whichever block has focus in the session is used.
		actx := nlua.ActionContext{SessionID: req.SessionID, BlockID: req.BlockID, ClientID: c.id, Origin: "api", Server: req.Server}
		if actx.SessionID != "" && actx.BlockID == "" {
			b, perr := s.focusedBlock(c, actx.SessionID)
			if perr != nil {
				return nil, perr
			}
			actx.BlockID = b
		}
		res, err := good.RunAction(context.Background(), nlua.RunRequest{Name: req.Action, Args: args, Ctx: actx, Caller: inprocCaller{s, c}})
		if err != nil {
			if errors.Is(err, nlua.ErrNoAction) {
				return nil, proto.Errorf("not_found", "the configuration file defines no action %q", req.Action)
			}
			return nil, proto.Errorf("internal", "%s", err.Error())
		}
		cas := res.ClientActions
		if cas == nil {
			cas = []nlua.ClientAction{}
		}
		if res.HasResult {
			return o("result", res.Result, "client_actions", cas), nil
		}
		return o("client_actions", cas), nil
	}
	if i := strings.LastIndex(req.Action, "."); i > 0 {
		return s.blockAction(c, req.Action[:i], req.Action[i+1:], req.SessionID, req.BlockID, req.Args)
	}
	return nil, proto.Errorf("not_found", "the configuration file defines no action %q", req.Action)
}

// blockAction runs a block action, a block method named CREATOR.METHOD
// (LUA-ACTION-002).
func (s *Server) blockAction(c *conn, creator, method, sessionID, blockID string, args json.RawMessage) (any, *proto.Error) {
	full := creator + "." + method
	if creator != TerminalCreator {
		if knownCreators()[creator] {
			return nil, proto.Errorf("not_supported", "nemo does not implement block type %q yet", creator)
		}
		return nil, proto.Errorf("not_found", "the server cannot perform %q because no block type is named %q (client actions are performed by the client)", full, creator)
	}
	if !knownBlockMethod(method) {
		return nil, proto.Errorf("not_found", "block type %q has no action or method named %q", creator, method)
	}
	if sessionID == "" {
		return nil, proto.Errorf("bad_request", "client action request: session_id is required for block action %q", full)
	}
	if blockID == "" {
		b, perr := s.focusedBlock(c, sessionID)
		if perr != nil {
			return nil, perr
		}
		blockID = b
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	raw, _ := json.Marshal(map[string]any{"session_id": sessionID, "block_id": blockID, "method": method, "args": args})
	res, perr := s.dispatch(c, "block.method", raw)
	if perr != nil {
		return nil, perr
	}
	return o("result", res, "client_actions", []nlua.ClientAction{}), nil
}

// knownCreators are the block types the API describes.
func knownCreators() map[string]bool {
	m := map[string]bool{}
	entries, _ := fs.ReadDir(apispec.FS, "blocks")
	for _, e := range entries {
		m[e.Name()] = true
	}
	return m
}

// ---- client.perform ------------------------------------------------------------

// mClientPerform forwards an action request to a client. Since nemo has
// no app clients yet, every such request fails (CFG-CLIENT-001).
func (s *Server) mClientPerform(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		ClientID string `json:"client_id"`
		Action   string `json:"action"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.ClientID == "" {
		return nil, proto.Errorf("bad_request", "client_id is required")
	}
	if !proto.IsID(req.ClientID, "client") {
		return nil, proto.Errorf("bad_request", "netapi: decoding args for \"client.perform\": invalid client ID %q", req.ClientID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for cl := range s.conns {
		if cl.id == req.ClientID && !cl.lostAt.IsZero() {
			// A lost client cannot act until it is back (SRV-CLIENT-004).
			name := strings.TrimSpace(cl.info.Name + " " + cl.info.Version)
			if cl.info.Label != "" {
				name = strconv.Quote(cl.info.Label)
			}
			// Observed with status 409, not the code's usual 503.
			return nil, &proto.Error{Code: "client_unavailable", Message: name + " is waiting to reconnect", Status: 409}
		}
	}
	return nil, proto.Errorf("not_found", "client %s not found", req.ClientID)
}

// ---- client.set_script -------------------------------------------------------

// mClientSetScript checks a client's own Lua scripts and reports the keys
// they bind to functions (CFG-SCRIPT-001).
func (s *Server) mClientSetScript(c *conn, payload json.RawMessage) (any, *proto.Error) {
	const prefix = "client script request: "
	var req struct {
		Scripts []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"scripts"`
	}
	// A script applies to every session the client is attached to, so a
	// session_id, even null, is refused (TREE-ID-002).
	if _, ok := sessionField(payload); ok {
		return nil, proto.Errorf("bad_request", "%sdecoding client.set_script input: %q is not accepted: a client script applies to every session the client is attached to", prefix, "session_id")
	}
	if err := decodeInput(payload, &req, prefix+"decoding client.set_script input: "); err != nil {
		return nil, err
	}
	if req.Scripts == nil {
		return nil, proto.Errorf("bad_request", "%sscripts array is required", prefix)
	}
	keys := map[string]bool{}
	var diags []nlua.Diagnostic
	for i, sc := range req.Scripts {
		name := sc.Name
		if name == "" {
			name = fmt.Sprintf("script%d", i+1)
		}
		cfg := nlua.LoadConfigSource(name, sc.Source, nlua.LoadOptions{})
		if cfg.Failed {
			msg := ""
			if n := len(cfg.Diagnostics); n > 0 {
				d := cfg.Diagnostics[n-1]
				msg = d.Message
				if d.Source != "" {
					msg = d.Source + ": " + msg
				}
			}
			cfg.Close()
			return nil, proto.Errorf("bad_request", "client script request: %s: %s", name, msg)
		}
		for _, b := range cfg.Bindings {
			if b.Fn != nil {
				keys[b.Key.Display()] = true
			}
		}
		diags = append(diags, cfg.Diagnostics...)
		cfg.Close()
	}
	s.mu.Lock()
	c.scripts = len(req.Scripts) > 0 // a lost client with scripts is kept (SRV-CLIENT-004)
	s.mu.Unlock()
	out := o()
	if len(keys) > 0 {
		var ks []string
		for k := range keys {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		out = append(out, kv{"bindings", ks})
	}
	if len(diags) > 0 {
		out = append(out, kv{"diagnostics", diags})
	}
	return out, nil
}
