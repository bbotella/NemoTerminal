// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/tui/config"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// load runs the plugin's file on its goroutine.
func (p *Plugin) load(path, src string) error {
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	p.L = L
	config.OpenLibs(L)
	L.SetGlobal("print", L.NewFunction(func(L *lua.LState) int {
		parts := make([]string, L.GetTop())
		for i := range parts {
			parts[i] = L.ToStringMeta(L.Get(i + 1)).String()
		}
		p.m.host.Notify(p.Name + ": " + strings.Join(parts, " "))
		return 0
	}))
	L.SetGlobal("ui", p.api())
	fn, err := L.Load(strings.NewReader(src), path)
	if err != nil {
		return fmt.Errorf("%s", strings.ReplaceAll(luaMessage(err), p.Dir+"/", ""))
	}
	ctx, cancel := context.WithTimeout(context.Background(), LoadLimit)
	defer cancel()
	L.SetContext(ctx)
	defer L.RemoveContext()
	p.loading = true
	defer func() { p.loading = false }()
	if err := L.CallByParam(lua.P{Fn: fn, Protect: true}); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s did not finish loading within %v", clientcore.PluginClientFile, LoadLimit)
		}
		return fmt.Errorf("%s", strings.ReplaceAll(luaMessage(err), p.Dir+"/", ""))
	}
	return nil
}

// own is the plugin's name for what it declares: NAME.x.
func (p *Plugin) own(name string) string {
	if strings.HasPrefix(name, p.Name+".") {
		return name
	}
	return p.Name + "." + name
}

// declaring raises an error unless the file is loading.
func (p *Plugin) declaring(L *lua.LState, fn string) {
	if !p.loading {
		L.RaiseError("ui.%s: can only be called while the plugin loads", fn)
	}
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// api is the plugin's ui table (TUI-PLUG-003).
func (p *Plugin) api() *lua.LTable {
	L := p.L
	ui := L.NewTable()
	fn := func(name string, f lua.LGFunction) { ui.RawSetString(name, L.NewFunction(f)) }
	info := L.NewTable()
	info.RawSetString("name", lua.LString(p.Name))
	info.RawSetString("version", lua.LString(p.Version))
	info.RawSetString("dir", lua.LString(p.Dir))
	ui.RawSetString("plugin", info)

	// Declarations, while the file loads.
	fn("action", func(L *lua.LState) int {
		p.declaring(L, "action")
		t := L.CheckTable(1)
		str := func(k string) string { return lua.LVAsString(t.RawGetString(k)) }
		name := strings.TrimPrefix(str("name"), p.Name+".")
		run, _ := t.RawGetString("run").(*lua.LFunction)
		switch {
		case !validName(name):
			L.RaiseError("ui.action: name %q must be letters a-z, digits and \"_\"", name)
		case str("title") == "":
			L.RaiseError(`ui.action: field "title" is required`)
		case run == nil:
			L.RaiseError(`ui.action: field "run" must be a function(ctx, args)`)
		}
		a := Action{Name: p.own(name), Title: str("title"), Description: str("description"), Category: str("category")}
		if a.Category == "" {
			a.Category = "Plugins"
		}
		if s, ok := toGo(t.RawGetString("args")).(map[string]any); ok {
			a.Args = s
		}
		if _, dup := p.actions[a.Name]; !dup {
			p.decls = append(p.decls, a)
		}
		p.actions[a.Name] = run
		return 0
	})
	fn("bind", func(L *lua.LState) int {
		p.declaring(L, "bind")
		key := L.CheckString(1)
		action := L.CheckString(2)
		pb, err := clientcore.ParseBinding(key)
		if err != nil {
			L.RaiseError("ui.bind: %s", err.Error())
		}
		if !strings.Contains(action, ".") {
			action = p.own(action)
		}
		b := keymatch.Binding{Keys: pb.Keys, Mode: pb.Mode, Action: action}
		if L.GetTop() >= 3 && L.Get(3) != lua.LNil {
			b.Args, _ = json.Marshal(toGo(L.Get(3)))
		}
		p.binds = append(p.binds, b)
		return 0
	})
	fn("segment", func(L *lua.LState) int {
		p.declaring(L, "segment")
		t := L.CheckTable(1)
		f, _ := t.RawGetString("text").(*lua.LFunction)
		if f == nil {
			L.RaiseError(`ui.segment: field "text" must be a function(ctx) returning the text`)
		}
		s := &segment{name: lua.LVAsString(t.RawGetString("name")), fn: f}
		switch side := lua.LVAsString(t.RawGetString("side")); side {
		case "", "left":
		case "right":
			s.right = true
		default:
			L.RaiseError("ui.segment: side is left or right, not %q", side)
		}
		if n, ok := t.RawGetString("every").(lua.LNumber); ok {
			if n < 1 {
				L.RaiseError("ui.segment: every is at least 1 (second)")
			}
			s.every = time.Duration(float64(n) * float64(time.Second))
		}
		p.segs = append(p.segs, s)
		return 0
	})
	fn("decorate", func(L *lua.LState) int {
		p.declaring(L, "decorate")
		p.decorate = L.CheckFunction(1)
		return 0
	})
	fn("finder", func(L *lua.LState) int {
		p.declaring(L, "finder")
		t := L.CheckTable(1)
		name := strings.TrimPrefix(lua.LVAsString(t.RawGetString("name")), p.Name+".")
		items, _ := t.RawGetString("items").(*lua.LFunction)
		if !validName(name) {
			L.RaiseError("ui.finder: name %q must be letters a-z, digits and \"_\"", name)
		}
		if items == nil {
			L.RaiseError(`ui.finder: field "items" must be a function(ctx, query)`)
		}
		f := Finder{Name: p.own(name), Title: lua.LVAsString(t.RawGetString("title"))}
		if f.Title == "" {
			f.Title = f.Name
		}
		if _, dup := p.finders[f.Name]; !dup {
			p.fdecls = append(p.fdecls, f)
		}
		p.finders[f.Name] = items
		return 0
	})
	fn("on", func(L *lua.LState) int {
		p.declaring(L, "on")
		p.handlers = append(p.handlers, handler{name: L.CheckString(1), fn: L.CheckFunction(2)})
		return 0
	})

	// Calls, while it runs.
	fn("call", func(L *lua.LState) int {
		method := L.CheckString(1)
		var out any
		err := p.m.host.Call(p.callCtx(L), method, toGo(L.Get(2)), &out)
		if err != nil {
			L.Push(lua.LNil)
			L.Push(lua.LString(err.Error()))
			return 2
		}
		L.Push(toLua(L, out))
		return 1
	})
	fn("run", func(L *lua.LState) int {
		name := L.CheckString(1)
		if !strings.Contains(name, ".") {
			name = p.own(name)
		}
		var args json.RawMessage
		if L.Get(2) != lua.LNil {
			args, _ = json.Marshal(toGo(L.Get(2)))
		}
		var err error
		if f := p.actions[name]; f != nil {
			// Its own action: run here, not through the queue it is on.
			var a any
			_ = json.Unmarshal(args, &a)
			err = L.CallByParam(lua.P{Fn: f, NRet: 0, Protect: true}, p.ctxTable(), toLua(L, a))
		} else {
			err = p.m.host.Run(p.callCtx(L), name, args)
		}
		if err != nil {
			L.Push(lua.LNil)
			L.Push(lua.LString(luaMessage(err)))
			return 2
		}
		L.Push(lua.LTrue)
		return 1
	})
	fn("notify", func(L *lua.LState) int {
		p.m.host.Notify(L.CheckString(1))
		return 0
	})
	fn("refresh", func(L *lua.LState) int {
		p.async(p.refresh)
		return 0
	})
	fn("context", func(L *lua.LState) int {
		L.Push(p.ctxTable())
		return 1
	})
	fn("pick", func(L *lua.LState) int {
		t := L.CheckTable(1)
		done, _ := t.RawGetString("done").(*lua.LFunction)
		if done == nil {
			L.RaiseError(`ui.pick: field "done" must be a function(item)`)
		}
		items, err := p.items("ui.pick", t.RawGetString("items"))
		if err != nil {
			L.RaiseError("%s", err.Error())
		}
		title := lua.LVAsString(t.RawGetString("title"))
		p.m.host.Pick(title, items, func(i int) {
			p.async(func() {
				var arg lua.LValue = lua.LNil
				if i >= 0 && i < len(items) {
					arg = toLua(p.L, items[i])
				}
				_, err := p.call(done, arg)
				p.note(err)
			})
		})
		return 0
	})
	fn("overlay", func(L *lua.LState) int {
		t := L.CheckTable(1)
		o := &overlay{p: p}
		o.Plugin = p.Name
		o.Title = lua.LVAsString(t.RawGetString("title"))
		o.Width, o.Height = 40, 10
		if n, ok := t.RawGetString("width").(lua.LNumber); ok {
			o.Width = max(4, int(n))
		}
		if n, ok := t.RawGetString("height").(lua.LNumber); ok {
			o.Height = max(1, int(n))
		}
		o.draw, _ = t.RawGetString("draw").(*lua.LFunction)
		o.key, _ = t.RawGetString("key").(*lua.LFunction)
		o.mouse, _ = t.RawGetString("mouse").(*lua.LFunction)
		if o.draw == nil {
			L.RaiseError(`ui.overlay: field "draw" must be a function(ctx, size) returning lines`)
		}
		p.m.mu.Lock()
		p.m.nextID++
		o.ID = p.m.nextID
		p.m.overlays = append(p.m.overlays, o)
		p.m.mu.Unlock()
		p.redraw(o)
		h := L.NewTable()
		id := o.ID
		h.RawSetString("id", lua.LNumber(id))
		h.RawSetString("close", L.NewFunction(func(L *lua.LState) int { p.m.CloseOverlay(id); return 0 }))
		h.RawSetString("refresh", L.NewFunction(func(L *lua.LState) int {
			if o := p.m.overlayByID(id); o != nil {
				p.redraw(o)
			}
			return 0
		}))
		L.Push(h)
		return 1
	})
	ui.RawSetString("state", p.stateTable())
	return ui
}

// callCtx bounds a call the plugin makes by its own run's context.
func (p *Plugin) callCtx(L *lua.LState) context.Context {
	if ctx := L.Context(); ctx != nil {
		return ctx
	}
	ctx, cancel := context.WithTimeout(context.Background(), CallLimit)
	_ = cancel // ends with the timeout
	return ctx
}

// stateTable is ui.state: get(key), set(key, value), and session(ID) and
// tab(ID) for one session or tab (the current one when left out). What
// it holds is saved with the UI's state (TUI-PLUG-004).
func (p *Plugin) stateTable() *lua.LTable {
	L := p.L
	scoped := func(scope func(L *lua.LState) string) *lua.LTable {
		t := L.NewTable()
		t.RawSetString("get", L.NewFunction(func(L *lua.LState) int {
			key := L.CheckString(1)
			p.m.mu.Lock()
			v := p.stateData[scope(L)][key]
			p.m.mu.Unlock()
			L.Push(toLua(L, v))
			return 1
		}))
		t.RawSetString("set", L.NewFunction(func(L *lua.LState) int {
			key := L.CheckString(1)
			if err := p.setState(scope(L), key, toGo(L.Get(2))); err != nil {
				L.RaiseError("ui.state: %s", err.Error())
			}
			return 0
		}))
		return t
	}
	t := scoped(func(*lua.LState) string { return "" })
	for _, k := range []struct{ fn, prefix string }{{"session", "session:"}, {"tab", "window:"}} {
		k := k
		t.RawSetString(k.fn, L.NewFunction(func(L *lua.LState) int {
			id := L.OptString(1, "")
			if id == "" {
				c := p.m.host.Context()
				id = c.SessionID
				if k.fn == "tab" {
					id = c.WindowID
				}
			}
			if id == "" {
				L.RaiseError("ui.state.%s: there is no current %s", k.fn, k.fn)
			}
			L.Push(scoped(func(*lua.LState) string { return k.prefix + id }))
			return 1
		}))
	}
	return t
}

func (p *Plugin) setState(scope, key string, v any) error {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	data := map[string]map[string]any{}
	for s, m := range p.stateData {
		data[s] = m
	}
	m := map[string]any{}
	for k, x := range data[scope] {
		m[k] = x
	}
	if v == nil {
		delete(m, key)
	} else {
		m[key] = v
	}
	if len(m) == 0 {
		delete(data, scope)
	} else {
		data[scope] = m
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(raw) > MaxState {
		return fmt.Errorf("a plugin keeps at most %d bytes", MaxState)
	}
	p.stateData, p.stateRaw = data, raw
	if len(data) == 0 {
		p.stateRaw = nil
	}
	return nil
}

// ---- values ---------------------------------------------------------------

// toGo converts a Lua value: a table keyed only 1..n is a list, any other
// table an object (LUA-JSON-001).
func toGo(v lua.LValue) any {
	switch v := v.(type) {
	case lua.LBool:
		return bool(v)
	case lua.LNumber:
		return float64(v)
	case lua.LString:
		return string(v)
	case *lua.LTable:
		n := v.Len()
		count := 0
		v.ForEach(func(lua.LValue, lua.LValue) { count++ })
		if n > 0 && count == n {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, toGo(v.RawGetInt(i)))
			}
			return list
		}
		m := map[string]any{}
		v.ForEach(func(k, x lua.LValue) { m[k.String()] = toGo(x) })
		return m
	}
	return nil
}

// toLua converts a Go value (via JSON for structs).
func toLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case float64:
		return lua.LNumber(x)
	case int:
		return lua.LNumber(x)
	case string:
		return lua.LString(x)
	case []any:
		t := L.NewTable()
		for _, e := range x {
			t.Append(toLua(L, e))
		}
		return t
	case map[string]any:
		t := L.NewTable()
		for _, k := range sortedKeys(x) {
			t.RawSetString(k, toLua(L, x[k]))
		}
		return t
	}
	b, err := json.Marshal(v)
	if err != nil {
		return lua.LNil
	}
	var g any
	if json.Unmarshal(b, &g) != nil {
		return lua.LNil
	}
	return toLua(L, g)
}
