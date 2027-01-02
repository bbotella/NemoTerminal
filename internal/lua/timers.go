// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"errors"
	"math"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// A config check only builds this queue. Serve and reload activate it.
// Timer state, including the timer fired callback, is serialized by c.mu.
type configTimers struct {
	active, retired bool
	caller          Caller
	entries         map[*configTimer]struct{}
}

type configTimer struct {
	interval time.Duration
	repeat   bool
	timer    *time.Timer
	run      func() error // with c.mu, may release it on a blocking call
}

func (c *Config) ActivateTimers(caller func(string) Caller) {
	c.activateTimers(caller(c.plugin))
	c.activateModules(caller)
	for _, p := range c.Plugins {
		if p.cfg != nil {
			p.cfg.activateTimers(caller(p.Name))
		}
	}
}

func (c *Config) activateTimers(caller Caller) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timers.active || c.timers.retired || c.closing {
		return
	}
	c.timers.active = true
	c.timers.caller = caller
	for t := range c.timers.entries {
		c.schedule(t)
	}
}

func (c *Config) retireTimers() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers.retired = true
	for t := range c.timers.entries {
		c.stopTimer(t)
	}
}

func (c *Config) stopTimer(t *configTimer) {
	delete(c.timers.entries, t)
	if t.timer != nil {
		t.timer.Stop()
	}
}

func (c *Config) schedule(t *configTimer) {
	t.timer = time.AfterFunc(t.interval, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.timers.entries[t]; !ok || c.closing || c.timers.retired {
			return
		}
		if !t.repeat {
			delete(c.timers.entries, t)
		}
		if err := t.run(); err != nil {
			c.pmu.Lock()
			if len(c.runtimeDiags) < 128 {
				c.runtimeDiags = append(c.runtimeDiags, Diagnostic{Severity: "error", Source: c.Path, Message: "timer: " + err.Error()})
			}
			c.pmu.Unlock()
		}
		if _, ok := c.timers.entries[t]; ok && !c.closing && !c.timers.retired {
			c.schedule(t)
		}
	})
}

func (c *Config) timerHandle(L *lua.LState, secs float64, repeat bool, run func() error) *configTimer {
	if secs < 0 || math.IsNaN(secs) || secs > 1e9 || (repeat && secs == 0) {
		L.RaiseError("invalid timer interval")
	}
	if len(c.timers.entries) >= maxTimers {
		L.RaiseError("limit of %d timers reached", maxTimers)
	}
	if c.timers.entries == nil {
		c.timers.entries = make(map[*configTimer]struct{})
	}
	t := &configTimer{interval: time.Duration(secs * 1e9), repeat: repeat, run: run}
	if repeat {
		t.interval = max(time.Millisecond, t.interval)
	}
	if !c.timers.retired && !c.closing {
		c.timers.entries[t] = struct{}{}
		if c.timers.active {
			c.schedule(t)
		}
	}
	ud := L.NewUserData()
	ud.Value = t
	methods := L.NewTable()
	methods.RawSetString("cancel", L.NewFunction(func(*lua.LState) int { c.stopTimer(t); return 0 }))
	methods.RawSetString("active", L.NewFunction(func(L *lua.LState) int { _, ok := c.timers.entries[t]; L.Push(lua.LBool(ok)); return 1 }))
	mt := L.NewTable()
	mt.RawSetString("__index", methods)
	L.SetMetatable(ud, mt)
	L.Push(ud)
	return t
}

func (r *runtime) configTimer(L *lua.LState, repeat bool) int {
	if r.extra.inDraw {
		L.RaiseError("timers cannot be scheduled while drawing")
	}
	secs, fn := float64(L.CheckNumber(1)), L.CheckFunction(2)
	c := r.cfg
	c.timerHandle(L, secs, repeat, func() error {
		act := ActionContext{Origin: "timer"}
		return c.callbackLocked(context.Background(), "timer", c.opts.ActionTimeout, c.timers.caller, act, func(th *lua.LState) error {
			return th.CallByParam(lua.P{Fn: fn, Protect: true}, act.table(th))
		})
	})
	return 1
}

// callbackLocked runs a separate coroutine under the same cooperative
// scheduling rules as actions. A callback that yields for I/O is still
// accounted for by Close. Never use th after fn has returned.
func (c *Config) callbackLocked(ctx context.Context, name string, timeout time.Duration, caller Caller, act ActionContext, fn func(*lua.LState) error) error {
	if c.L == nil || c.closing {
		return errors.New("configuration is closed")
	}
	ctx, done := c.startRun(ctx, timeout)
	defer done()
	r := c.rt
	th, _ := c.L.NewThread()
	th.SetContext(ctx)
	r.extra.profile.attach(th)
	var queue []ClientAction
	r.loadRun(runState{ctx: ctx, caller: caller, actx: act, queue: &queue, current: th})
	r.active = true
	defer func() { r.active = false; r.loadRun(runState{current: c.L}) }()
	defer r.recordCallback(name, time.Now())
	return fn(th)
}
