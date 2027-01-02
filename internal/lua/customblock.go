// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"

	lua "github.com/yuin/gopher-lua"
)

// BlockHooks keep the server and its locks out of the interpreter.
// Changed must be nonblocking. Prompt runs without the interpreter lock.
type BlockHooks struct {
	SessionID func() string // current session, sampled when a callback begins
	Caller    Caller
	Changed   func()
	Prompt    func(context.Context, map[string]any) (any, string)
}

type BlockEffect struct {
	Kind string
	Text string
	Data any
}

type BlockStatus struct {
	Visible, Checked, Disabled bool
	Reason                     string
}

type CustomBlock struct {
	def            *BlockType
	id             string
	options, saved json.RawMessage
	self           *lua.LTable
	hooks          BlockHooks
	timers         map[*configTimer]struct{}
	closed         bool
	effects        []BlockEffect
}

func (d *BlockType) NewBlock(id string, options, saved json.RawMessage, hooks BlockHooks) *CustomBlock {
	return &CustomBlock{def: d, id: id, options: options, saved: saved, hooks: hooks, timers: map[*configTimer]struct{}{}}
}

func (b *CustomBlock) runLocked(ctx context.Context, name string, d time.Duration, fn func(*lua.LState) error) error {
	c := b.def.owner
	if b.closed {
		return fmt.Errorf("block closed")
	}
	act := ActionContext{BlockID: b.id, Origin: "block"}
	if b.hooks.SessionID != nil {
		act.SessionID = b.hooks.SessionID()
	}
	if name == "create" || name == "timer" || name == "close" {
		act.Origin = name
	}
	return c.callbackLocked(ctx, b.def.Name+"."+name, d, b.hooks.Caller, act, fn)
}

func (b *CustomBlock) changed() {
	if b.hooks.Changed != nil {
		b.hooks.Changed()
	}
}

func (b *CustomBlock) Create(ctx context.Context) error {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	options, err := checkedObject(b.def.Options, b.options)
	if err != nil {
		return err
	}
	return b.runLocked(ctx, "create", 2*time.Second, func(L *lua.LState) error {
		self := L.NewTable()
		b.self = self
		self.RawSetString("id", lua.LString(b.id))
		self.RawSetString("options", ToLua(L, options))
		self.RawSetString("cache", L.NewTable())
		saved, ok := JSONToLua(L, b.saved).(*lua.LTable)
		if !ok {
			saved = L.NewTable()
		}
		self.RawSetString("state", saved)
		methods := L.NewTable()
		b.def.def.ForEach(func(k, v lua.LValue) { methods.RawSet(k, v) })
		b.selfMethods(L, methods)
		mt := L.NewTable()
		mt.RawSetString("__index", methods)
		L.SetMetatable(self, mt)
		if f := b.def.create; f != nil {
			return L.CallByParam(lua.P{Fn: f, Protect: true}, self)
		}
		return nil
	})
}

func (b *CustomBlock) selfMethods(L *lua.LState, m *lua.LTable) {
	c := b.def.owner
	method := func(name string, fn lua.LGFunction) {
		m.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			if b.closed || c.rt.extra.inDraw {
				L.RaiseError("self:%s is not available here", name)
			}
			if L.Get(1) != b.self {
				L.ArgError(1, "expected the block")
			}
			return fn(L)
		}))
	}
	for _, name := range []string{"redraw", "close", "set_title", "emit", "copy"} {
		method(name, func(L *lua.LState) int {
			if name != "redraw" {
				fx := BlockEffect{Kind: name}
				if name != "close" {
					fx.Text = L.CheckString(2)
				}
				if name == "emit" {
					data, e := ToGo(L.Get(3))
					if e != nil {
						L.RaiseError("emit: %s", e)
					}
					fx.Data = data
				}
				if len(b.effects) >= 128 {
					L.RaiseError("too many pending effects")
				}
				b.effects = append(b.effects, fx)
			}
			b.changed()
			return 0
		})
	}
	for _, kind := range []string{"input", "pick"} {
		method(kind, func(L *lua.LState) int {
			arg, err := ToGo(L.CheckTable(2))
			if err != nil {
				L.RaiseError("%v", err)
			}
			prompt, ok := arg.(map[string]any)
			if !ok {
				L.ArgError(2, "expected prompt options")
			}
			prompt["kind"] = kind
			var result any
			why := "no_client"
			if c.rt.actx.Origin != "block" {
				L.RaiseError("self:%s requires a block method or key", kind)
			}
			if b.hooks.Prompt != nil {
				ctx := c.rt.context()
				c.rt.unlocked(func() {
					defer pauseForAnswer(ctx)()
					ask, cancel := context.WithTimeout(ctx, time.Hour)
					defer cancel()
					result, why = b.hooks.Prompt(ask, prompt)
				})
			}
			L.Push(ToLua(L, result))
			if why != "" && why != "cancelled" {
				L.Push(lua.LString(why))
				return 2
			}
			return 1
		})
	}
	for _, name := range []string{"after", "every"} {
		method(name, func(L *lua.LState) int {
			secs, cb := float64(L.CheckNumber(2)), L.CheckFunction(3)
			repeat := name == "every"
			var timer *configTimer
			timer = c.timerHandle(L, secs, repeat, func() error {
				if !repeat {
					delete(b.timers, timer)
				}
				if b.closed {
					return nil
				}
				err := b.runLocked(context.Background(), "timer", time.Second, func(L *lua.LState) error { return L.CallByParam(lua.P{Fn: cb, Protect: true}, b.self) })
				b.changed()
				return err
			})
			for old := range b.timers {
				if _, ok := c.timers.entries[old]; !ok {
					delete(b.timers, old)
				}
			}
			b.timers[timer] = struct{}{}
			return 1
		})
	}
}

func (b *CustomBlock) Close() {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	if b.closed {
		return
	}
	if f := b.def.close; f != nil && b.self != nil {
		_ = b.runLocked(context.Background(), "close", 200*time.Millisecond, func(L *lua.LState) error {
			return L.CallByParam(lua.P{Fn: f, Protect: true}, b.self)
		})
	}
	b.closed = true
	for t := range b.timers {
		c.stopTimer(t)
	}
	b.timers = nil
}

func (b *CustomBlock) State() (json.RawMessage, error) {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	if b.self == nil {
		return b.saved, nil
	}
	v, e := EncodeJSON(b.self.RawGetString("state"), false)
	if len(v) > 1<<20 {
		return nil, fmt.Errorf("block state exceeds 1 MiB")
	}
	return v, e
}

func (b *CustomBlock) Effects() []BlockEffect {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	list := b.effects
	b.effects = nil
	return list
}

func evalBlock(L *lua.LState, f *lua.LFunction, args ...lua.LValue) (lua.LValue, error) {
	if e := L.CallByParam(lua.P{Fn: f, NRet: 1, Protect: true}, args...); e != nil {
		return lua.LNil, e
	}
	val := L.Get(-1)
	L.Pop(1)
	return val, nil
}

func (b *CustomBlock) test(L *lua.LState, m *BlockMethod) (BlockStatus, error) {
	s := BlockStatus{Visible: true}
	c := b.def.owner
	old := c.rt.extra.inDraw
	c.rt.extra.inDraw = true
	defer func() { c.rt.extra.inDraw = old }()
	if m.when != nil {
		if e := L.CallByParam(lua.P{Fn: m.when, Protect: true, NRet: 2}, b.self); e != nil {
			return s, e
		}
		v := L.Get(-2)
		s.Reason = lua.LVAsString(L.Get(-1))
		L.Pop(2)
		if v != lua.LTrue && v != lua.LFalse && v != lua.LNil {
			return s, fmt.Errorf("methods.%s.when: expected a boolean or nil", m.Name)
		}
		if v != lua.LTrue {
			s.Visible = s.Reason != ""
			s.Disabled = s.Visible
			if !s.Visible {
				return s, nil
			}
		} else {
			s.Reason = ""
		}
	}
	if m.checked != nil {
		v, err := evalBlock(L, m.checked, b.self)
		if err != nil {
			return s, err
		}
		s.Checked = lua.LVAsBool(v)
	}

	return s, nil
}

func (b *CustomBlock) Statuses(ctx context.Context) (map[string]BlockStatus, error) {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]BlockStatus{}
	err := b.runLocked(ctx, "actions", 100*time.Millisecond, func(L *lua.LState) error {
		for _, m := range b.def.Methods {
			if m.Title == "" {
				continue
			}
			state, e := b.test(L, m)
			// Failing state callbacks must not blank this or other blocks.
			// Return the callback error if this method is actually invoked.
			if e != nil {
				state = BlockStatus{Visible: true}
			}
			out[m.Name] = state
		}
		return nil
	})
	return out, err
}

func (b *CustomBlock) Call(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	m := b.def.Lookup(name)
	if m == nil || m.run == nil {
		return nil, fmt.Errorf("unknown method %q", name)
	}
	// Methods without an input schema receive an empty table. The
	// built-in menu endpoint consumes its own coordinates before the
	// callback. With a schema, check declared fields and pass through
	// unknown fields so newer clients can extend the call.
	schema := m.Args
	if schema == nil && name != "menu" {
		raw = nil
	} else if object, ok := schema.(map[string]any); ok {
		opts := maps.Clone(object)
		delete(opts, "additionalProperties")
		schema = opts
	}
	args, e := checkedObject(schema, raw)
	if e != nil {
		return nil, proto.Errorf("bad_request", "invalid method arguments: %v", e)
	}
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	var result any
	err := b.runLocked(ctx, name, c.opts.ActionTimeout, func(L *lua.LState) error {
		state, e := b.test(L, m)
		if e != nil {
			return e
		}
		if !state.Visible || state.Disabled {
			if state.Reason != "" {
				return proto.Errorf("conflict", "%s", state.Reason)
			}
			return proto.Errorf("conflict", "action %q does not apply now", name)
		}
		if name == "menu" && b.def.def.RawGetString("menu") != lua.LNil {
			result, e = b.menu(L, m, args)
			return e
		}
		value, e := evalBlock(L, m.run, b.self, ToLua(L, args))
		if e != nil {
			return e
		}
		result, e = ToGo(value)
		return e
	})
	return result, err
}

func (b *CustomBlock) Key(ctx context.Context, key, text string, repeat bool) (bool, error) {
	f := b.def.key
	if f == nil {
		return false, nil
	}
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	var used bool
	e := b.runLocked(ctx, "key", time.Second, func(L *lua.LState) error {
		ev := map[string]any{"key": key}
		if text != "" {
			ev["text"] = text
		}
		if repeat {
			ev["repeat"] = true
		}
		got, e := evalBlock(L, f, b.self, ToLua(L, ev))
		used = got == lua.LTrue
		return e
	})
	return used, e
}

func (b *CustomBlock) Draw(ctx context.Context, w, h int, hints []BlockHint) ([]string, error) {
	c := b.def.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	f := newFrame(w, h)
	if b.def.draw == nil {
		return f.lines, nil
	}
	err := b.runLocked(ctx, "draw", 100*time.Millisecond, func(L *lua.LState) error {
		c.rt.extra.inDraw = true
		defer func() { c.rt.extra.inDraw = false; f.done = true }()
		if hints == nil {
			for _, m := range b.def.Methods {
				if len(m.Keys) > 0 && m.Hint != "" {
					status, e := b.test(L, m)
					if e != nil {
						return e
					}
					if status.Visible && !status.Disabled {
						hints = append(hints, BlockHint{m.Keys[0], m.Hint, m.Priority})
					}
				}
			}
		}
		f.hints = hints
		return L.CallByParam(lua.P{Fn: b.def.draw, Protect: true}, b.self, f.value(L))
	})
	return f.lines, err
}
