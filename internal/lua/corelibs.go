// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"math/big"
	"math/bits"
	"regexp"
	"strings"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

func installCoreLibraries(L *lua.LState) {
	installDate(L)
	t := L.GetGlobal("table").(*lua.LTable)
	t.RawSetString("unpack", L.GetGlobal("unpack"))
	t.RawSetString("pack", L.NewFunction(func(L *lua.LState) int {
		n := L.GetTop()
		v := L.CreateTable(n, 1)
		for i := 1; i <= n; i++ {
			v.RawSetInt(i, L.Get(i))
		}
		v.RawSetString("n", lua.LNumber(n))
		L.Push(v)
		return 1
	}))
	t.RawSetString("move", L.NewFunction(func(L *lua.LState) int {
		a, first, end, to := L.CheckTable(1), L.CheckInt(2), L.CheckInt(3), L.CheckInt(4)
		b := L.OptTable(5, a)
		fromWeak, toWeak := weakOf(a), weakOf(b)
		if end >= first {
			n := end - first + 1
			if n < 1 || n > 1<<20 || to > 1<<24 || to < -(1<<24) {
				L.RaiseError("table.move: range too large")
			}
			for k := 0; k < n; k++ {
				j := k
				if a == b && to > first {
					j = n - k - 1
				}
				from, dest := lua.LNumber(first+j), lua.LNumber(to+j)
				var v lua.LValue
				if fromWeak != nil {
					v = fromWeak.get(from)
				} else {
					v = a.RawGet(from)
				}
				if toWeak != nil {
					toWeak.put(dest, v)
				} else {
					b.RawSet(dest, v)
				}
			}
		}
		L.Push(b)
		return 1
	}))
	remove := t.RawGetString("remove")
	t.RawSetString("remove", L.NewFunction(func(L *lua.LState) int {
		a := L.CheckTable(1)
		i := L.OptInt(2, a.Len())
		if i < 1 || i > a.Len() {
			L.Push(lua.LNil)
			return 1
		}
		L.Push(remove)
		L.Push(a)
		L.Push(lua.LNumber(i))
		L.Call(2, 1)
		return 1
	}))
	original := L.GetGlobal("tonumber")
	L.SetGlobal("tonumber", L.NewFunction(func(L *lua.LState) int {
		if L.Get(2) == lua.LNil {
			L.Push(original)
			L.Push(L.Get(1))
			L.Call(1, 1)
			return 1
		}
		base := L.CheckInt(2)
		if base < 2 || base > 36 {
			L.ArgError(2, "base out of range")
		}
		str := strings.TrimSpace(L.CheckString(1))
		if len(str) > 65536 {
			L.Push(lua.LNil)
			return 1
		}
		n, ok := new(big.Int).SetString(str, base)
		if !ok {
			L.Push(lua.LNil)
			return 1
		}
		x, _ := new(big.Float).SetInt(n).Float64()
		L.Push(lua.LNumber(x))
		return 1
	}))
	str := L.GetGlobal("string").(*lua.LTable)
	str.RawSetString("format", L.NewFunction(luaFormat))
	installUTF8(L)
	installBit(L)
	installBuffers(L, str)
	installWeakTables(L)
}

var formatSpec = regexp.MustCompile("%[-+ #0]*[0-9]*(?:[.][0-9]+)?[cdiouxXeEfgGqs%]")

func luaFormat(L *lua.LState) int {
	format := L.CheckString(1)
	i := 1
	var out strings.Builder
	for len(format) > 0 {
		j := strings.IndexByte(format, '%')
		if j < 0 {
			out.WriteString(format)
			break
		}
		out.WriteString(format[:j])
		format = format[j:]
		spec := formatSpec.FindStringIndex(format)
		if spec == nil || spec[0] != 0 {
			L.RaiseError("invalid format option")
		}
		token := format[:spec[1]]
		format = format[spec[1]:]
		verb := token[len(token)-1]
		if verb == '%' {
			out.WriteByte('%')
			continue
		}
		if len(token) > 16 {
			L.RaiseError("format too long")
		}
		i++
		var v any
		switch verb {
		case 'u', 'o', 'x', 'X':
			v = uint64(int64(L.CheckNumber(i)))
			if verb == 'u' {
				token = token[:len(token)-1] + "d"
			}
		case 'd', 'i', 'c':
			v = int64(L.CheckNumber(i))
			if verb == 'i' {
				token = token[:len(token)-1] + "d"
			}
		case 's', 'q':
			v = L.ToStringMeta(L.CheckAny(i)).String()
		default:
			v = float64(L.CheckNumber(i))
		}
		fmt.Fprintf(&out, token, v)
		if out.Len() > maxRepBytes {
			L.RaiseError("string.format: result too large")
		}
	}
	L.Push(lua.LString(out.String()))
	return 1
}

func installBit(L *lua.LState) {
	t := L.NewTable()
	for _, name := range strings.Fields("tobit bnot bswap tohex band bor bxor lshift rshift arshift rol ror") {
		t.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			a := uint32(int64(L.CheckNumber(1)))
			switch name {
			case "bnot":
				a = ^a
			case "bswap":
				a = bits.ReverseBytes32(a)
			case "tohex":
				n := L.OptInt(2, 8)
				upper := n < 0
				n = max(-8, min(8, n))
				if upper {
					n = -n
				}
				v := fmt.Sprintf("%08x", a)[8-n:]
				if upper {
					v = strings.ToUpper(v)
				}
				L.Push(lua.LString(v))
				return 1
			case "band", "bor", "bxor":
				for i := 2; i <= L.GetTop(); i++ {
					b := uint32(int64(L.CheckNumber(i)))
					switch name {
					case "band":
						a &= b
					case "bor":
						a |= b
					case "bxor":
						a ^= b
					}
				}
			case "lshift", "rshift", "arshift", "rol", "ror":
				n := L.CheckInt(2) & 31
				switch name {
				case "lshift":
					a <<= n
				case "rshift":
					a >>= n
				case "arshift":
					a = uint32(int32(a) >> n)
				case "rol":
					a = bits.RotateLeft32(a, n)
				case "ror":
					a = bits.RotateLeft32(a, -n)
				}
			}
			L.Push(lua.LNumber(int32(a)))
			return 1
		}))
	}
	L.SetGlobal("bit", t)
}

func utfPos(i, n int) int {
	if i < 0 {
		return n + i
	}
	return i - 1
}

func installUTF8(L *lua.LState) {
	t := L.NewTable()
	t.RawSetString("charpattern", lua.LString("[\x00-\x7f\xc2-\xf4][\x80-\xbf]*"))
	L.SetFuncs(t, map[string]lua.LGFunction{
		"char": func(L *lua.LState) int {
			var out strings.Builder
			for i := 1; i <= L.GetTop(); i++ {
				n := L.CheckInt(i)
				if n < 0 || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) {
					L.ArgError(i, "invalid UTF-8 code point")
				}
				out.WriteRune(rune(n))
			}
			L.Push(lua.LString(out.String()))
			return 1
		},
		"len": func(L *lua.LState) int {
			s := L.CheckString(1)
			i, j := utfPos(L.OptInt(2, 1), len(s)), utfPos(L.OptInt(3, -1), len(s))
			if i < 0 || i > len(s) || j >= len(s) {
				L.RaiseError("position out of range")
			}
			n := 0
			for i <= j {
				r, k := utf8.DecodeRuneInString(s[i:])
				if r == utf8.RuneError && k == 1 {
					L.Push(lua.LNil)
					L.Push(lua.LNumber(i + 1))
					return 2
				}
				i += k
				n++
			}
			L.Push(lua.LNumber(n))
			return 1
		},
		"codepoint": func(L *lua.LState) int {
			s := L.CheckString(1)
			start := L.OptInt(2, 1)
			i, j := utfPos(start, len(s)), utfPos(L.OptInt(3, start), len(s))
			if i < 0 || j >= len(s) {
				L.RaiseError("position out of range")
			}
			n := 0
			for i <= j {
				r, k := utf8.DecodeRuneInString(s[i:])
				if r == utf8.RuneError && k == 1 {
					L.RaiseError("invalid UTF-8 code")
				}
				L.Push(lua.LNumber(r))
				n++
				i += k
			}
			return n
		},
		"codes": func(L *lua.LState) int {
			s := L.CheckString(1)
			L.Push(L.NewFunction(func(L *lua.LState) int {
				i := L.CheckInt(2)
				if i < 0 {
					L.ArgError(2, "negative index")
				}
				for i < len(s) && !utf8.RuneStart(s[i]) {
					i++
				}
				if i >= len(s) {
					return 0
				}
				r, k := utf8.DecodeRuneInString(s[i:])
				if r == utf8.RuneError && k == 1 {
					L.RaiseError("invalid UTF-8 code")
				}
				L.Push(lua.LNumber(i + 1))
				L.Push(lua.LNumber(r))
				return 2
			}))
			L.Push(lua.LString(s))
			L.Push(lua.LNumber(0))
			return 3
		},
		"offset": func(L *lua.LState) int {
			s := L.CheckString(1)
			n := L.CheckInt(2)
			def := 1
			if n < 0 {
				def = len(s) + 1
			}
			i := utfPos(L.OptInt(3, def), len(s))
			if i < 0 || i > len(s) {
				L.RaiseError("position out of range")
			}
			if n == 0 {
				for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
					i--
				}
			} else {
				if i < len(s) && !utf8.RuneStart(s[i]) {
					L.RaiseError("initial position is a continuation byte")
				}
				if n > 0 {
					n--
				}
				for n > 0 && i < len(s) {
					_, k := utf8.DecodeRuneInString(s[i:])
					i += k
					n--
				}
				for n < 0 && i > 0 {
					_, k := utf8.DecodeLastRuneInString(s[:i])
					i -= k
					n++
				}
			}
			if n != 0 {
				L.Push(lua.LNil)
			} else {
				L.Push(lua.LNumber(i + 1))
			}
			return 1
		},
	})
	L.SetGlobal("utf8", t)
}
