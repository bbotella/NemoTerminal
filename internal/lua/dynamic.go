// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	lua "github.com/yuin/gopher-lua"
)

// proxyCall resolves methods on the peer, including methods newer than
// this CLI. Only an unknown method needs a second round trip for hints.
func (r *runtime) proxyCall(L *lua.LState, c Caller, scope, name string, args *lua.LTable) int {
	method := scope + "." + name
	v, err := r.callAPI(L, c, method, args)
	var pe *proto.Error
	if !errors.As(err, &pe) || pe.Code != "method_not_found" {
		return pushResult(L, v, err)
	}
	if hint := r.nearestMethod(c, scope, name); hint != "" {
		L.RaiseError("%s: no such method. Did you mean %s?", method, hint)
	}
	L.RaiseError("%s: no such method", method)
	return 0
}

func (r *runtime) nearestMethod(c Caller, scope, name string) string {
	// The name comes from the Lua source. Bound work independently of its length.
	if len(name) > 128 {
		return ""
	}
	raw, err := r.callRaw(c, "help.all", nil)
	if err != nil {
		return ""
	}
	var catalog struct {
		Methods []struct {
			Name  string
			Input struct{ Properties map[string]json.RawMessage } `json:"input_schema"`
		}
	}
	if json.Unmarshal(raw, &catalog) != nil {
		return ""
	}
	best, distance := "", 3
	for _, m := range catalog.Methods {
		other, ok := strings.CutPrefix(m.Name, scope+".")
		if !ok || len(m.Input.Properties[scope+"_id"]) == 0 || len(other) > len(name)+2 || len(other) < len(name)-2 {
			continue
		}
		if d := methodDistance(name, other); d < distance {
			best, distance = other, d
		}
	}
	return best
}

// Method identifiers in the control API are ASCII.
func methodDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 0; i < len(a); i++ {
		diagonal := row[0]
		row[0] = i + 1
		for j := 1; j < len(row); j++ {
			cost := 0
			if a[i] != b[j-1] {
				cost = 1
			}
			diagonal, row[j] = row[j], min(diagonal+cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}

// Preserve the interpreter's existing date formats and *t results. In
// gopher-lua 1.1.2 the %a directive produces a constant literal "mon".
func installDate(L *lua.LState) {
	os, ok := L.GetGlobal("os").(*lua.LTable)
	if !ok {
		return
	}
	date := os.RawGetString("date")
	if date != lua.LNil {
		os.RawSetString("date", L.NewFunction(func(L *lua.LState) int {
			format := L.OptString(1, "%c")
			ts := L.OptInt64(2, time.Now().Unix())
			if strings.Contains(format, "%a") {
				t := time.Unix(ts, 0)
				if strings.HasPrefix(format, "!") {
					t = t.UTC()
				}
				format = strings.NewReplacer("%%", "%%", "%a", t.Format("Mon")).Replace(format)
			}
			L.Push(date)
			L.Push(lua.LString(format))
			L.Push(lua.LNumber(ts))
			L.Call(2, 1)
			return 1
		}))
	}
	if os.RawGetString("difftime") != lua.LNil {
		os.RawSetString("difftime", L.NewFunction(func(L *lua.LState) int {
			L.Push(lua.LNumber(L.CheckInt64(1)) - lua.LNumber(L.OptInt64(2, 0)))
			return 1
		}))
	}
}
