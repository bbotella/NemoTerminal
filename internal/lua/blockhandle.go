// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"encoding/json"
	"fmt"
	"regexp"

	lua "github.com/yuin/gopher-lua"
)

// Block handles: rex.block([target[, creator]]) (LUA-BLOCK-001..004).

// blockHandle is the value behind a handle: the block it stands for, the
// session that holds it and, when given, the kind of block it must be.
type blockHandle struct {
	id        string
	sessionID string
	creator   string
}

// handleOf returns the handle v holds, or nil.
func handleOf(v lua.LValue) *blockHandle {
	if ud, ok := v.(*lua.LUserData); ok {
		if h, ok := ud.Value.(*blockHandle); ok {
			return h
		}
	}
	return nil
}

// fullBlockID matches a block's full ID, which rex.block takes without a
// lookup of its own.
var fullBlockID = regexp.MustCompile(`^block:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// installBlock makes rex.block callable; rex.block.call stays a field.
func (r *runtime) installBlock(block *lua.LTable) {
	L := r.L
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		L.Remove(1) // rex.block itself
		return r.blockHandleFn(L)
	}))
	L.SetMetatable(block, mt)
	r.handleMT = r.newHandleMeta()
}

// newHandle wraps h in a userdata with the handle metatable.
func (r *runtime) newHandle(L *lua.LState, h *blockHandle) *lua.LUserData {
	ud := L.NewUserData()
	ud.Value = h
	L.SetMetatable(ud, r.handleMT)
	return ud
}

// blockHandleFn implements rex.block([target[, creator]]).
func (r *runtime) blockHandleFn(L *lua.LState) int {
	if r.kind == kindConfig && r.loading {
		msg := "the configuration file cannot look up a block while it loads: there is no client in scope"
		r.diag("warning", "rex.block: "+msg)
		L.Push(lua.LNil)
		L.Push(lua.LString(msg))
		return 2
	}
	var creator, session string
	switch c := L.Get(2).(type) {
	case *lua.LNilType:
	case lua.LString:
		creator = string(c)
	case *lua.LTable:
		c.ForEach(func(k, v lua.LValue) {
			val, ok := v.(lua.LString)
			if !ok {
				L.ArgError(2, "rex.block options must be strings")
			}
			switch k.String() {
			case "type":
				creator = string(val)
			case "session":
				session = string(val)
			default:
				L.ArgError(2, fmt.Sprintf("unknown option %q, expected session or type", k.String()))
			}
		})
	default:
		L.RaiseError("rex.block: the creator must be a string, got %s", typeName(c))
	}
	target := L.Get(1)
	if h := handleOf(target); h != nil {
		cp := *h
		if creator != "" {
			cp.creator = creator
		}
		L.Push(r.newHandle(L, &cp))
		return 1
	}
	switch t := target.(type) {
	case *lua.LNilType:
		id := r.blockID()
		if id == "" {
			L.RaiseError("rex.block: there is no current block")
		}
		L.Push(r.newHandle(L, &blockHandle{id: id, sessionID: r.sessionID(), creator: creator}))
		return 1
	case lua.LString:
		h, msg := r.lookupBlock(L, string(t), session)
		if h == nil {
			L.Push(lua.LNil)
			L.Push(lua.LString(msg))
			return 2
		}
		h.creator = creator
		L.Push(r.newHandle(L, h))
		return 1
	default:
		L.RaiseError("rex.block: expected a block ID, a label or a handle, got %s", typeName(target))
	}
	return 0
}

// lookupBlock resolves a target the way -b does, within the session the
// code works on (when there is one). A full ID is taken as it is; it is
// looked up only to learn its session, and keeps the current session when
// the server does not know it.
func (r *runtime) lookupBlock(L *lua.LState, q, session string) (*blockHandle, string) {
	c := r.apiCaller()
	if c == nil {
		return nil, "rex.block: there is no server to look the block up on"
	}
	full := fullBlockID.MatchString(q)
	req := map[string]any{"kinds": []string{"block"}, "queries": []string{q}}
	if session == "" {
		session = r.sessionID()
	}
	if session != "" && !full {
		req["scope"] = map[string]any{"session": session}
	}
	raw, err := r.callRaw(c, "target.resolve", req)
	if err != nil {
		if full {
			return &blockHandle{id: q, sessionID: r.sessionID()}, ""
		}
		return nil, err.Error()
	}
	var out struct {
		Results []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
			Target struct {
				SessionID string `json:"session_id"`
				BlockID   string `json:"block_id"`
			} `json:"target"`
		} `json:"results"`
	}
	_ = json.Unmarshal(raw, &out)
	if len(out.Results) == 1 && out.Results[0].Status == "resolved" && out.Results[0].Target.BlockID != "" {
		t := out.Results[0].Target
		return &blockHandle{id: t.BlockID, sessionID: t.SessionID}, ""
	}
	if full {
		return &blockHandle{id: q, sessionID: r.sessionID()}, ""
	}
	status, reason := "not found", ""
	if len(out.Results) == 1 {
		if out.Results[0].Status == "ambiguous" {
			status = "is ambiguous"
		}
		reason = out.Results[0].Reason
	}
	if status == "not found" {
		return nil, fmt.Sprintf("no block matches %q", q)
	}
	msg := fmt.Sprintf("block target %q %s", q, status)
	if reason != "" {
		msg += ": " + reason
	}
	return nil, msg
}

// newHandleMeta builds the metatable shared by every handle of the state:
// b.id and b.session_id, the methods close, event and call, and any other
// name as a block method. Methods must be called with a colon.
func (r *runtime) newHandleMeta() *lua.LTable {
	L := r.L
	mt := L.NewTable()
	method := func(name string, f func(L *lua.LState, h *blockHandle) int) *lua.LFunction {
		return L.NewFunction(func(L *lua.LState) int {
			h := handleOf(L.Get(1))
			if h == nil {
				L.RaiseError("b.%s: call it with a colon (b:%s(...))", name, name)
			}
			return f(L, h)
		})
	}
	mt.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		h := handleOf(L.Get(1))
		key, ok := L.Get(2).(lua.LString)
		if h == nil || !ok {
			L.Push(lua.LNil)
			return 1
		}
		switch k := string(key); k {
		case "id":
			L.Push(lua.LString(h.id))
		case "session_id":
			if h.sessionID == "" {
				L.Push(lua.LNil)
			} else {
				L.Push(lua.LString(h.sessionID))
			}
		case "close":
			L.Push(method(k, r.handleClose))
		case "event":
			L.Push(method(k, r.handleEvent))
		case "call":
			L.Push(method(k, func(L *lua.LState, h *blockHandle) int {
				return r.handleMethod(L, h, L.CheckString(2), L.Get(3))
			}))
		default:
			L.Push(method(k, func(L *lua.LState, h *blockHandle) int {
				return r.handleMethod(L, h, k, L.Get(2))
			}))
		}
		return 1
	}))
	mt.RawSetString("__newindex", L.NewFunction(func(L *lua.LState) int {
		L.RaiseError("a block handle cannot be changed")
		return 0
	}))
	mt.RawSetString("__tostring", L.NewFunction(func(L *lua.LState) int {
		if h := handleOf(L.Get(1)); h != nil {
			L.Push(lua.LString(h.id))
			return 1
		}
		L.Push(lua.LString("block handle"))
		return 1
	}))
	mt.RawSetString("__eq", L.NewFunction(func(L *lua.LState) int {
		a, b := handleOf(L.Get(1)), handleOf(L.Get(2))
		L.Push(lua.LBool(a != nil && b != nil && a.id == b.id))
		return 1
	}))
	return mt
}

// handleCall makes one API call for a handle, returning the result or nil
// and a message, as rex.block.call does.
func (r *runtime) handleCall(L *lua.LState, fn, method string, payload *lua.LTable) int {
	c := r.apiCaller()
	if c == nil {
		return r.noClient(fn, method)
	}
	v, err := r.callAPI(L, c, method, payload)
	return pushResult(L, v, err)
}

// handleMethod calls the block's method name: CREATOR.NAME when the handle
// names a kind of block, so the server refuses another kind, and
// block.method otherwise.
func (r *runtime) handleMethod(L *lua.LState, h *blockHandle, name string, args lua.LValue) int {
	if args == lua.LNil {
		args = L.NewTable()
	}
	payload := L.NewTable()
	payload.RawSetString("args", args)
	if h.sessionID != "" {
		payload.RawSetString("session_id", lua.LString(h.sessionID))
	}
	payload.RawSetString("block_id", lua.LString(h.id))
	if h.creator != "" {
		return r.handleCall(L, "b:"+name, h.creator+"."+name, payload)
	}
	payload.RawSetString("method", lua.LString(name))
	return r.handleCall(L, "b:"+name, "block.method", payload)
}

// handleClose sends block.close for the handle's block.
func (r *runtime) handleClose(L *lua.LState, h *blockHandle) int {
	if h.creator != "" {
		if n, msg := r.checkCreator(L, h); n != 0 {
			L.Push(lua.LNil)
			L.Push(lua.LString(msg))
			return n
		}
	}
	payload := L.NewTable()
	if args, ok := L.Get(2).(*lua.LTable); ok {
		args.ForEach(func(k, v lua.LValue) { payload.RawSet(k, v) })
	}
	r.setIDs(payload, h)
	return r.handleCall(L, "b:close", "block.close", payload)
}

// handleEvent sends block.event and returns true when it was delivered.
func (r *runtime) handleEvent(L *lua.LState, h *blockHandle) int {
	if h.creator != "" {
		if n, msg := r.checkCreator(L, h); n != 0 {
			L.Push(lua.LNil)
			L.Push(lua.LString(msg))
			return n
		}
	}
	payload := L.NewTable()
	r.setIDs(payload, h)
	payload.RawSetString("event", L.Get(2))
	if n := r.handleCall(L, "b:event", "block.event", payload); n != 1 {
		return n
	}
	L.Pop(1)
	L.Push(lua.LTrue)
	return 1
}

func (r *runtime) setIDs(t *lua.LTable, h *blockHandle) {
	if h.sessionID != "" {
		t.RawSetString("session_id", lua.LString(h.sessionID))
	}
	t.RawSetString("block_id", lua.LString(h.id))
}

// checkCreator makes sure the handle's block is of the kind the handle
// names, for close and event, which have no CREATOR.METHOD form. It returns
// 2 and a message when it is not (or cannot be told), 0 when it is.
func (r *runtime) checkCreator(L *lua.LState, h *blockHandle) (int, string) {
	c := r.apiCaller()
	if c == nil {
		return 2, "there is no server to ask"
	}
	args := map[string]any{"block_id": h.id}
	if h.sessionID != "" {
		args["session_id"] = h.sessionID
	}
	raw, err := r.callRaw(c, "session.describe_block", args)
	if err != nil {
		return 2, err.Error()
	}
	var d struct {
		Block struct {
			Creator string `json:"creator_name"`
		} `json:"block"`
	}
	_ = json.Unmarshal(raw, &d)
	if d.Block.Creator != h.creator {
		return 2, fmt.Sprintf("block %s is a %s block, not a %s block", h.id, d.Block.Creator, h.creator)
	}
	return 0, ""
}

// handleSession returns the session of a handle given as args.block_id, so
// that a call without session_id goes to the handle's session.
func handleSession(args lua.LValue) string {
	t, ok := args.(*lua.LTable)
	if !ok || t.RawGetString("session_id") != lua.LNil {
		return ""
	}
	if h := handleOf(t.RawGetString("block_id")); h != nil {
		return h.sessionID
	}
	return ""
}
