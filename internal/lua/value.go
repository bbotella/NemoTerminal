// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	lua "github.com/yuin/gopher-lua"
)

// Lua/JSON conversion follows LUA-JSON-001. Only a table keyed 1..n with
// n ≥ 1 and no other keys turns into an array; every other table, the
// empty table too, turns into an object. JSON null maps to nil, and null
// array elements are discarded.

// ToGo converts a Lua value to a JSON-ready Go value.
func ToGo(v lua.LValue) (any, error) {
	return toGo(v, map[*lua.LTable]bool{})
}

func toGo(v lua.LValue, seen map[*lua.LTable]bool) (any, error) {
	switch x := v.(type) {
	case *lua.LNilType:
		return nil, nil
	case lua.LBool:
		return bool(x), nil
	case lua.LNumber:
		f := float64(x)
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, fmt.Errorf("cannot encode number %v as JSON", f)
		}
		return json.Number(formatNumber(f)), nil
	case lua.LString:
		return string(x), nil
	case *lua.LUserData:
		if _, ok := x.Value.(jsonNull); ok {
			return nil, nil
		}
		if h := handleOf(x); h != nil {
			return h.id, nil // a block handle stands for its ID (LUA-BLOCK-003)
		}
	case *lua.LTable:
		if seen[x] {
			return nil, fmt.Errorf("cannot encode a table that contains itself")
		}
		seen[x] = true
		defer delete(seen, x)
		if w := weakOf(x); w != nil {
			x = w.snapshot()
		}
		n := 0
		isArray := true
		count := 0
		x.ForEach(func(k, _ lua.LValue) {
			count++
			if num, ok := k.(lua.LNumber); ok && float64(num) == math.Trunc(float64(num)) && num >= 1 {
				if int(num) > n {
					n = int(num)
				}
				return
			}
			isArray = false
		})
		if count == 0 {
			if mt, ok := x.Metatable.(*lua.LTable); ok && mt.RawGetString("__nemo_array") == lua.LTrue {
				return []any{}, nil
			}
		}
		if isArray && count > 0 && n == count {
			out := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				e, err := toGo(x.RawGetInt(i), seen)
				if err != nil {
					return nil, err
				}
				out = append(out, e)
			}
			return out, nil
		}
		out := map[string]any{}
		var err error
		x.ForEach(func(k, val lua.LValue) {
			if err != nil {
				return
			}
			var key string
			switch kk := k.(type) {
			case lua.LString:
				key = string(kk)
			case lua.LNumber:
				key = formatNumber(float64(kk))
			case lua.LBool:
				key = kk.String()
			default:
				err = fmt.Errorf("cannot encode a table key of type %s", k.Type())
				return
			}
			var e any
			if e, err = toGo(val, seen); err == nil {
				out[key] = e
			}
		})
		return out, err
	}
	return nil, fmt.Errorf("cannot encode a %s as JSON", v.Type())
}

func formatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// ToLua converts a decoded JSON value (from json.Decoder with UseNumber, or
// plain float64) to Lua.
func ToLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case float64:
		return lua.LNumber(x)
	case int:
		return lua.LNumber(x)
	case int64:
		return lua.LNumber(x)
	case json.Number:
		f, _ := x.Float64()
		return lua.LNumber(f)
	case string:
		return lua.LString(x)
	case []any:
		t := L.CreateTable(len(x), 0)
		for _, e := range x {
			if e == nil {
				continue // nulls in arrays are dropped
			}
			t.Append(ToLua(L, e))
		}
		return t
	case map[string]any:
		t := L.CreateTable(0, len(x))
		for k, e := range x {
			if e == nil {
				continue
			}
			t.RawSetString(k, ToLua(L, e))
		}
		return t
	}
	// Anything else goes through JSON.
	b, err := json.Marshal(v)
	if err != nil {
		return lua.LNil
	}
	return JSONToLua(L, b)
}

// JSONToLua parses JSON and returns the matching Lua value, or nil when
// the input does not parse.
func JSONToLua(L *lua.LState, b []byte) lua.LValue {
	if len(bytes.TrimSpace(b)) == 0 {
		return lua.LNil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return lua.LNil
	}
	return ToLua(L, v)
}

// EncodeJSON encodes a Lua value as JSON, compact or indented by two spaces.
func EncodeJSON(v lua.LValue, indent bool) ([]byte, error) {
	g, err := ToGo(v)
	if err != nil {
		return nil, err
	}
	return MarshalJSON(g, indent)
}

// MarshalJSON writes v without HTML escaping, as the CLI prints results.
func MarshalJSON(v any, indent bool) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
