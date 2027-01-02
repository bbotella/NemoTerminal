// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package lua hosts nemo's Lua 5.1 environment (gopher-lua): the init.lua
// configuration loaded by the server (spec/features/012-config-lua) and the
// scripts run by "nemo do" (spec/features/015-lua-scripts). Both see a
// global table named "rex", also reachable as "nemo".
//
// The package talks to a server only through the Caller interface, so it
// imports no server package (ARCH-BOUNDARY-001); the server provides an
// in-process Caller and scripts use a clientcore connection.
package lua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

// Caller calls a control API method and returns its raw result.
type Caller interface {
	Call(ctx context.Context, method string, payload any) (json.RawMessage, error)
}

// ConnCaller adapts a clientcore connection to Caller. Failed calls read
// `stream response "control-N" failed: MESSAGE (status=S code=C)`, as the
// reference CLI reports them (LUA-CALL-002). N counts every call made through
// this caller, starting after Offset.
type ConnCaller struct {
	Conn   *clientcore.Conn
	Offset int
	n      int
}

// Call implements Caller.
func (c *ConnCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	c.n++
	raw, err := c.Conn.CallRaw(ctx, method, payload)
	if err != nil {
		return nil, fmt.Errorf("stream response %q failed: %w", fmt.Sprintf("control-%d", c.Offset+c.n), err)
	}
	return raw, nil
}

// Context fields of an action run or handler call (LUA-ACTION-001).
type ActionContext struct {
	SessionID string
	BlockID   string
	ClientID  string
	Origin    string
	Server    string
}

func (a ActionContext) table(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	set := func(k, v string) {
		if v != "" {
			t.RawSetString(k, lua.LString(v))
		}
	}
	set("session_id", a.SessionID)
	set("block_id", a.BlockID)
	set("client_id", a.ClientID)
	set("origin", a.Origin)
	set("server", a.Server)
	return t
}

// ClientAction is an action queued for the invoking client
// (rex.client.queue).
type ClientAction struct {
	Action string `json:"action"`
	Args   any    `json:"args,omitempty"`
}

// Diagnostic is one problem found while loading or checking a config.
type Diagnostic struct {
	Severity string `json:"severity"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
	Mode     string `json:"mode,omitempty"`
	Action   string `json:"action,omitempty"`
	Key      string `json:"key,omitempty"`
}

// String formats a diagnostic as the CLI prints it:
// "error init.lua:3: message".
func (d Diagnostic) String() string {
	if d.Source == "" {
		return d.Severity + ": " + d.Message
	}
	return d.Severity + " " + d.Source + ": " + d.Message
}

// maxRepBytes bounds one string.rep result, so a stray count cannot make
// the process allocate without limit.
const maxRepBytes = 64 << 20

// newState creates a Lua 5.1 state with the standard library, minus
// io.popen and os.execute (LUA-SEC-001). dir, when set, is where require
// looks for modules. In a server state (config) os.exit and os.setenv are
// refused too: the first would end the server and every pane with it, the
// second would change the environment of every pane started later
// (LUA-SEC-002). string.rep results are capped at maxRepBytes everywhere.
func newState(dir string, stdout io.Writer, server bool) *lua.LState {
	L := lua.NewState()
	disabled := func(name string) lua.LGFunction {
		return func(L *lua.LState) int {
			L.RaiseError("%s is not available in nemo: use rex.exec{ \"git\", \"status\" }, which takes an argv table and returns stdout, stderr and the exit code", name)
			return 0
		}
	}
	if io, ok := L.GetGlobal("io").(*lua.LTable); ok {
		io.RawSetString("popen", L.NewFunction(disabled("io.popen")))
	}
	if os, ok := L.GetGlobal("os").(*lua.LTable); ok {
		os.RawSetString("execute", L.NewFunction(disabled("os.execute")))
		if server {
			for _, name := range []string{"exit", "setenv"} {
				msg := "os." + name + " is not available in the server's config: it would affect every pane"
				os.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
					L.RaiseError("%s", msg)
					return 0
				}))
			}
		}
	}
	if str, ok := L.GetGlobal("string").(*lua.LTable); ok {
		rep := str.RawGetString("rep")
		str.RawSetString("rep", L.NewFunction(func(L *lua.LState) int {
			s, n := L.CheckString(1), L.CheckInt64(2)
			if n > 0 && int64(len(s))*n > maxRepBytes {
				L.RaiseError("string.rep: result over %d bytes", maxRepBytes)
			}
			L.Push(rep)
			L.Push(lua.LString(s))
			L.Push(lua.LNumber(n))
			L.Call(2, 1)
			return 1
		}))
	}
	if dir != "" {
		if pkg, ok := L.GetGlobal("package").(*lua.LTable); ok {
			pkg.RawSetString("path", lua.LString(filepath.Join(dir, "?.lua")+";"+filepath.Join(dir, "?", "init.lua")))
		}
	}
	if stdout != nil {
		L.SetGlobal("print", L.NewFunction(func(L *lua.LState) int {
			var parts []string
			for i := 1; i <= L.GetTop(); i++ {
				parts = append(parts, L.ToStringMeta(L.Get(i)).String())
			}
			fmt.Fprintln(stdout, strings.Join(parts, "\t"))
			return 0
		}))
	}
	return L
}

// luaErrorMessage extracts the message of a Lua error.
func luaErrorMessage(err error) string {
	var ae *lua.ApiError
	if errors.As(err, &ae) {
		if ae.Object != nil && ae.Object != lua.LNil {
			return strings.TrimRight(ae.Object.String(), "\n")
		}
	}
	return err.Error()
}

// relativize rewrites "DIR/file.lua:N" sources and messages so that they
// name files relative to the config directory, as diagnostics do.
func relativize(dir, s string) string {
	if dir == "" {
		return s
	}
	return strings.ReplaceAll(s, strings.TrimSuffix(dir, "/")+"/", "")
}

// pushResult returns (value) or (nil, message) to Lua, the convention of
// API calls (LUA-CALL-001).
func pushResult(L *lua.LState, v lua.LValue, err error) int {
	if err != nil {
		L.Push(lua.LNil)
		L.Push(lua.LString(err.Error()))
		return 2
	}
	L.Push(v)
	return 1
}

// withField returns a copy of args (a table or nil) with key set to value
// unless it is already set.
func withField(L *lua.LState, args lua.LValue, key, value string) *lua.LTable {
	t := L.NewTable()
	if src, ok := args.(*lua.LTable); ok {
		src.ForEach(func(k, v lua.LValue) { t.RawSet(k, v) })
	}
	if value != "" && t.RawGetString(key) == lua.LNil {
		t.RawSetString(key, lua.LString(value))
	}
	return t
}

// ---- builders shared by config and scripts -----------------------------

// layoutTable builds rex.layout (LUA-LAYOUT-001).
func layoutTable(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	t.RawSetString("block", L.NewFunction(func(L *lua.LState) int {
		spec := L.OptTable(1, L.NewTable())
		b := L.NewTable()
		spec.ForEach(func(k, v lua.LValue) { b.RawSet(k, v) })
		out := L.NewTable()
		out.RawSetString("block", b)
		L.Push(out)
		return 1
	}))
	split := func(dir string) lua.LGFunction {
		return func(L *lua.LState) int {
			ratio := L.CheckNumber(1)
			a, b := L.CheckTable(2), L.CheckTable(3)
			s := L.NewTable()
			s.RawSetString("direction", lua.LString(dir))
			s.RawSetString("ratio", ratio)
			s.RawSetString("before", a)
			s.RawSetString("after", b)
			out := L.NewTable()
			out.RawSetString("split", s)
			L.Push(out)
			return 1
		}
	}
	t.RawSetString("horizontal", L.NewFunction(split("horizontal")))
	t.RawSetString("vertical", L.NewFunction(split("vertical")))
	return t
}

// jsonTable builds rex.json (LUA-JSON-001).
type jsonNull struct{}

func jsonTable(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	null := L.NewUserData()
	null.Value = jsonNull{}
	t.RawSetString("null", null)
	t.RawSetString("array", L.NewFunction(func(L *lua.LState) int {
		a := L.OptTable(1, L.NewTable())
		mt := L.NewTable()
		if old, ok := a.Metatable.(*lua.LTable); ok {
			old.ForEach(func(k, v lua.LValue) { mt.RawSet(k, v) })
		}
		mt.RawSetString("__nemo_array", lua.LTrue)
		L.SetMetatable(a, mt)
		L.Push(a)
		return 1
	}))
	t.RawSetString("encode", L.NewFunction(func(L *lua.LState) int {
		v := L.CheckAny(1)
		indent := false
		if opts, ok := L.Get(2).(*lua.LTable); ok {
			indent = lua.LVAsBool(opts.RawGetString("indent"))
		}
		b, err := EncodeJSON(v, indent)
		if err != nil {
			L.RaiseError("rex.json.encode: %v", err)
		}
		L.Push(lua.LString(b))
		return 1
	}))
	t.RawSetString("decode", L.NewFunction(func(L *lua.LState) int {
		s := L.CheckString(1)
		var v any
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil || !json.Valid([]byte(s)) {
			return pushResult(L, lua.LNil, fmt.Errorf("rex.json.decode: text is not valid JSON"))
		}
		if opts, ok := L.Get(2).(*lua.LTable); ok && lua.LVAsBool(opts.RawGetString("keep_null")) {
			var keep func(any) lua.LValue
			keep = func(x any) lua.LValue {
				switch x := x.(type) {
				case nil:
					return null
				case []any:
					a := L.NewTable()
					for _, item := range x {
						a.Append(keep(item))
					}
					return a
				case map[string]any:
					a := L.NewTable()
					for k, item := range x {
						a.RawSetString(k, keep(item))
					}
					return a
				default:
					return ToLua(L, x)
				}
			}
			L.Push(keep(v))
		} else {
			L.Push(ToLua(L, v))
		}
		return 1
	}))
	return t
}

// matchTable builds rex.match, the matchers of resume rules. Each matcher
// is a table that may be called with an options table (CFG-MATCH-001).
func matchTable(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	mk := func(name string, callable bool) *lua.LTable {
		m := L.NewTable()
		m.RawSetString("match", lua.LString(name))
		if callable {
			mt := L.NewTable()
			mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
				opts, ok := L.Get(2).(*lua.LTable)
				if L.GetTop() >= 2 && !ok {
					L.RaiseError("rex.match.%s: the only argument allowed is an options table, e.g. { prefix = \"T-\" }", name)
				}
				out := L.NewTable()
				out.RawSetString("match", lua.LString(name))
				if ok {
					opts.ForEach(func(k, v lua.LValue) { out.RawSet(k, v) })
				}
				L.Push(out)
				return 1
			}))
			L.SetMetatable(m, mt)
		}
		return m
	}
	t.RawSetString("uuid", mk("uuid", true))
	t.RawSetString("id", mk("id", true))
	t.RawSetString("name", mk("name", true))
	t.RawSetString("any", mk("any", false))
	t.RawSetString("under", L.NewFunction(func(L *lua.LState) int {
		out := L.NewTable()
		out.RawSetString("match", lua.LString("under"))
		out.RawSetString("dir", lua.LString(L.CheckString(1)))
		L.Push(out)
		return 1
	}))
	return t
}

// proxyTable returns a table whose every field is a function calling
// prefix+name through call (rex.session.*, rex.client.*).
func proxyTable(L *lua.LState, call func(L *lua.LState, name string) int) *lua.LTable {
	t := L.NewTable()
	mt := L.NewTable()
	mt.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(2)
		L.Push(L.NewFunction(func(L *lua.LState) int { return call(L, name) }))
		return 1
	}))
	L.SetMetatable(t, mt)
	return t
}
