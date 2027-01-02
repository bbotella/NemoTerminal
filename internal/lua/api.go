// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

const (
	kindConfig = iota
	kindScript
)

// maxInvokeDepth bounds rex.invoke nesting (LUA-ACTION-003).
const maxInvokeDepth = 16

// runtime is the state behind one Lua environment's rex table.
type runtime struct {
	extra   previewRuntime
	L       *lua.LState
	kind    int
	loading bool // config: the file is loading; script: unused
	dir     string
	stdout  io.Writer
	cfg     *Config // config being built; for scripts, the script's own actions

	// Set while an action (config) holds the state. Each run keeps its own
	// copy in a runState while it waits without the state (LUA-ACTION-005).
	ctx    context.Context
	caller Caller
	actx   ActionContext
	queue  *[]ClientAction
	depth  int
	active bool // config: an action run holds cfg.mu

	script *Script // scripts only

	bindingIDs map[*lua.LTable]int // tables returned by rex.bindings
	handleMT   *lua.LTable         // metatable of block handles (blockhandle.go)
}

// where returns the caller's "file:line" for diagnostics.
func (r *runtime) where() string {
	w := strings.TrimSuffix(r.L.Where(1), ":")
	return w
}

// diag records a load-time diagnostic at the calling line.
func (r *runtime) diag(sev, msg string, extra ...func(*Diagnostic)) {
	if r.cfg == nil || r.kind != kindConfig {
		return
	}
	d := Diagnostic{Severity: sev, Source: relativize(r.dir, r.where()), Message: msg}
	for _, f := range extra {
		f(&d)
	}
	r.cfg.Diagnostics = append(r.cfg.Diagnostics, d)
}

// loadOnly raises the error for a load-time-only function called later.
func (r *runtime) loadOnly(name string) bool {
	if r.kind == kindConfig && !r.loading {
		r.L.RaiseError("%s: can only be called while the file loads", name)
		return false
	}
	return true
}

// runState is the part of the runtime that belongs to one action run.
type runState struct {
	ctx     context.Context
	caller  Caller
	actx    ActionContext
	queue   *[]ClientAction
	depth   int
	current *lua.LState // the state's current coroutine
}

func (r *runtime) saveRun() runState {
	return runState{ctx: r.ctx, caller: r.caller, actx: r.actx, queue: r.queue, depth: r.depth, current: r.L.G.CurrentThread}
}

func (r *runtime) loadRun(s runState) {
	r.ctx, r.caller, r.actx, r.queue, r.depth = s.ctx, s.caller, s.actx, s.queue, s.depth
	r.L.G.CurrentThread = s.current
}

// unlocked runs f, which must not touch Lua, while the action that called
// it lets go of the config's state, so that other actions run meanwhile
// (LUA-ACTION-005). The run takes the state back, with its own context,
// caller and queue, before it returns. Outside an action run (loading,
// scripts) f simply runs.
func (r *runtime) unlocked(f func()) {
	if r.kind != kindConfig || !r.active {
		f()
		return
	}
	s := r.saveRun()
	r.active = false
	r.loadRun(runState{current: r.L})
	r.cfg.mu.Unlock()
	defer func() {
		r.cfg.mu.Lock()
		r.active = true
		r.loadRun(s)
	}()
	f()
}

// callAPI calls method through c and converts the result.
func (r *runtime) callAPI(L *lua.LState, c Caller, method string, args lua.LValue) (lua.LValue, error) {
	var payload any
	if args != nil && args != lua.LNil {
		g, err := ToGo(args)
		if err != nil {
			return nil, err
		}
		payload = g
	}
	raw, err := r.callRaw(c, method, payload)
	if err != nil {
		return nil, err
	}
	return JSONToLua(L, raw), nil
}

// callRaw calls method through c. In an action the call runs without the
// state, and a cancelled run stops waiting for it (the in-process caller
// cannot be interrupted).
func (r *runtime) callRaw(c Caller, method string, payload any) (json.RawMessage, error) {
	if r.extra.inDraw {
		return nil, fmt.Errorf("cannot call the server while drawing")
	}
	ctx := r.context()
	if r.kind != kindConfig || !r.active {
		return c.Call(ctx, method, payload)
	}
	var raw json.RawMessage
	var err error
	r.unlocked(func() { raw, err = callCtx(ctx, c, method, payload) })
	return raw, err
}

// callCtx calls method and stops waiting when ctx ends.
func callCtx(ctx context.Context, c Caller, method string, payload any) (json.RawMessage, error) {
	type reply struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan reply, 1)
	go func() {
		raw, err := c.Call(ctx, method, payload)
		ch <- reply{raw, err}
	}()
	select {
	case rep := <-ch:
		return rep.raw, rep.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *runtime) context() context.Context {
	if r.ctx != nil {
		return r.ctx
	}
	return context.Background()
}

// install creates the rex table (and its nemo alias) in the state's
// globals (CFG-LOAD-001, LUA-SCRIPT-001).
func (r *runtime) install() {
	L := r.L
	r.bindingIDs = map[*lua.LTable]int{}
	rex := L.NewTable()
	fn := func(name string, f lua.LGFunction) { rex.RawSetString(name, L.NewFunction(f)) }

	fn("bind", r.bind)
	fn("unbind", r.notInPlugins("rex.unbind", "cannot take bindings away", r.unbind))
	fn("mode", r.mode)
	fn("bindings", r.bindings)
	fn("modes", r.modes)
	fn("action", r.action)
	fn("set", r.notInPlugins("rex.set", "cannot change the server's settings", r.set))
	fn("host", r.notInPlugins("rex.host", "cannot declare hosts", r.host))
	fn("finder", r.finder)
	if r.cfg != nil && r.cfg.plugin != "" {
		rex.RawSetString("storage", r.storageTable())
		plugin := L.NewTable()
		plugin.RawSetString("name", lua.LString(r.cfg.plugin))
		plugin.RawSetString("dir", lua.LString(r.dir))
		rex.RawSetString("plugin", plugin)
	}
	fn("servers", func(L *lua.LState) int { L.Push(L.NewTable()); return 1 })
	fn("server", func(L *lua.LState) int {
		L.RaiseError("rex.server: no server is labelled %q", L.CheckString(1))
		return 0
	})
	fn("on", r.on)
	fn("call", r.call)
	fn("invoke", r.invoke)
	fn("log", r.log)
	rex.RawSetString("session", proxyTable(L, r.sessionCall))
	block := L.NewTable()
	block.RawSetString("call", L.NewFunction(r.blockCall))
	r.installBlock(block)
	rex.RawSetString("block", block)
	client := proxyTable(L, r.clientCall)
	if mt, ok := L.GetMetatable(client).(*lua.LTable); ok {
		idx := mt.RawGetString("__index").(*lua.LFunction)
		queue := L.NewFunction(r.clientQueue)
		mt.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
			if L.CheckString(2) == "queue" {
				L.Push(queue)
				return 1
			}
			L.Push(idx)
			L.Push(L.Get(1))
			L.Push(L.Get(2))
			L.Call(2, 1)
			return 1
		}))
	}
	rex.RawSetString("client", client)
	ui := L.NewTable()
	for _, kind := range []string{"input", "pick"} {
		ui.RawSetString(kind, L.NewFunction(func(L *lua.LState) int { return r.ask(L, kind) }))
	}
	rex.RawSetString("ui", ui)
	rex.RawSetString("exec", r.execTable())
	rex.RawSetString("layout", layoutTable(L))
	rex.RawSetString("template", r.templateTable())
	rex.RawSetString("json", jsonTable(L))
	rex.RawSetString("match", matchTable(L))
	if r.kind == kindScript {
		r.script.installScript(rex)
	}
	r.installPreview(rex)
	L.SetGlobal("rex", rex)
	L.SetGlobal("nemo", rex) // nemo-extension alias (CFG-LOAD-001)
}

// ---- key bindings (config) ---------------------------------------------

// checkBindArgs finds the first value in a binding's argument table that
// has no JSON form, naming it the way KEY-BIND-003 describes: functions,
// threads and userdata, infinite and NaN numbers, a table that contains
// itself, and table keys that are neither strings nor numbers.
func checkBindArgs(t *lua.LTable, seen map[*lua.LTable]bool) error {
	if seen[t] {
		return fmt.Errorf("cannot encode a table that contains itself")
	}
	seen[t] = true
	defer delete(seen, t)
	var err error
	t.ForEach(func(k, v lua.LValue) {
		if err != nil {
			return
		}
		switch k.(type) {
		case lua.LString, lua.LNumber:
		default:
			err = fmt.Errorf("cannot encode Lua table key %s as JSON object key", k.Type())
			return
		}
		err = checkBindValue(v, seen)
	})
	return err
}

func checkBindValue(v lua.LValue, seen map[*lua.LTable]bool) error {
	switch x := v.(type) {
	case lua.LNumber:
		if f := float64(x); math.IsInf(f, 0) || math.IsNaN(f) {
			return fmt.Errorf("cannot encode infinity or NaN as JSON")
		}
	case *lua.LTable:
		return checkBindArgs(x, seen)
	case *lua.LFunction, *lua.LState, *lua.LUserData:
		return fmt.Errorf("cannot encode Lua %s as JSON", v.Type())
	}
	return nil
}

func (r *runtime) bind(L *lua.LState) int {
	if r.kind == kindScript {
		return 0 // no effect in scripts
	}
	if !r.loading {
		L.RaiseError("rex.bind: can only be called while the file loads")
	}
	c := r.cfg
	keyV := L.Get(1)
	key, ok := keyString(keyV)
	if !ok {
		r.diag("error", fmt.Sprintf("rex.bind: expected a string, got %s", typeName(keyV)))
		return 0
	}
	// The checks run in the reference's order (KEY-BIND-001, KEY-BIND-003):
	// the argument types are noted and the call dropped, but an empty
	// action name or arguments that cannot become JSON raise an error that
	// stops the file, before the key itself is parsed.
	var action string
	fn, isFn := L.Get(2).(*lua.LFunction)
	switch a := L.Get(2).(type) {
	case lua.LString:
		action = string(a)
	case *lua.LFunction:
	default:
		r.diag("error", fmt.Sprintf("rex.bind: expected an action name or function, got %s", typeName(L.Get(2))))
		return 0
	}
	if !isFn && action == "" {
		L.RaiseError("action name is required")
	}
	var args any
	if L.GetTop() >= 3 && L.Get(3) != lua.LNil {
		t, ok := L.Get(3).(*lua.LTable)
		if !ok {
			r.diag("error", fmt.Sprintf("rex.bind: expected a table, got %s", typeName(L.Get(3))))
			return 0
		}
		if err := checkBindArgs(t, map[*lua.LTable]bool{}); err != nil {
			L.RaiseError("binding arguments: %s", err.Error())
		}
		g, err := ToGo(t)
		if err != nil {
			L.RaiseError("binding arguments: %s", err.Error())
		}
		if _, isArr := g.([]any); isArr {
			g = map[string]any{}
		}
		args = g
	}
	pk, notation, err := parseTargetKey(string(key), !isFn)
	if err != nil {
		r.diag("error", err.Error())
		return 0
	}
	if c.plugin != "" {
		if isFn {
			r.diag("error", fmt.Sprintf("rex.bind: %q binds a function, but a plugin binds keys to actions: declare one with rex.action and bind its name", string(key)))
			return 0
		}
		pk.Mode = c.ownMode(pk.Mode)
		if !strings.Contains(action, ".") {
			action = c.ownName(action)
		}
	}
	if isFn && pk.Mode != "" {
		r.diag("error", fmt.Sprintf("rex.bind: %q binds a function, but a binding in a mode can only bind an action by name, so define one with rex.action and bind that", string(key)),
			func(d *Diagnostic) { d.Mode = pk.Mode })
		return 0
	}
	b := &Binding{blockNotation: notation, Key: pk, Source: r.where(), Action: action, Args: args}
	if isFn {
		b.Fn = fn
	}
	c.nextID++
	b.id = c.nextID
	c.Bindings = append(c.Bindings, b)
	if pk.Mode != "" {
		c.touchMode(pk.Mode, b.Source)
	}
	return 0
}

// touchMode makes sure a mode exists.
func (c *Config) touchMode(name, source string) *Mode {
	if m := c.Mode(name); m != nil {
		return m
	}
	m := &Mode{Name: name, Source: source}
	c.Modes = append(c.Modes, m)
	return m
}

func typeName(v lua.LValue) string {
	if v == lua.LNil {
		return "nil"
	}
	return v.Type().String()
}

func (r *runtime) unbind(L *lua.LState) int {
	if r.kind == kindScript {
		L.Push(lua.LNumber(0))
		return 1
	}
	if !r.loading {
		L.RaiseError("rex.unbind: can only be called while the file loads")
	}
	c := r.cfg
	if a, ok := L.Get(1).(*lua.LTable); ok {
		if id, known := r.bindingIDs[a]; known {
			// rex.unbind(binding) removes exactly one binding.
			n := 0
			kept := c.Bindings[:0]
			for _, b := range c.Bindings {
				if n == 0 && id == b.id {
					n++
					continue
				}
				kept = append(kept, b)
			}
			c.Bindings = kept
			L.Push(lua.LNumber(n))
			return 1
		}
		mode, msg := unbindModeField(a)
		if msg != "" {
			r.diag("error", "rex.unbind: "+msg)
			L.Push(lua.LNumber(0))
			return 1
		}
		// rex.unbind{ mode = NAME }: drop the mode together with everything
		// in it, and record a removal that hides the client's own bindings
		// in that mode (KEY-UNBIND-001).
		n := 0
		kept := c.Bindings[:0]
		for _, b := range c.Bindings {
			if b.Key.Mode == mode {
				n++
				continue
			}
			kept = append(kept, b)
		}
		c.Bindings = kept
		ms := c.Modes[:0]
		for _, m := range c.Modes {
			if m.Name != mode {
				ms = append(ms, m)
			}
		}
		c.Modes = ms
		rs := c.Removals[:0]
		for _, rm := range c.Removals {
			if rm.Key.Mode != mode {
				rs = append(rs, rm)
			}
		}
		c.Removals = append(rs, &Removal{Key: ParsedKey{Mode: mode}, Source: r.where()})
		L.Push(lua.LNumber(n))
		return 1
	}
	keyV := L.Get(1)
	key, ok := keyString(keyV)
	if !ok {
		r.diag("error", fmt.Sprintf("rex.unbind: expected a string, got %s", typeName(keyV)))
		L.Push(lua.LNumber(0))
		return 1
	}
	pk, notation, err := parseTargetKey(key, true)
	if err != nil {
		r.diag("error", err.Error())
		L.Push(lua.LNumber(0))
		return 1
	}
	var action string
	var fn *lua.LFunction
	switch t := L.Get(2).(type) {
	case *lua.LNilType:
	case lua.LString:
		if t == "" {
			L.RaiseError("action name is required")
		}
		action = string(t)
	case *lua.LFunction:
		fn = t
	default:
		r.diag("error", fmt.Sprintf("rex.unbind: expected an action name or function, got %s", typeName(t)))
		L.Push(lua.LNumber(0))
		return 1
	}
	n := 0
	kept := c.Bindings[:0]
	for _, b := range c.Bindings {
		if b.Key.Mode == pk.Mode && equalKeys(b.Key.Keys, pk.Keys) && notation.sameTarget(b.blockNotation, action) &&
			(action == "" && fn == nil || action != "" && b.Action == action || fn != nil && b.Fn == fn) {
			n++
			continue
		}
		kept = append(kept, b)
	}
	c.Bindings = kept
	if fn == nil {
		c.Removals = append(c.Removals, &Removal{blockNotation: notation, Key: pk, Action: action, Source: r.where()})
	}
	if pk.Mode != "" && action == "" && fn == nil {
		m := c.touchMode(pk.Mode, r.where())
		m.Blocked = append(m.Blocked, pk.Keys)
	}
	L.Push(lua.LNumber(n))
	return 1
}

// keyString accepts a key given as a string, or as a number Lua turns
// into one, the way Lua's own string arguments do.
func keyString(v lua.LValue) (string, bool) {
	switch x := v.(type) {
	case lua.LString:
		return string(x), true
	case lua.LNumber:
		return x.String(), true
	}
	return "", false
}

// unbindModeField reads the table form rex.unbind{ mode = NAME } and
// returns the mode, or the problem with the table (KEY-UNBIND-002).
func unbindModeField(t *lua.LTable) (string, string) {
	const want = "expected { mode = name } or a binding from rex.bindings"
	if t.RawGetString("key") != lua.LNil {
		return "", want + `, but the table has the field "key"`
	}
	switch m := t.RawGetString("mode").(type) {
	case *lua.LNilType:
		return "", want
	case lua.LString:
		if m == "" {
			return "", want
		}
		if !ValidModeName(string(m)) {
			return "", modeNameError(string(m)).Error()
		}
		return string(m), ""
	default:
		return "", fmt.Sprintf(`field "mode" must be a string, got %s`, typeName(m))
	}
}

func (r *runtime) mode(L *lua.LState) int {
	if r.kind == kindScript || !r.loadOnly("rex.mode") {
		return 0
	}
	// A malformed call is noted and declares nothing (KEY-MODE-002).
	nameV := L.Get(1)
	name, ok := nameV.(lua.LString)
	switch {
	case !ok:
		r.diag("error", fmt.Sprintf("rex.mode: expected a string, got %s", typeName(nameV)))
		return 0
	case name == "":
		r.diag("error", "rex.mode: a mode needs a name")
		return 0
	case !ValidModeName(string(name)):
		r.diag("error", "rex.mode: "+modeNameError(string(name)).Error())
		return 0
	}
	name = lua.LString(r.cfg.ownMode(string(name)))
	exclusive := false
	var unknown []string
	switch opts := L.Get(2).(type) {
	case *lua.LNilType:
	case *lua.LTable:
		var msg string
		opts.ForEach(func(k, v lua.LValue) {
			if msg != "" {
				return
			}
			ks, ok := k.(lua.LString)
			switch {
			case !ok:
				msg = fmt.Sprintf("rex.mode: option names must be strings, got %s", typeName(k))
			case ks == "exclusive":
				b, isBool := v.(lua.LBool)
				if !isBool {
					msg = fmt.Sprintf("rex.mode: option \"exclusive\" must be a boolean, got %s", typeName(v))
				}
				exclusive = bool(b)
			default:
				unknown = append(unknown, string(ks))
			}
		})
		if msg != "" {
			r.diag("error", msg)
			return 0
		}
	default:
		r.diag("error", fmt.Sprintf("rex.mode: expected a table, got %s", typeName(opts)))
		return 0
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		r.diag("warning", fmt.Sprintf("rex.mode: option %q is not supported by this version of Rex and was ignored", k))
	}
	m := r.cfg.touchMode(string(name), r.where())
	if m.Declared {
		r.diag("warning", fmt.Sprintf("mode %q is already declared at %s, so this declaration replaces its options", string(name), m.Source),
			func(d *Diagnostic) { d.Mode = string(name) })
	}
	m.Declared = true
	m.Source = r.where()
	m.Exclusive = exclusive
	return 0
}

func (r *runtime) bindings(L *lua.LState) int {
	if !r.loadOnly("rex.bindings") {
		return 0
	}
	out := L.NewTable()
	if r.kind == kindScript {
		L.Push(out)
		return 1
	}
	var fk, fm, fa string
	if f, ok := L.Get(1).(*lua.LTable); ok {
		fk, fm, fa = lua.LVAsString(f.RawGetString("key")), lua.LVAsString(f.RawGetString("mode")), lua.LVAsString(f.RawGetString("action"))
	}
	for _, b := range r.cfg.Bindings {
		key := strings.Join(b.Key.Keys, ">")
		if fk != "" {
			if pk, err := ParseKey(fk); err != nil || strings.Join(pk.Keys, ">") != key {
				continue
			}
		}
		if fm != "" && b.Key.Mode != fm || fa != "" && b.Action != fa {
			continue
		}
		t := L.NewTable()
		t.RawSetString("key", lua.LString(key))
		if b.Key.Mode != "" {
			t.RawSetString("mode", lua.LString(b.Key.Mode))
		}
		if b.Fn != nil {
			t.RawSetString("fn", b.Fn)
		} else {
			t.RawSetString("action", lua.LString(b.Action))
		}
		if b.Args != nil {
			t.RawSetString("args", ToLua(L, b.Args))
		}
		t.RawSetString("source", lua.LString(b.Source))
		r.bindingIDs[t] = b.id
		out.Append(t)
	}
	L.Push(out)
	return 1
}

func (r *runtime) modes(L *lua.LState) int {
	if !r.loadOnly("rex.modes") {
		return 0
	}
	out := L.NewTable()
	if r.kind == kindConfig {
		for _, m := range r.cfg.Modes {
			t := L.NewTable()
			t.RawSetString("name", lua.LString(m.Name))
			t.RawSetString("exclusive", lua.LBool(m.Exclusive))
			t.RawSetString("source", lua.LString(m.Source))
			out.Append(t)
		}
	}
	L.Push(out)
	return 1
}

// ---- actions ------------------------------------------------------------

func validActionName(n string) bool {
	if n == "" {
		return false
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

func (r *runtime) action(L *lua.LState) int {
	if r.kind == kindConfig && !r.loadOnly("rex.action") {
		return 0
	}
	if r.kind == kindScript && r.script.started {
		L.RaiseError("rex.action: can only be called while the script's top level runs")
	}
	t, ok := L.Get(1).(*lua.LTable)
	if !ok {
		r.scriptOrDiag(fmt.Sprintf("rex.action: expected a table, got %s", typeName(L.Get(1))))
		return 0
	}
	str := func(k string) string { return lua.LVAsString(t.RawGetString(k)) }
	a := &Action{Name: str("name"), Title: str("title"), Description: str("description"), Category: str("category"),
		Keywords: str("keywords"), Repeats: lua.LVAsBool(t.RawGetString("repeats")), Source: r.where()}
	if r.kind == kindConfig && r.cfg.plugin != "" {
		a.Name = strings.TrimPrefix(a.Name, r.cfg.plugin+".")
	}
	switch {
	case a.Name == "":
		r.scriptOrDiag(`rex.action: field "name" is required`)
		return 0
	case strings.Contains(a.Name, "."):
		r.scriptOrDiag(fmt.Sprintf("rex.action: action name %q: a dotted name belongs to a client or a block type", a.Name))
		return 0
	case !validActionName(a.Name):
		r.scriptOrDiag(fmt.Sprintf("rex.action: action name %q has a character outside a-z, 0-9 and \"_\"", a.Name))
		return 0
	case a.Title == "":
		r.scriptOrDiag(`rex.action: field "title" is required`)
		return 0
	}
	run, ok := t.RawGetString("run").(*lua.LFunction)
	if !ok {
		r.scriptOrDiag(`rex.action: field "run" is required`)
		return 0
	}
	a.run = run
	if a.Category == "" {
		a.Category = "Actions"
	}
	if r.kind == kindConfig {
		a.Name = r.cfg.ownName(a.Name)
	}
	if args := t.RawGetString("args"); args != lua.LNil {
		schema, err := argsSchema(args)
		if err != nil {
			r.scriptOrDiag("rex.action: " + err.Error())
			return 0
		}
		a.Args = schema
	}
	c := r.cfg
	for i, old := range c.Actions {
		if old.Name == a.Name {
			if r.kind == kindConfig {
				r.diag("warning", fmt.Sprintf("action %q is already defined at %s, so this definition replaces it", a.Name, old.Source))
			}
			c.Actions[i] = a
			return 0
		}
	}
	c.Actions = append(c.Actions, a)
	return 0
}

// scriptOrDiag reports a bad call: a diagnostic in a config, an error in
// a script.
func (r *runtime) scriptOrDiag(msg string) {
	if r.kind == kindScript {
		r.L.RaiseError("%s", msg)
	}
	r.diag("error", msg)
}

// argsSchema turns an action's args declaration into JSON Schema
// (CFG-ACTION-002). A declaration that has its own "type" key is passed
// through untouched; any other table maps field names to type names, where a
// "?" suffix marks the field optional.
func argsSchema(v lua.LValue) (any, error) {
	t, ok := v.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("args: expected a table, got %s", typeName(v))
	}
	if t.RawGetString("type") != lua.LNil {
		return ToGo(t)
	}
	props := map[string]any{}
	var required []any
	var err error
	names := []string{}
	t.ForEach(func(k, val lua.LValue) {
		if err != nil {
			return
		}
		name, ok := k.(lua.LString)
		if !ok {
			err = fmt.Errorf("args: argument names must be strings")
			return
		}
		typ, ok := val.(lua.LString)
		if !ok {
			err = fmt.Errorf("args: argument %q: expected a type name, got %s", string(name), typeName(val))
			return
		}
		ts := string(typ)
		opt := strings.HasSuffix(ts, "?")
		ts = strings.TrimSuffix(ts, "?")
		switch ts {
		case "string", "number", "integer", "boolean", "object", "array":
			props[string(name)] = map[string]any{"type": ts}
		case "any":
			props[string(name)] = map[string]any{}
		default:
			err = fmt.Errorf("args: argument %q: unknown type %q", string(name), ts)
			return
		}
		if !opt {
			names = append(names, string(name))
		}
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	for _, n := range names {
		required = append(required, n)
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s, nil
}

// ---- settings -------------------------------------------------------------

// knownSetting reports whether nemo knows the setting key: resume.defaults
// and resume.trust with what lies below it (feature 010 reads them).
func knownSetting(key string) bool {
	return key == "resume.defaults" || key == "resume.trust" || strings.HasPrefix(key, "resume.trust.") ||
		key == "terminal.program" || key == "terminal.program_version" ||
		key == "limits.sessions" || key == "limits.windows" || key == "limits.panes" ||
		key == "terminal.engine"
}

// KnownEngines are the terminal.engine values (CFG-SET-005); internal/vt
// has the same list, which this package may not import (ARCH-BOUNDARY-001).
var KnownEngines = []string{"cvt", "libghostty-vt"}

// engineValue checks a terminal.engine value (CFG-SET-005): one of
// KnownEngines that the build has, when has can tell.
func engineValue(key string, v lua.LValue, has func(string) bool) string {
	str, ok := v.(lua.LString)
	if !ok || !slices.Contains(KnownEngines, string(str)) {
		return fmt.Sprintf("rex.set: %q takes %q or %q", key, KnownEngines[0], KnownEngines[1])
	}
	if has != nil && !has(string(str)) {
		return fmt.Sprintf("rex.set: this nemo was built without the %s engine, so %q has no effect", str, key)
	}
	return ""
}

// maxLimit bounds the limits.* settings (CFG-SET-004).
const maxLimit = 100000

// limitValue checks a limits.* value: a whole number from 1 to maxLimit.
func limitValue(key string, v lua.LValue) string {
	n, ok := v.(lua.LNumber)
	if !ok || float64(n) != math.Trunc(float64(n)) || n < 1 || n > maxLimit {
		return fmt.Sprintf("rex.set: %q takes a whole number from 1 to %d", key, maxLimit)
	}
	return ""
}

// termProgramValue checks a terminal.program or terminal.program_version
// value (CFG-SET-003): a short printable string, or false for none.
func termProgramValue(key string, v lua.LValue) string {
	if v == lua.LFalse {
		return ""
	}
	str, ok := v.(lua.LString)
	if !ok {
		return fmt.Sprintf("rex.set: %q takes a string, or false for none, not %s", key, typeName(v))
	}
	if str == "" || len(str) > 64 || strings.ContainsAny(string(str), "=\x00") || !printable(string(str)) {
		return fmt.Sprintf("rex.set: %q takes 1 to 64 printable characters without \"=\"", key)
	}
	return ""
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || !utf8.ValidRune(r) {
			return false
		}
	}
	return utf8.ValidString(s)
}

// settingShape checks what rex.set itself can tell about a resume setting
// (CFG-SET-002); feature 010 checks the rest.
func settingShape(key string, v lua.LValue, opts LoadOptions) string {
	if v == lua.LNil {
		return fmt.Sprintf("rex.set(%q): the value is nil; use false to remove the item", key)
	}
	_, isTable := v.(*lua.LTable)
	switch {
	case key == "terminal.program" || key == "terminal.program_version":
		return termProgramValue(key, v)
	case strings.HasPrefix(key, "limits."):
		return limitValue(key, v)
	case key == "terminal.engine":
		return engineValue(key, v, opts.HasEngine)
	case key == "resume.defaults":
		if v.Type() != lua.LTBool {
			return fmt.Sprintf("rex.set: %q takes true or false, not %s", key, typeName(v))
		}
	case key == "resume.trust":
		if !isTable {
			return fmt.Sprintf("rex.set: %q takes a table of rules, not %s", key, typeName(v))
		}
	case !strings.Contains(strings.TrimPrefix(key, "resume.trust."), "."):
		if !isTable && v != lua.LFalse {
			return fmt.Sprintf("rex.set: %q takes a rule table, or false to remove the rule, not %s", key, typeName(v))
		}
	}
	return ""
}

func (r *runtime) set(L *lua.LState) int {
	if r.kind == kindScript {
		return 0
	}
	if !r.loading {
		L.RaiseError("rex.set: settings can only be set while the file loads")
	}
	key, ok := L.Get(1).(lua.LString)
	if !ok {
		r.diag("error", fmt.Sprintf("rex.set: expected a string, got %s", typeName(L.Get(1))))
		return 0
	}
	if key == "open.handlers" || strings.HasPrefix(string(key), "open.handlers.") {
		r.setOpenHandler(string(key), L.Get(2))
		return 0
	}
	if !knownSetting(string(key)) {
		r.diag("warning", fmt.Sprintf("rex.set: this version of Rex does not know the setting %q, so this line has no effect", string(key)))
		return 0
	}
	if msg := settingShape(string(key), L.Get(2), r.cfg.opts); msg != "" {
		r.diag("error", msg)
		return 0
	}
	v, err := ToGo(L.Get(2))
	if err != nil {
		r.diag("error", "rex.set: "+err.Error())
		return 0
	}
	if check := r.cfg.opts.CheckSetting; check != nil {
		if msg := check(r.cfg.Settings, string(key)); msg != "" {
			r.diag("error", "rex.set: "+msg)
			return 0
		}
	}
	r.cfg.Settings = append(r.cfg.Settings, Setting{Key: string(key), Value: v, Source: relativize(r.dir, r.where())})
	return 0
}

// ---- events (config side) -------------------------------------------------

func (r *runtime) on(L *lua.LState) int {
	if r.kind == kindScript {
		return r.script.on(L)
	}
	if !r.loading {
		L.RaiseError("rex.on: can only be called while the file loads")
	}
	if r.cfg.plugin != "" {
		// A plugin's handlers run on the server's events (TUI-PLUG-002).
		name := L.CheckString(1)
		r.cfg.handlerFns = append(r.cfg.handlerFns, pluginHandler{name: name, fn: L.CheckFunction(2)})
		return 0
	}
	r.cfg.handlers++
	return 0
}

// ---- calling the server -----------------------------------------------------

// noClient reports a session API call made while a config loads, where no
// client is in scope (CFG-LOAD-004).
func (r *runtime) noClient(fn, method string) int {
	msg := fmt.Sprintf("the configuration file cannot call %s here: there is no client in scope", method)
	r.diag("warning", fn+": "+msg)
	r.L.Push(lua.LNil)
	r.L.Push(lua.LString(msg))
	return 2
}

// apiCaller returns the caller for API calls, or nil when there is none.
func (r *runtime) apiCaller() Caller {
	if r.extra.inDraw {
		return nil
	}
	if r.kind == kindScript {
		return r.script.caller
	}
	if r.loading {
		return nil
	}
	return r.caller
}

// sessionID is the session API calls default to.
func (r *runtime) sessionID() string {
	if r.kind == kindScript {
		return r.script.currentSession()
	}
	return r.actx.SessionID
}

func (r *runtime) blockID() string {
	if r.kind == kindScript {
		return r.script.currentBlock()
	}
	return r.actx.BlockID
}

func (r *runtime) call(L *lua.LState) int {
	method := L.CheckString(1)
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.call", method)
	}
	v, err := r.callAPI(L, c, method, L.Get(2))
	return pushResult(L, v, err)
}

func (r *runtime) sessionCall(L *lua.LState, name string) int {
	method := "session." + name
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.session."+name, method)
	}
	sid := r.sessionID()
	if hs := handleSession(L.Get(1)); hs != "" {
		sid = hs // a handle as block_id brings its session (LUA-BLOCK-003)
	}
	args := withField(L, L.Get(1), "session_id", sid)
	return r.proxyCall(L, c, "session", name, args)
}

func (r *runtime) clientCall(L *lua.LState, name string) int {
	method := "client." + name
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.client."+name, method)
	}
	clientID := r.actx.ClientID
	if r.kind == kindScript {
		clientID = r.script.opts.ClientID
	}
	args := withField(L, L.Get(1), "client_id", clientID)
	if hs := handleSession(L.Get(1)); hs != "" {
		args = withField(L, args, "session_id", hs) // LUA-BLOCK-003
	}
	if args.RawGetString("client_id") == lua.LNil {
		L.Push(lua.LNil)
		L.Push(lua.LString("no client asked for this work: pass client_id"))
		return 2
	}
	return r.proxyCall(L, c, "client", name, args)
}

// blockCall backs rex.block.call. It invokes creator.method on the current
// block, forwarding the optional args table.
func (r *runtime) blockCall(L *lua.LState) int {
	creator, method := L.CheckString(1), L.CheckString(2)
	full := creator + "." + method
	c := r.apiCaller()
	if c == nil {
		return r.noClient("rex.block.call", full)
	}
	args := L.Get(3)
	if args == lua.LNil {
		args = L.NewTable()
	}
	payload := L.NewTable()
	payload.RawSetString("args", args)
	if s := r.sessionID(); s != "" {
		payload.RawSetString("session_id", lua.LString(s))
	}
	if b := r.blockID(); b != "" {
		payload.RawSetString("block_id", lua.LString(b))
	}
	v, err := r.callAPI(L, c, full, payload)
	return pushResult(L, v, err)
}

func (r *runtime) clientQueue(L *lua.LState) int {
	name := L.CheckString(1)
	if r.kind == kindScript {
		return r.script.queue(L, name)
	}
	if r.loading || r.queue == nil {
		L.RaiseError("rex.client.queue: can only be called from an action")
	}
	var args any
	if L.GetTop() >= 2 && L.Get(2) != lua.LNil {
		g, err := ToGo(L.Get(2))
		if err != nil {
			L.RaiseError("rex.client.queue: %v", err)
		}
		args = g
	}
	*r.queue = append(*r.queue, ClientAction{Action: name, Args: args})
	return 0
}

// invoke runs another custom action: the config's own in a config, the
// script's own or else the server's in a script (LUA-ACTION-003).
func (r *runtime) invoke(L *lua.LState) int {
	name := L.CheckString(1)
	if r.kind == kindConfig && r.loading {
		r.diag("warning", "rex.invoke: actions cannot run while the file loads")
		L.Push(lua.LNil)
		L.Push(lua.LString("actions cannot run while the file loads"))
		return 2
	}
	a := r.cfg.Action(name)
	if a == nil {
		if r.kind == kindScript {
			return r.script.invokeServer(L, name, L.Get(2))
		}
		L.Push(lua.LNil)
		L.Push(lua.LString(fmt.Sprintf("the configuration file defines no action %q", name)))
		return 2
	}
	if r.depth >= maxInvokeDepth {
		L.Push(lua.LNil)
		L.Push(lua.LString(fmt.Sprintf("rex.invoke: actions nest more than %d deep", maxInvokeDepth)))
		return 2
	}
	args, err := ToGo(L.Get(2))
	if err != nil {
		return pushResult(L, nil, err)
	}
	r.depth++
	v, err := r.callAction(L, a, args)
	r.depth--
	if err != nil {
		return pushResult(L, nil, err)
	}
	L.Push(v)
	return 1
}

func (r *runtime) log(L *lua.LState) int {
	level, msg := "info", ""
	if L.GetTop() >= 2 {
		level, msg = L.CheckString(1), L.ToStringMeta(L.Get(2)).String()
	} else {
		msg = L.ToStringMeta(L.Get(1)).String()
	}
	source := relativize(r.dir, strings.TrimSuffix(L.Where(1), ":"))
	for _, line := range strings.Split(msg, "\n") {
		if r.kind == kindScript {
			r.script.logf(level, line)
		} else if log := r.cfg.opts.Log; log != nil {
			log(level, source, line)
		}
	}
	return 0
}
