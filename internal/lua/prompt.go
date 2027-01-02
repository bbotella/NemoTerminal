// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"

	"time"

	lua "github.com/yuin/gopher-lua"
)

// Prompter is an optional capability of a server action caller. A
// plain script or a local config check has no connected app.
type Prompter interface {
	Prompt(context.Context, map[string]any, time.Duration) (any, string, string)
}

func (r *runtime) ask(L *lua.LState, kind string) int {
	fail := func(why string) int { L.Push(lua.LNil); L.Push(lua.LString(why)); return 2 }
	if r.kind == kindScript {
		return fail("unsupported")
	}
	if r.loading {
		r.diag("warning", "rex.ui: prompts can only be shown from an action")
		return fail("failed")
	}
	if r.depth > 0 || r.extra.inDraw || r.actx.Origin == "timer" {
		L.RaiseError("rex.ui.%s: expected a direct call from an action", kind)
	}
	opt := L.CheckTable(1)
	if stringField(opt, "title") == "" {
		L.RaiseError("rex.ui.%s: title is required", kind)
	}
	g, e := ToGo(opt)
	if e != nil {
		L.RaiseError("rex.ui.%s: %v", kind, e)
	}
	p, ok := g.(map[string]any)
	if !ok {
		L.RaiseError("rex.ui.%s: invalid options", kind)
	}
	p["kind"] = kind
	timeout := 5 * time.Minute
	if v := opt.RawGetString("timeout"); v != lua.LNil {
		n, ok := v.(lua.LNumber)
		if !ok || n <= 0 || n != n {
			L.RaiseError("rex.ui.%s: invalid timeout", kind)
		}
		timeout = max(time.Millisecond, time.Duration(min(float64(n), 3600)*1e9))
		delete(p, "timeout")
	}
	if kind == "pick" {
		items, _ := p["items"].([]any)
		if len(items) == 0 || len(items) > 2000 {
			L.RaiseError("rex.ui.pick: expected 1 to 2000 items")
		}
		seen := map[string]bool{}
		for i, v := range items {
			if s, ok := v.(string); ok {
				items[i] = map[string]any{"title": s, "id": s}
			}
			it, _ := items[i].(map[string]any)
			id, _ := it["id"].(string)
			title, _ := it["title"].(string)
			if id == "" || title == "" || seen[id] {
				L.RaiseError("rex.ui.pick: invalid or duplicate item at %d", i+1)
			}
			seen[id] = true
		}
		if p["multiple"] == true && p["allow_other"] == true {
			L.RaiseError("rex.ui.pick: multiple and allow_other cannot be combined")
		}
	}
	data, e := MarshalJSON(p, false)
	if e != nil || len(data) > 512<<10 {
		L.RaiseError("rex.ui: question is too large")
	}
	prompter, ok := r.caller.(Prompter)
	if !ok {
		return fail("no_client")
	}
	ctx := r.context()
	var result any
	var why, detail string
	r.unlocked(func() {
		defer pauseForAnswer(ctx)()
		result, why, detail = prompter.Prompt(ctx, p, timeout)
	})
	if why != "" {
		fail(why)
		if detail != "" {
			L.Push(lua.LString(detail))
			return 3
		}
		return 2
	}
	if result == nil {
		return fail("cancelled")
	}
	L.Push(ToLua(L, result))
	return 1
}
