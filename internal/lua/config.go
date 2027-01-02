// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Binding is one rex.bind call that is still in force.
type Binding struct {
	blockNotation
	Key    ParsedKey
	Action string // "" when Fn is set
	Fn     *lua.LFunction
	Args   any // JSON-ready, nil when absent
	Source string
	id     int
}

// ActionName is the action a client sees: function bindings are reported
// as client.key.forward, the client's way of asking the server to run them
// (KEY-BIND-002).
func (b *Binding) ActionName() string {
	if b.Fn != nil {
		return "client.key.forward"
	}
	return b.Action
}

// Removal is an rex.unbind call that also applies to client defaults. A
// removal with a mode and no keys comes from rex.unbind{ mode = NAME }.
type Removal struct {
	blockNotation
	Key    ParsedKey
	Action string
	Source string
}

// Mode is a key mode (KEY-MODE-001).
type Mode struct {
	Name      string
	Exclusive bool
	Declared  bool // rex.mode was called
	Blocked   [][]string
	Source    string
}

// Action is a custom action defined with rex.action (CFG-ACTION-001).
type Action struct {
	Name        string
	Title       string
	Description string
	Category    string
	Keywords    string
	Args        any // JSON Schema, nil when any arguments are accepted
	Repeats     bool
	Source      string
	run         *lua.LFunction
	owner       *Config // the plugin's config that runs it; nil: this one
}

// Setting is one rex.set call that took effect.
type Setting struct {
	Key    string
	Value  any
	Source string
}

// LoadOptions configure LoadConfig.
type LoadOptions struct {
	Log              func(level, source, message string)
	LoadBlockPlugins bool
	NoFS             bool
	// Stdout receives print output (default: discarded).
	Stdout io.Writer
	// ActionTimeout bounds one action run (default 30 s, LUA-ACTION-004).
	ActionTimeout time.Duration
	// LoadTimeout bounds running the file (default 30 s, nemo-choice), so
	// a file that never ends cannot hold up the server's start.
	LoadTimeout time.Duration
	// CheckSetting, when set, is asked before rex.set records key, with the
	// settings made so far; a non-empty answer refuses the call with that
	// reason (CFG-SET-002). The resume rules supply it, as this package
	// does not know their shapes.
	CheckSetting func(prior []Setting, key string) string
	// HasEngine, when set, reports whether the build has a terminal engine,
	// so that rex.set can refuse one it lacks (CFG-SET-005); the server and
	// the CLI pass internal/vt's Available.
	HasEngine func(name string) bool
	// PluginsDir, when set, is where server plugins are found
	// (TUI-PLUG-005): each enabled one runs after the file.
	PluginsDir string
	// StateDir, when set, is where plugins keep what they store
	// (TUI-PLUG-004); without it they keep it in memory.
	StateDir string
}

// Config is a loaded init.lua (spec/features/012-config-lua).
type Config struct {
	modules      []*moduleSpec
	module       *moduleSpec
	moduleCaller func(string) Caller
	blockTypes   []*BlockType
	timers       configTimers
	Path         string
	Exists       bool
	// Hash is the SHA-256 of the file's bytes (of nothing when missing).
	Hash string
	// Failed reports a Lua error that stopped the file before its end
	// (CFG-LOAD-002); the server then keeps its last good config.
	Failed      bool
	Bindings    []*Binding
	Removals    []*Removal
	Modes       []*Mode
	Actions     []*Action
	Settings    []Setting
	Diagnostics []Diagnostic
	// Hosts are the rex.host declarations, in file order; the server checks
	// them and reports their problems with the host list (HOSTS-DECL-001).
	Hosts []HostDecl
	// Templates are the rex.template declarations, valid ones only, in file
	// order (TUI-TPL-001).
	Templates []clientcore.Template
	// Plugins are the server plugins found, running or not; Finders the
	// finder sources of the file and its plugins (TUI-PLUG-002).
	Plugins []*Plugin
	Finders []*Finder

	// A plugin's own config: its name and the config it belongs to.
	plugin     string
	parent     *Config
	handlerFns []pluginHandler
	events     chan pluginEvent
	eventsDone chan struct{}
	store      *storage

	// pmu guards the plugins' failure counts and states, runtimeDiags
	// and retired.
	pmu          sync.Mutex
	runtimeDiags []Diagnostic
	retired      bool

	dir      string
	opts     LoadOptions
	nextID   int
	handlers int

	mu sync.Mutex // held by whichever action run is using L (LUA-ACTION-005)
	L  *lua.LState
	rt *runtime

	// In-flight runs, so that Close can stop them and wait: a run that
	// waits has let go of mu. Guarded by mu.
	runs    sync.WaitGroup
	cancels map[*context.CancelFunc]struct{}
	// closing is set by Close, under mu, before it waits for runs: no run
	// starts after it, so runs.Add never races runs.Wait.
	closing  bool
	released sync.Once
}

// startRun registers a run that holds mu and returns its context, already
// bounded by d; call the returned func when the run ends (with mu held).
func (c *Config) startRun(ctx context.Context, d time.Duration) (context.Context, func()) {
	budget, cancel := newBudget(ctx, d)
	if c.cancels == nil {
		c.cancels = map[*context.CancelFunc]struct{}{}
	}
	key := &cancel
	c.cancels[key] = struct{}{}
	c.runs.Add(1)
	return budget, func() {
		delete(c.cancels, key)
		cancel()
		c.runs.Done()
	}
}

// Mode returns the named mode, or nil.
func (c *Config) Mode(name string) *Mode {
	for _, m := range c.Modes {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// Action returns the named action, or nil.
func (c *Config) Action(name string) *Action {
	for _, a := range c.Actions {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// HasErrors reports whether any diagnostic is an error.
func HasErrors(ds []Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// Rel returns a source relative to the config's directory.
func (c *Config) Rel(source string) string { return relativize(c.dir, source) }

// Close releases the Lua state.
// Runs in progress, including ones waiting without the state, are
// cancelled and waited for first, so none touches a closed state.
func (c *Config) Close() { c.finish(true) }

// Drain releases a superseded generation after outstanding actions
// complete. Stop timers and event delivery first. A concurrent Close
// can still interrupt a blocked action before the final release.
func (c *Config) Drain() {
	c.Retire()
	c.finish(false)
}

func (c *Config) finish(interrupt bool) {
	c.mu.Lock()
	c.closing = true
	if interrupt {
		for k := range c.cancels {
			(*k)()
		}
	}
	c.mu.Unlock()
	c.runs.Wait()
	c.released.Do(func() {
		c.Retire()
		for _, p := range c.Plugins {
			if p.cfg != nil {
				p.cfg.finish(interrupt)
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rt != nil {
			c.rt.releaseResources()
		}
		if c.L != nil {
			c.L.Close()
			c.L = nil
		}
	})
}

// LoadConfig reads and runs the config file at path (CFG-FILE-001,
// CFG-LOAD-001..004). A missing file is an empty config.
func LoadConfig(path string, opts LoadOptions) *Config {
	src, err := os.ReadFile(path)
	c := newConfig(path, opts)
	switch {
	case err == nil:
		c.Exists = true
	case errors.Is(err, os.ErrNotExist):
	default:
		c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Message: err.Error()})
		c.Failed = true
	}
	sum := sha256.Sum256(src)
	c.Hash = hex.EncodeToString(sum[:])
	if c.Exists {
		c.run(path, string(src))
	}
	if !c.Failed && opts.PluginsDir != "" {
		c.loadPlugins(opts.PluginsDir)
	}
	c.loadModules()
	return c
}

// LoadConfigSource runs src as a config named name (tests, client scripts).
func LoadConfigSource(name, src string, opts LoadOptions) *Config {
	c := newConfig(name, opts)
	c.Exists = true
	sum := sha256.Sum256([]byte(src))
	c.Hash = hex.EncodeToString(sum[:])
	c.run(name, src)
	c.loadModules()
	return c
}

func newConfig(path string, opts LoadOptions) *Config {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.ActionTimeout == 0 {
		opts.ActionTimeout = 30 * time.Second
	}
	if opts.LoadTimeout == 0 {
		opts.LoadTimeout = 30 * time.Second
	}
	dir := ""
	if path != "" && filepath.IsAbs(path) {
		dir = filepath.Dir(path)
	}
	return &Config{Path: path, dir: dir, opts: opts}
}

func (c *Config) run(chunk, src string) {
	L := newState(c.dir, c.opts.Stdout, true)
	c.L = L
	r := &runtime{L: L, kind: kindConfig, loading: true, cfg: c, dir: c.dir, stdout: c.opts.Stdout}
	c.rt = r
	r.install()
	fn, err := L.Load(strings.NewReader(src), chunk)
	if err != nil {
		c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Message: luaErrorMessage(err)})
		c.Failed = true
		r.loading = false
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.opts.LoadTimeout)
	L.SetContext(ctx)
	L.Push(fn)
	err = L.PCall(0, 0, nil)
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%s: the file did not finish loading within %v", chunk, c.opts.LoadTimeout)
	}
	L.RemoveContext()
	cancel()
	if err != nil {
		c.Diagnostics = append(c.Diagnostics, errorDiagnostic(c.dir, luaErrorMessage(err)))
		c.Failed = true
	}
	r.loading = false
	if c.handlers > 0 && c.plugin == "" {
		s := "s"
		if c.handlers == 1 {
			s = ""
		}
		c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "warning",
			Message: fmt.Sprintf("%d rex.on handler%s here does nothing. Handlers in init.lua run from a later version of Rex", c.handlers, s)})
	}
}

// errorDiagnostic turns "DIR/file.lua:N: msg" into a diagnostic with a
// source.
func errorDiagnostic(dir, msg string) Diagnostic {
	msg = relativize(dir, msg)
	if src, rest, ok := splitSource(msg); ok {
		return Diagnostic{Severity: "error", Source: src, Message: rest}
	}
	return Diagnostic{Severity: "error", Message: msg}
}

// splitSource splits "file.lua:12: message".
func splitSource(s string) (string, string, bool) {
	i := strings.Index(s, ": ")
	if i < 0 {
		return "", "", false
	}
	src := s[:i]
	j := strings.LastIndex(src, ":")
	if j < 0 {
		return "", "", false
	}
	for _, r := range src[j+1:] {
		if r < '0' || r > '9' {
			return "", "", false
		}
	}
	if j+1 == len(src) {
		return "", "", false
	}
	return src, s[i+2:], true
}

// ---- running actions ----------------------------------------------------

// RunRequest is one action invocation (client.action, LUA-ACTION-001).
type RunRequest struct {
	Name   string
	Args   any // a JSON object (map) or nil
	Ctx    ActionContext
	Caller Caller
}

// RunResult is what an action produced.
type RunResult struct {
	Result        any
	HasResult     bool
	ClientActions []ClientAction
}

// ErrNoAction means the config defines no such action.
var ErrNoAction = errors.New("no such action")

// ActionError is an error raised by an action's Lua code.
type ActionError struct{ Msg string }

func (e *ActionError) Error() string { return e.Msg }

// RunAction runs a custom action. Runs share the config's one Lua state,
// each on a coroutine of its own: only one runs Lua at a time, but a run
// that waits (an API call, a program) lets go of the state until its wait
// is over, so other runs go on meanwhile (LUA-ACTION-005).
func (c *Config) RunAction(ctx context.Context, req RunRequest) (RunResult, error) {
	c.mu.Lock()
	if a := c.Action(req.Name); a != nil && a.owner != nil && a.owner != c {
		// A plugin's action runs in the plugin's own state.
		c.mu.Unlock()
		if msg := c.pluginOff(a.owner); msg != "" {
			return RunResult{}, &ActionError{Msg: msg}
		}
		res, err := a.owner.RunAction(ctx, req)
		c.notePluginRun(a.owner, err)
		return res, err
	}
	defer c.mu.Unlock()
	if c.L == nil || c.closing {
		return RunResult{}, ErrNoAction
	}
	a := c.Action(req.Name)
	if a == nil {
		return RunResult{}, ErrNoAction
	}
	ctx, done := c.startRun(ctx, c.opts.ActionTimeout)
	defer done()
	// The main state has no context, so the coroutine has no cancel
	// function of its own; ctx bounds it.
	th, _ := c.L.NewThread()
	th.SetContext(ctx)
	r := c.rt
	r.extra.profile.attach(th)
	defer r.recordCallback("action."+a.Name, time.Now())
	var queue []ClientAction
	r.loadRun(runState{ctx: ctx, caller: req.Caller, actx: req.Ctx, queue: &queue, current: c.L})
	r.active = true
	defer func() {
		r.active = false
		r.loadRun(runState{current: c.L})
	}()
	v, err := r.callAction(th, a, req.Args)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return RunResult{}, &ActionError{Msg: fmt.Sprintf("action %q took longer than %s", a.Name, c.opts.ActionTimeout)}
		}
		return RunResult{}, err
	}
	res := RunResult{ClientActions: queue}
	if v != lua.LNil && v != lua.LTrue {
		g, err := ToGo(v)
		if err != nil {
			return RunResult{}, &ActionError{Msg: fmt.Sprintf("action %q returned a value that cannot be sent: %v", a.Name, err)}
		}
		res.Result, res.HasResult = g, true
	}
	return res, nil
}

// callAction calls a.run(ctx, args) on L, the running coroutine.
func (r *runtime) callAction(L *lua.LState, a *Action, args any) (lua.LValue, error) {
	argt := ToLua(L, args)
	if _, ok := argt.(*lua.LTable); !ok {
		argt = L.NewTable()
	}
	L.Push(a.run)
	L.Push(r.actx.table(L))
	L.Push(argt)
	if err := L.PCall(2, 1, nil); err != nil {
		return nil, &ActionError{Msg: relativize(r.dir, luaErrorMessage(err))}
	}
	v := L.Get(-1)
	L.Pop(1)
	return v, nil
}

// ---- keymap -------------------------------------------------------------

// KeymapBinding is a binding as client.keymap lists it.
type KeymapBinding struct {
	BlockType string   `json:"block_type,omitempty"`
	Keys      []string `json:"keys"`
	Action    string   `json:"action"`
	Args      any      `json:"args,omitempty"`
	Source    string   `json:"source,omitempty"`
	Mode      string   `json:"mode,omitempty"`
}

// KeymapRemoval is a removal in a client.keymap request.
type KeymapRemoval struct {
	Keys   []string `json:"keys"`
	Action string   `json:"action,omitempty"`
	Mode   string   `json:"mode,omitempty"`
}

// KeymapLayer is a client's defaults or overrides.
type KeymapLayer struct {
	Name     string          `json:"name"`
	Bindings []KeymapBinding `json:"bindings"`
	Removals []KeymapRemoval `json:"removals"`
}

// KeymapAction describes an action (client.keymap, rex actions).
type ActionKey struct {
	Args json.RawMessage `json:"args,omitempty"`
	Key  string          `json:"key"`
}
type KeymapAction struct {
	Name        string      `json:"name"`
	Kind        string      `json:"kind,omitempty"`
	Title       string      `json:"title,omitempty"`
	Description string      `json:"description,omitempty"`
	Category    string      `json:"category,omitempty"`
	Keywords    string      `json:"keywords,omitempty"`
	Args        any         `json:"args,omitempty"`
	Repeats     bool        `json:"repeats,omitempty"`
	Keys        []ActionKey `json:"keys,omitempty"`
	NoPalette   bool        `json:"no_palette,omitempty"`
	Source      string      `json:"source,omitempty"`
}

// KeymapMode is a mode as client.keymap lists it.
type KeymapMode struct {
	Name      string     `json:"name"`
	Exclusive bool       `json:"exclusive"`
	Blocked   [][]string `json:"blocked,omitempty"`
}

// KeymapRequest is the client.keymap input.
type KeymapRequest struct {
	Actions       []KeymapAction `json:"actions"`
	Defaults      []KeymapLayer  `json:"defaults"`
	Overrides     []KeymapLayer  `json:"overrides"`
	ServerActions string         `json:"server_actions"`
}

// KeymapResult is the keymap part of the client.keymap reply.
type KeymapResult struct {
	Bindings    []KeymapBinding
	Diagnostics []Diagnostic
	Modes       []KeymapMode
}

// LuaActions lists the config's actions as keymap entries.
func (c *Config) LuaActions() []KeymapAction {
	out := []KeymapAction{}
	for _, a := range c.Actions {
		out = append(out, KeymapAction{Name: a.Name, Kind: "lua", Title: a.Title, Description: a.Description,
			Category: a.Category, Keywords: a.Keywords, Args: a.Args, Repeats: a.Repeats, Source: c.Rel(a.Source)})
	}
	return out
}

type stackEntry struct {
	b      KeymapBinding
	source string // layer name or file source, for messages
	layer  int    // 0 defaults, 1 config, 2 overrides
}

// Keymap merges the config with a client's defaults and overrides
// (CFG-KEYMAP-001..003). known lists the actions a binding may name; nil
// skips that check. Lower layers come first in req: defaults, then the
// config, then overrides; the result lists the top of each stack first.
func (c *Config) Keymap(req KeymapRequest, known map[string]KeymapAction) KeymapResult {
	return c.KeymapForBlocks(req, known, nil)
}

// KeymapForBlocks resolves action-dependent spellings after plugin registration.
func (c *Config) KeymapForBlocks(req KeymapRequest, known map[string]KeymapAction, blocks map[string][]ActionKey) KeymapResult {
	var stack []stackEntry
	removeFrom := func(maxLayer int, mode string, keys []string, action string) int {
		n := 0
		kept := stack[:0]
		for _, e := range stack {
			if e.layer < maxLayer && e.b.Mode == mode && equalKeys(e.b.Keys, keys) && (action == "" || e.b.Action == action) {
				n++
				continue
			}
			kept = append(kept, e)
		}
		stack = kept
		return n
	}
	var diags []Diagnostic
	for _, l := range req.Defaults {
		for _, b := range l.Bindings {
			b.Source = l.Name
			stack = append(stack, stackEntry{b: b, source: l.Name, layer: 0})
		}
		for _, r := range l.Removals {
			removeFrom(0, r.Mode, r.Keys, r.Action)
		}
	}
	// The config's removals apply to the client's defaults; its own
	// bindings were already removed while it loaded.
	for _, r := range c.Removals {
		if r.Key.Keys == nil {
			// rex.unbind{ mode = NAME } hides the whole mode below it.
			kept := stack[:0]
			for _, e := range stack {
				if e.layer != 0 || e.b.Mode != r.Key.Mode {
					kept = append(kept, e)
				}
			}
			stack = kept
			continue
		}
		// A mode key unbound without an action is blocked, not a removal
		// that must match something.
		if removeFrom(1, r.Key.Mode, r.Key.Keys, r.Action) == 0 && !removesDefault(r, blocks) && !(r.Key.Mode != "" && r.Action == "") {
			d := Diagnostic{Severity: "warning", Source: c.Rel(r.Source), Key: r.Key.Display()}
			if r.Action != "" {
				d.Message = fmt.Sprintf("%q is not bound to %q", r.Action, r.Key.Display())
				d.Action = r.Action
			} else {
				d.Message = fmt.Sprintf("nothing is bound to %q", r.Key.Display())
			}
			diags = append(diags, d)
		}
	}
	seen := map[string]string{}
	for _, b := range c.Bindings {
		_, block := blocks[b.Action]
		kb, d := b.forKeymap(block, c.Rel(b.Source))
		if d != nil {
			diags = append(diags, *d)
			continue
		}
		if b.Fn == nil {
			id := bindingSignature(kb)
			if first, ok := seen[id]; ok {
				diags = append(diags, Diagnostic{Severity: "warning", Source: kb.Source, Key: kb.Keys[0], Action: kb.Action, Message: fmt.Sprintf("duplicate binding for %q, first set at %s", kb.Action, first)})
				continue
			}
			seen[id] = kb.Source
		}
		stack = append(stack, stackEntry{b: kb, source: kb.Source, layer: 1})
	}
	for _, l := range req.Overrides {
		for _, r := range l.Removals {
			removeFrom(2, r.Mode, r.Keys, r.Action)
		}
		for _, b := range l.Bindings {
			b.Source = l.Name
			if _, ok := blocks[b.Action]; ok {
				if err := b.resolveBlock(); err != nil {
					diags = append(diags, Diagnostic{Severity: "error", Source: b.Source, Action: b.Action, Message: err.Error()})
					continue
				}
			}
			stack = append(stack, stackEntry{b: b, source: l.Name, layer: 2})
		}
	}
	// Top of the stack first.
	out := make([]KeymapBinding, 0, len(stack))
	for i := len(stack) - 1; i >= 0; i-- {
		out = append(out, stack[i].b)
	}
	// Checks against the actions the client and server offer.
	if known != nil {
		for _, e := range stack {
			if e.b.Action == "client.key.forward" {
				continue
			}
			a, ok := known[e.b.Action]
			d := Diagnostic{Severity: "warning", Source: e.source, Action: e.b.Action, Key: displayKeys(e.b.Mode, e.b.Keys)}
			if !ok {
				d.Message = fmt.Sprintf("unknown action %q", e.b.Action)
				diags = append(diags, d)
				continue
			}
			if msg := checkArgs(a.Args, e.b.Args); msg != "" {
				d.Message = fmt.Sprintf("arguments for %q: %s", e.b.Action, msg)
				diags = append(diags, d)
			}
		}
	}
	// A key that starts a sequence higher up can never fire on its own
	// (KEY-SEQ-002).
	for i := len(stack) - 1; i >= 0; i-- {
		hi := stack[i]
		if len(hi.b.Keys) < 2 {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			lo := stack[j]
			if lo.b.Mode == hi.b.Mode && len(lo.b.Keys) < len(hi.b.Keys) && equalKeys(lo.b.Keys, hi.b.Keys[:len(lo.b.Keys)]) {
				diags = append(diags, Diagnostic{Severity: "warning", Source: lo.source, Action: lo.b.Action, Key: displayKeys(lo.b.Mode, lo.b.Keys),
					Message: fmt.Sprintf("%q (%s) cannot fire, because key sequence %q is bound above it (%s)",
						displayKeys(lo.b.Mode, lo.b.Keys), lo.source, displayKeys(hi.b.Mode, hi.b.Keys), hi.source)})
			}
		}
	}
	modes := []KeymapMode{}
	used := map[string]bool{}
	for _, e := range stack {
		if e.b.Mode != "" {
			used[e.b.Mode] = true
		}
	}
	names := []string{}
	byName := map[string]*Mode{}
	for _, m := range c.Modes {
		names = append(names, m.Name)
		byName[m.Name] = m
	}
	for n := range used {
		if byName[n] == nil {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		km := KeymapMode{Name: n}
		if m := byName[n]; m != nil {
			km.Exclusive, km.Blocked = m.Exclusive, m.Blocked
			if !used[n] && len(m.Blocked) == 0 && m.Declared {
				diags = append(diags, Diagnostic{Severity: "warning", Source: c.Rel(m.Source), Mode: n,
					Message: fmt.Sprintf("mode %q is declared but nothing is bound in it", n)})
			}
		}
		modes = append(modes, km)
	}
	return KeymapResult{Bindings: out, Diagnostics: diags, Modes: modes}
}

func displayKeys(mode string, keys []string) string {
	return ParsedKey{Mode: mode, Keys: keys}.Display()
}

func equalKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkArgs does the small part of JSON Schema validation the keymap needs:
// required properties, unknown properties and basic types.
func checkArgs(schema, args any) string {
	var s map[string]any
	switch v := schema.(type) {
	case Schema:
		s = v
	case map[string]any:
		s = v
	default:
		return ""
	}
	a, _ := args.(map[string]any)
	props, _ := s["properties"].(map[string]any)
	if req, ok := s["required"].([]any); ok {
		for _, r := range req {
			name, _ := r.(string)
			if _, ok := a[name]; !ok {
				return fmt.Sprintf("missing required property %q", name)
			}
		}
	}
	keys := make([]string, 0, len(a))
	for k := range a {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p, ok := props[k]
		if !ok {
			if ap, ok := s["additionalProperties"].(bool); ok && !ap {
				return fmt.Sprintf("unknown property %q", k)
			}
			continue
		}
		if pm, ok := p.(map[string]any); ok {
			if t, ok := pm["type"].(string); ok && !jsonTypeMatches(t, a[k]) {
				return fmt.Sprintf("property %q must be of type %s", k, t)
			}
		}
	}
	return ""
}

func jsonTypeMatches(t string, v any) bool {
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		switch v.(type) {
		case float64, int, int64:
			return true
		}
		_, ok := v.(interface{ Float64() (float64, error) })
		return ok
	case "integer":
		switch x := v.(type) {
		case float64:
			return x == float64(int64(x))
		case int, int64:
			return true
		}
		if n, ok := v.(interface{ Float64() (float64, error) }); ok {
			f, _ := n.Float64()
			return f == float64(int64(f))
		}
		return false
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	}
	return true
}
