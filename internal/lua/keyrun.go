// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"fmt"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

// KeyFunctionTimeout bounds one function binding's run (KEY-FN-003).
const KeyFunctionTimeout = 5 * time.Second

// NormalizeKey canonicalises one key of binding notation, without
// sequences or modes: "Ctrl+B" → "ctrl+b".
func NormalizeKey(s string) (string, error) { return normalizeKey(s) }

// KeyRequest is a key handed to the config's function bindings
// (client.key, KEY-FN-001).
type KeyRequest struct {
	Key    clientcore.KeyEvent
	Prefix []string // canonical keys pressed before Key, for a sequence
	Ctx    ActionContext
	Caller Caller
}

// HasKeyFunctions reports whether any function is bound outside modes.
func (c *Config) HasKeyFunctions() bool {
	for _, b := range c.Bindings {
		if b.Fn != nil {
			return true
		}
	}
	return false
}

// RunKeyFunctions offers a key to the functions bound to exactly prefix
// followed by the key, newest binding first, until one returns true
// (KEY-FN-001, KEY-FN-002). It reports whether one did. A Lua error, or a
// function running longer than KeyFunctionTimeout, is an error.
func (c *Config) RunKeyFunctions(ctx context.Context, req KeyRequest) (bool, error) {
	if req.Key.Action != "press" && req.Key.Action != "repeat" {
		return false, nil
	}
	names := clientcore.KeyNames(req.Key)
	var fns []*Binding
	for i := len(c.Bindings) - 1; i >= 0; i-- {
		b := c.Bindings[i]
		if b.Fn == nil || b.Key.Mode != "" || len(b.Key.Keys) != len(req.Prefix)+1 {
			continue
		}
		if !names.Has(b.Key.Keys[len(req.Prefix)]) || !equalKeys(b.Key.Keys[:len(req.Prefix)], req.Prefix) {
			continue
		}
		fns = append(fns, b)
	}
	if len(fns) == 0 {
		return false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.L == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, KeyFunctionTimeout)
	defer cancel()
	// Like an action run (LUA-ACTION-005): a coroutine of its own, and the
	// state is let go while a function waits.
	th, _ := c.L.NewThread()
	th.SetContext(ctx)
	r := c.rt
	var queue []ClientAction
	r.loadRun(runState{ctx: ctx, caller: req.Caller, actx: req.Ctx, queue: &queue, current: c.L})
	r.active = true
	defer func() {
		r.active = false
		r.loadRun(runState{current: c.L})
	}()
	for _, b := range fns {
		L := th
		L.Push(b.Fn)
		L.Push(req.Ctx.table(L))
		L.Push(keyEventTable(L, req, names))
		if err := L.PCall(2, 1, nil); err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return false, fmt.Errorf("%s: the function bound to the key ran longer than %v", b.Source, KeyFunctionTimeout)
			}
			return false, fmt.Errorf("%s", luaErrorMessage(err))
		}
		v := L.Get(-1)
		L.Pop(1)
		if v == lua.LTrue {
			return true, nil
		}
	}
	return false, nil
}

// keyEventTable is the ev a function binding receives (KEY-FN-002).
func keyEventTable(L *lua.LState, req KeyRequest, names clientcore.Names) *lua.LTable {
	k := req.Key
	payload := L.NewTable()
	ev := L.NewTable()
	for _, t := range []*lua.LTable{payload, ev} {
		t.RawSetString("key", lua.LString(k.Key))
		t.RawSetString("mods", lua.LString(clientcore.NormalizeMods(k.Mods)))
		t.RawSetString("consumed_mods", lua.LString(clientcore.NormalizeMods(k.ConsumedMods)))
		t.RawSetString("text", lua.LString(k.Text))
		t.RawSetString("unshifted_codepoint", lua.LNumber(k.UnshiftedCodepoint))
		t.RawSetString("composing", lua.LBool(k.Composing))
		t.RawSetString("action", lua.LString(k.Action))
	}
	ev.RawSetString("type", lua.LString("key"))
	ev.RawSetString("source", lua.LString("input"))
	ev.RawSetString("payload", payload)
	if req.Ctx.SessionID != "" {
		ev.RawSetString("session_id", lua.LString(req.Ctx.SessionID))
	}
	if req.Ctx.BlockID != "" {
		ev.RawSetString("block_id", lua.LString(req.Ctx.BlockID))
	}
	ev.RawSetString("keybinding", lua.LString(names.Logical))
	if names.Physical != "" {
		ev.RawSetString("physical_keybinding", lua.LString(names.Physical))
	}
	if len(req.Prefix) > 0 {
		p := L.NewTable()
		for _, k := range req.Prefix {
			p.Append(lua.LString(k))
		}
		ev.RawSetString("prefix", p)
	}
	return ev
}
