// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	lua "github.com/yuin/gopher-lua"
)

type style struct{ prefix string }

type span struct {
	attr style
	text string
}

var colorNames = map[string]int{
	"black": 0, "red": 1, "green": 2, "yellow": 3, "blue": 4, "magenta": 5, "cyan": 6, "white": 7,
}

func styleColor(v lua.LValue, channel int) (string, bool) {
	switch x := v.(type) {
	case lua.LNumber:
		if x >= 0 && x < 256 && x == lua.LNumber(int(x)) {
			return fmt.Sprintf("%d;5;%d", channel, int(x)), true
		}
	case lua.LString:
		name := string(x)
		if name == "default" {
			return "", true
		}
		if hex, ok := strings.CutPrefix(name, "#"); ok {
			if len(hex) == 3 {
				hex = strings.Repeat(hex[0:1], 2) + strings.Repeat(hex[1:2], 2) + strings.Repeat(hex[2:], 2)
			}
			if len(hex) == 6 {
				if n, e := strconv.ParseUint(hex, 16, 24); e == nil {
					return fmt.Sprintf("%d;2;%d;%d;%d", channel, n>>16, (n>>8)&255, n&255), true
				}
			}
			return "", false
		}
		name, bright := strings.CutPrefix(name, "bright_")
		if n, ok := colorNames[name]; ok {
			if bright {
				n += 8
			}
			return fmt.Sprintf("%d;5;%d", channel, n), true
		}
	}
	return "", false
}

func styleValue(L *lua.LState, opt *lua.LTable) *lua.LUserData {
	var codes []string
	for _, a := range []struct{ name, code string }{
		{"bold", "1"}, {"dim", "2"}, {"italic", "3"}, {"reverse", "7"}, {"underline", "4"},
		{"strikethrough", "9"},
	} {
		switch v := opt.RawGetString(a.name); v {
		case lua.LNil, lua.LFalse:
		case lua.LTrue:
			codes = append(codes, a.code)
		default:
			L.RaiseError("rex.tui.style: %s must be true or false, got %s", a.name, v.Type())
		}
	}
	for i, k := range []string{"fg", "bg"} {
		v := opt.RawGetString(k)
		if v == lua.LNil {
			continue
		}
		code, ok := styleColor(v, 38+10*i)
		if !ok {
			L.RaiseError("rex.tui.style: %s must be a named color, an index in 0..255 or a hex color", k)
		}
		if code != "" {
			codes = append(codes, code)
		}
	}
	a := style{}
	if len(codes) > 0 {
		a.prefix = "\x1b[" + strings.Join(codes, ";") + "m"
	}
	const spanType = "nemo.tui.span"
	spanMeta := L.GetTypeMetatable(spanType)
	if spanMeta == lua.LNil {
		mt := L.NewTypeMetatable(spanType)
		mt.RawSetString("__tostring", L.NewFunction(func(L *lua.LState) int {
			v, ok := L.CheckUserData(1).Value.(span)
			if !ok {
				L.ArgError(1, "expected a text span")
			}
			L.Push(lua.LString(v.text))
			return 1
		}))
		spanMeta = mt
	}
	u := L.NewUserData()
	u.Value = a
	mt := L.NewTable()
	mt.RawSetString("__tostring", L.NewFunction(func(L *lua.LState) int { L.Push(lua.LString("rex.tui.style")); return 1 }))
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		text, _, ok := spanText(L.Get(2))
		if !ok {
			L.ArgError(2, "expected text, a number or a span")
		}
		part := L.NewUserData()
		part.Value = span{a, text}
		L.SetMetatable(part, spanMeta)
		L.Push(part)
		return 1
	}))
	L.SetMetatable(u, mt)
	return u
}

func spanText(v lua.LValue) (string, style, bool) {
	switch x := v.(type) {
	case lua.LString, lua.LNumber:
		return v.String(), style{}, true
	case *lua.LUserData:
		if s, ok := x.Value.(span); ok {
			return s.text, s.attr, true
		}
	}
	return "", style{}, false
}

func safeFrameText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return '�'
		}
		return r
	}, s)
}

func (a style) render(text string) string {
	if a.prefix == "" || text == "" {
		return text
	}
	return a.prefix + text + "\x1b[0m"
}
