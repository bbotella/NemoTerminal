// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

// Server plugins (TUI-PLUG-001, -002, -004): each enabled plugin under the
// configuration directory's plugins/ runs its server.lua in a Lua state of
// its own, with init.lua's limits, after init.lua. What it declares is
// merged into the config under its name: actions and templates as
// NAME.x, modes as NAME-x. It cannot change settings, remove bindings or
// declare hosts, and its bindings sit under init.lua's.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// PluginFailureLimit is how many failures in a row (actions, handlers,
// finder sources) turn a plugin off until the next load.
const PluginFailureLimit = 3

// Plugin is a server plugin as the config found it.
type Plugin struct {
	Source      string  `json:"source,omitempty"`
	Module      string  `json:"module,omitempty"`
	ModuleFile  string  `json:"module_file,omitempty"`
	Program     *string `json:"program,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
	Name        string  `json:"name"`
	Version     string  `json:"version,omitempty"`
	Description string  `json:"description,omitempty"`
	Dir         string  `json:"dir,omitempty"`
	Disabled    bool    `json:"disabled,omitempty"`
	// Err is why it is off: it failed to load, or kept failing.
	Err string `json:"error,omitempty"`
	// Dropped counts the events it had no room for, being busy.
	Dropped int `json:"dropped_events,omitempty"`

	cfg      *Config // its own state; nil when it does not run
	failures int     // in a row, under the parent's pmu
}

// Running reports whether the plugin runs.
func (p *Plugin) Running() bool { return p.cfg != nil && p.Err == "" }

// handler is an rex.on handler of a plugin.
type pluginHandler struct {
	name string
	fn   *lua.LFunction
}

// Finder is a finder source declared with rex.finder (TUI-PLUG-002).
type Finder struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Source string `json:"source,omitempty"`
	items  *lua.LFunction
	owner  *Config
}

// FinderItem is one entry a finder source gives: what the finder shows,
// and the action that choosing it runs.
type FinderItem struct {
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	Action string `json:"action,omitempty"`
	Args   any    `json:"args,omitempty"`
}

// pluginEvent is an event handed to a plugin's handlers.
type pluginEvent struct {
	raw    json.RawMessage
	caller Caller
}

// loadPlugins runs the enabled server plugins under dir and merges them
// into c.
func (c *Config) loadPlugins(dir string) {
	found, _, err := clientcore.DiscoverPlugins(dir)
	if err != nil {
		c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Message: "plugins: " + err.Error()})
	}
	for _, f := range found {
		if f.Err == nil && !f.Manifest.Server() {
			continue // a client plugin: the UI's
		}
		p := &Plugin{Name: f.Name(), Version: f.Manifest.Version, Description: f.Manifest.Description, Dir: f.Dir}
		c.Plugins = append(c.Plugins, p)
		rel := relativize(c.dir, f.Dir)
		switch {
		case f.Err != nil:
			p.Err = f.Err.Error()
			c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Source: rel,
				Message: fmt.Sprintf("plugin %s is off: %s", p.Name, p.Err)})
			continue
		case f.Disabled():
			p.Disabled = true
			continue
		}
		path := filepath.Join(f.Dir, clientcore.PluginServerFile)
		src, err := os.ReadFile(path)
		if err != nil {
			p.Err = err.Error()
			c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Source: rel, Message: fmt.Sprintf("plugin %s is off: %v", p.Name, err)})
			continue
		}
		pc := newConfig(path, c.opts)
		pc.plugin, pc.parent = p.Name, c
		pc.store = openStorage(c.opts.StateDir, p.Name)
		pc.Exists = true
		pc.run(path, string(src))
		for _, d := range pc.Diagnostics {
			if d.Source != "" {
				d.Source = rel + "/" + d.Source
			}
			d.Message = "plugin " + p.Name + ": " + relativize(c.dir, d.Message)
			if !pc.Failed {
				c.Diagnostics = append(c.Diagnostics, d)
			}
		}
		if pc.Failed {
			p.Err = "it failed to load"
			for _, d := range pc.Diagnostics {
				if d.Severity == "error" {
					p.Err = relativize(c.dir, d.Message)
					if d.Source != "" {
						p.Err = rel + "/" + d.Source + ": " + p.Err
					}
					break
				}
			}
			c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error", Source: rel, Message: fmt.Sprintf("plugin %s is off: %s", p.Name, p.Err)})
			pc.Close()
			continue
		}
		p.cfg = pc
		c.mergePlugin(pc)
	}
}

// mergePlugin adds a loaded plugin's declarations to c. Its bindings go
// under init.lua's, and init.lua's removals apply to them.
func (c *Config) mergePlugin(pc *Config) {
	for _, a := range pc.Actions {
		a.owner = pc
		c.Actions = append(c.Actions, a)
	}
	var binds []*Binding
	for _, b := range pc.Bindings {
		removed := false
		for _, r := range c.Removals {
			if r.Key.Mode == b.Key.Mode && equalKeys(r.Key.Keys, b.Key.Keys) && (r.Action == "" || r.Action == b.Action) {
				removed = true
			}
		}
		if !removed {
			c.nextID++
			b.id = c.nextID
			binds = append(binds, b)
		}
	}
	c.Bindings = append(binds, c.Bindings...)
	for _, m := range pc.Modes {
		if c.Mode(m.Name) == nil {
			c.Modes = append(c.Modes, m)
		}
	}
	c.Templates = append(c.Templates, pc.Templates...)
	for _, f := range pc.Finders {
		f.owner = pc
		c.Finders = append(c.Finders, f)
	}
	if len(pc.handlerFns) > 0 {
		pc.events = make(chan pluginEvent, 256)
		pc.eventsDone = make(chan struct{})
		go pc.serveEvents()
	}
}

// pluginOf returns the plugin whose config is pc.
func (c *Config) pluginOf(pc *Config) *Plugin {
	for _, p := range c.Plugins {
		if p.cfg == pc {
			return p
		}
	}
	return nil
}

// pluginOff reports why the plugin of pc is off, or "".
func (c *Config) pluginOff(pc *Config) string {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if p := c.pluginOf(pc); p != nil && p.Err != "" {
		return fmt.Sprintf("plugin %s is off: %s", p.Name, p.Err)
	}
	return ""
}

// notePluginRun counts a plugin's failures in a row; the limit turns it
// off until the next load, with a diagnostic.
func (c *Config) notePluginRun(pc *Config, err error) {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	p := c.pluginOf(pc)
	if p == nil {
		return
	}
	if err == nil {
		p.failures = 0
		return
	}
	p.failures++
	if p.failures >= PluginFailureLimit && p.Err == "" {
		p.Err = fmt.Sprintf("it failed %d times in a row, the last time with: %v", p.failures, err)
		c.runtimeDiags = append(c.runtimeDiags, Diagnostic{Severity: "error", Source: relativize(c.dir, p.Dir),
			Message: fmt.Sprintf("plugin %s is off until the configuration is loaded again: %s", p.Name, p.Err)})
	}
}

// RuntimeDiagnostics are the problems found after loading: plugins
// turned off for failing.
func (c *Config) RuntimeDiagnostics() []Diagnostic {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	return append([]Diagnostic(nil), c.runtimeDiags...)
}

// PluginList is the server plugins found, with their state.
func (c *Config) PluginList() []Plugin {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	out := make([]Plugin, 0, len(c.Plugins)+len(c.modules))
	for _, m := range c.modules {
		out = append(out, m.info())
	}
	for _, p := range c.Plugins {
		out = append(out, Plugin{Name: p.Name, Version: p.Version, Description: p.Description, Dir: p.Dir, Disabled: p.Disabled, Err: p.Err, Dropped: p.Dropped})
	}
	return out
}

// DispatchEvent hands a server event frame (as clients receive it) to
// the plugins that handle events; each runs its handlers in order, on a
// goroutine of its own. caller makes the API caller for a plugin's
// handlers; skip, when it says so, keeps the event from a plugin (one
// whose own API call is running). An event a busy plugin has no room for
// is dropped, and counted.
func (c *Config) DispatchEvent(raw json.RawMessage, caller func(plugin string) Caller, skip func(plugin string) bool) {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if c.retired {
		return
	}
	for _, p := range c.Plugins {
		pc := p.cfg
		if pc == nil || pc.events == nil || p.Err != "" || (skip != nil && skip(p.Name)) {
			continue
		}
		select {
		case pc.events <- pluginEvent{raw: raw, caller: caller(p.Name)}:
		default:
			p.Dropped++
		}
	}
}

// HasEventHandlers reports whether a running plugin handles events.
func (c *Config) HasEventHandlers() bool {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	for _, p := range c.Plugins {
		if p.cfg != nil && p.cfg.events != nil && p.Err == "" {
			return true
		}
	}
	return false
}

// Retire stops the plugins' event handling, when a newer load replaces
// c. Actions already running finish.
func (c *Config) Retire() {
	c.pmu.Lock()
	if c.retired {
		c.pmu.Unlock()
		return
	}
	c.retired = true
	var waits []chan struct{}
	for _, p := range c.Plugins {
		if pc := p.cfg; pc != nil && pc.events != nil {
			close(pc.events)
			waits = append(waits, pc.eventsDone)
		}
	}
	c.pmu.Unlock()
	c.retireTimers()
	c.retireModules()
	for _, p := range c.Plugins {
		if p.cfg != nil {
			p.cfg.retireTimers()
		}
	}
	for _, w := range waits {
		<-w
	}
}

// serveEvents runs a plugin's handlers for each event it is given.
func (pc *Config) serveEvents() {
	defer close(pc.eventsDone)
	for ev := range pc.events {
		if pc.parent.pluginOff(pc) != "" {
			continue
		}
		e, ok := decodeEvent(ev.raw)
		if !ok {
			continue
		}
		var fns []*lua.LFunction
		for _, h := range pc.handlerFns {
			if e.matches(h.name) {
				fns = append(fns, h.fn)
			}
		}
		if len(fns) == 0 {
			continue
		}
		err := pc.runHandlers(fns, e, ev.caller)
		pc.parent.notePluginRun(pc, err)
		if err != nil {
			fmt.Fprintf(pc.opts.Stdout, "plugin %s: %v\n", pc.plugin, err)
		}
	}
}

// runHandlers calls fns(ctx, ev) in the plugin's state, each bounded by
// the action time limit.
func (pc *Config) runHandlers(fns []*lua.LFunction, e scriptEvent, caller Caller) error {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.L == nil || pc.closing {
		return nil
	}
	for _, fn := range fns {
		ctx, done := pc.startRun(context.Background(), pc.opts.ActionTimeout)
		th, _ := pc.L.NewThread()
		th.SetContext(ctx)
		r := pc.rt
		var queue []ClientAction
		r.loadRun(runState{ctx: ctx, caller: caller, actx: e.ctx, queue: &queue, current: pc.L})
		r.active = true
		th.Push(fn)
		th.Push(e.ctx.table(th))
		th.Push(ToLua(th, e.ev))
		err := th.PCall(2, 0, nil)
		r.active = false
		r.loadRun(runState{current: pc.L})
		timedOut := ctx.Err() == context.DeadlineExceeded
		done()
		if err != nil {
			if timedOut {
				return fmt.Errorf("a %s handler took longer than %s", e.typ, pc.opts.ActionTimeout)
			}
			return fmt.Errorf("%s", relativize(pc.dir, luaErrorMessage(err)))
		}
	}
	return nil
}

// ---- finder sources ---------------------------------------------------------

// finder is rex.finder{ name =, title =, items = function(ctx, query) }.
func (r *runtime) finder(L *lua.LState) int {
	if r.kind != kindConfig {
		L.RaiseError("rex.finder: finder sources are declared in the configuration file or a plugin")
	}
	if !r.loadOnly("rex.finder") {
		return 0
	}
	t, ok := L.Get(1).(*lua.LTable)
	if !ok {
		r.diag("error", fmt.Sprintf("rex.finder: expected a table, got %s", typeName(L.Get(1))))
		return 0
	}
	f := &Finder{Name: lua.LVAsString(t.RawGetString("name")), Title: lua.LVAsString(t.RawGetString("title")), Source: r.where()}
	items, _ := t.RawGetString("items").(*lua.LFunction)
	switch {
	case f.Name == "" || !validActionName(f.Name):
		r.diag("error", fmt.Sprintf("rex.finder: name %q must be letters a-z, digits and \"_\"", f.Name))
		return 0
	case items == nil:
		r.diag("error", `rex.finder: field "items" must be a function(ctx, query) returning the entries`)
		return 0
	}
	f.items = items
	f.Name = r.cfg.ownName(f.Name)
	if f.Title == "" {
		f.Title = f.Name
	}
	for i, old := range r.cfg.Finders {
		if old.Name == f.Name {
			r.diag("warning", fmt.Sprintf("rex.finder: %q is declared again; the later one is used", f.Name))
			r.cfg.Finders = append(r.cfg.Finders[:i], r.cfg.Finders[i+1:]...)
			break
		}
	}
	r.cfg.Finders = append(r.cfg.Finders, f)
	return 0
}

// Finder returns the named finder source, or nil.
func (c *Config) Finder(name string) *Finder {
	for _, f := range c.Finders {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// FinderItems runs a finder source's items function for query.
func (c *Config) FinderItems(ctx context.Context, name, query string, actx ActionContext, caller Caller) ([]FinderItem, error) {
	f := c.Finder(name)
	if f == nil {
		return nil, ErrNoAction
	}
	owner := f.owner
	if owner == nil {
		owner = c
	}
	if msg := c.pluginOff(owner); msg != "" {
		return nil, &ActionError{Msg: msg}
	}
	items, err := owner.runFinder(ctx, f, query, actx, caller)
	if owner != c {
		c.notePluginRun(owner, err)
	}
	return items, err
}

func (c *Config) runFinder(ctx context.Context, f *Finder, query string, actx ActionContext, caller Caller) ([]FinderItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.L == nil || c.closing {
		return nil, ErrNoAction
	}
	ctx, done := c.startRun(ctx, c.opts.ActionTimeout)
	defer done()
	th, _ := c.L.NewThread()
	th.SetContext(ctx)
	r := c.rt
	var queue []ClientAction
	r.loadRun(runState{ctx: ctx, caller: caller, actx: actx, queue: &queue, current: c.L})
	r.active = true
	defer func() {
		r.active = false
		r.loadRun(runState{current: c.L})
	}()
	th.Push(f.items)
	th.Push(actx.table(th))
	th.Push(lua.LString(query))
	if err := th.PCall(2, 1, nil); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, &ActionError{Msg: fmt.Sprintf("finder %q took longer than %s", f.Name, c.opts.ActionTimeout)}
		}
		return nil, &ActionError{Msg: relativize(c.dir, luaErrorMessage(err))}
	}
	v := th.Get(-1)
	th.Pop(1)
	g, err := ToGo(v)
	if err != nil {
		return nil, &ActionError{Msg: fmt.Sprintf("finder %q: %v", f.Name, err)}
	}
	list, ok := g.([]any)
	if m, isMap := g.(map[string]any); isMap && len(m) == 0 {
		list, ok = nil, true // an empty table
	}
	if !ok {
		return nil, &ActionError{Msg: fmt.Sprintf("finder %q must return a list of entries", f.Name)}
	}
	out := []FinderItem{}
	for i, e := range list {
		var it FinderItem
		switch x := e.(type) {
		case string:
			it.Text = x
		case map[string]any:
			it.Text, _ = x["text"].(string)
			it.Detail, _ = x["detail"].(string)
			it.Action, _ = x["action"].(string)
			it.Args = x["args"]
		}
		if it.Text == "" {
			return nil, &ActionError{Msg: fmt.Sprintf("finder %q: entry %d needs text", f.Name, i+1)}
		}
		if it.Action != "" && !strings.Contains(it.Action, ".") && c.plugin != "" {
			it.Action = c.plugin + "." + it.Action
		}
		out = append(out, it)
	}
	return out, nil
}

// ---- names ----------------------------------------------------------------

// ownName is a plugin's name for something it declares: NAME.x; outside
// a plugin, name itself.
func (c *Config) ownName(name string) string {
	if c.plugin == "" || strings.HasPrefix(name, c.plugin+".") {
		return name
	}
	return c.plugin + "." + name
}

// ownMode is a plugin's name for a mode: NAME, or NAME-x.
func (c *Config) ownMode(name string) string {
	if c.plugin == "" || name == "" || name == c.plugin || strings.HasPrefix(name, c.plugin+"-") {
		return name
	}
	return c.plugin + "-" + name
}

// notInPlugins is a function a plugin may not call.
func (r *runtime) notInPlugins(name, why string, f lua.LGFunction) lua.LGFunction {
	return func(L *lua.LState) int {
		if r.cfg != nil && r.cfg.plugin != "" {
			r.diag("error", fmt.Sprintf("%s: a plugin %s, so this line is ignored", name, why))
			return 0
		}
		return f(L)
	}
}

// ---- storage --------------------------------------------------------------

// storage keeps a plugin's values across restarts, globally, per session
// and per tab, in STATE_DIR/plugins/NAME.json (TUI-PLUG-004).
type storage struct {
	mu   sync.Mutex
	path string
	data map[string]map[string]any // scope ("" or session:ID / window:ID) → key → value
}

// MaxStorage bounds what one plugin keeps, as JSON.
const MaxStorage = 1 << 20

func openStorage(stateDir, plugin string) *storage {
	s := &storage{data: map[string]map[string]any{}}
	if stateDir == "" {
		return s // kept in memory only
	}
	s.path = filepath.Join(stateDir, "plugins", plugin+".json")
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &s.data)
		if s.data == nil {
			s.data = map[string]map[string]any{}
		}
	}
	return s
}

func (s *storage) get(scope, key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[scope][key]
}

func (s *storage) set(scope, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data[scope]
	old, had := m[key]
	if m == nil {
		m = map[string]any{}
		s.data[scope] = m
	}
	if v == nil {
		delete(m, key)
	} else {
		m[key] = v
	}
	if len(m) == 0 {
		delete(s.data, scope)
	}
	b, err := json.Marshal(s.data)
	if err == nil && len(b) > MaxStorage {
		err = fmt.Errorf("a plugin keeps at most %d bytes", MaxStorage)
	}
	if err == nil && s.path != "" {
		err = writeFileAtomic(s.path, b)
	}
	if err != nil {
		if had {
			m[key] = old
		} else {
			delete(m, key)
			if len(m) == 0 {
				delete(s.data, scope)
			}
		}
	}
	return err
}

func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), path)
}

// storageTable is rex.storage in a plugin: get(key), set(key, value), and
// session(ID) and tab(ID), which give the same for one session or tab
// (the current one when the ID is left out).
func (r *runtime) storageTable() *lua.LTable {
	L := r.L
	st := r.cfg.store
	scoped := func(scope func(L *lua.LState) string) *lua.LTable {
		t := L.NewTable()
		t.RawSetString("get", L.NewFunction(func(L *lua.LState) int {
			L.Push(ToLua(L, st.get(scope(L), L.CheckString(1))))
			return 1
		}))
		t.RawSetString("set", L.NewFunction(func(L *lua.LState) int {
			key := L.CheckString(1)
			v, err := ToGo(L.Get(2))
			if err == nil {
				err = st.set(scope(L), key, v)
			}
			if err != nil {
				L.RaiseError("rex.storage: %s", err.Error())
			}
			return 0
		}))
		return t
	}
	t := scoped(func(*lua.LState) string { return "" })
	for _, kind := range []struct{ fn, prefix, ctxKey string }{{"session", "session:", "session_id"}, {"tab", "window:", "window_id"}} {
		kind := kind
		t.RawSetString(kind.fn, L.NewFunction(func(L *lua.LState) int {
			id := L.OptString(1, "")
			if id == "" && kind.fn == "session" {
				id = r.actx.SessionID
			}
			if id == "" {
				L.RaiseError("rex.storage.%s: give the %s's ID", kind.fn, kind.fn)
			}
			L.Push(scoped(func(*lua.LState) string { return kind.prefix + id }))
			return 1
		}))
	}
	return t
}
