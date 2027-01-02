// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"encoding/binary"
	"math"
	"math/bits"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

type byteBuffer []byte

func bufferAt(L *lua.LState, i int) byteBuffer {
	b, ok := L.CheckUserData(i).Value.(byteBuffer)
	if !ok {
		L.ArgError(i, "expected a buffer")
	}
	return b
}

func bufferPart(L *lua.LState, b byteBuffer, offset, n int) byteBuffer {
	if offset < 0 || offset > len(b) || n < 0 || n > len(b)-offset {
		L.RaiseError("buffer access outside its bounds")
	}
	return b[offset : offset+n]
}

func installBuffers(L *lua.LState, str *lua.LTable) {
	b := L.NewTable()
	funcFor := func(t *lua.LTable, name string, f lua.LGFunction) { t.RawSetString(name, L.NewFunction(f)) }
	makeBuf := func(L *lua.LState, data byteBuffer) int { v := L.NewUserData(); v.Value = data; L.Push(v); return 1 }
	funcFor(b, "create", func(L *lua.LState) int {
		n := L.CheckInt(1)
		if n < 0 || n > maxRepBytes {
			L.ArgError(1, "invalid buffer length")
		}
		return makeBuf(L, make(byteBuffer, n))
	})
	funcFor(b, "fromstring", func(L *lua.LState) int {
		s := L.CheckString(1)
		if len(s) > maxRepBytes {
			L.ArgError(1, "string too large")
		}
		return makeBuf(L, byteBuffer(s))
	})
	funcFor(b, "len", func(L *lua.LState) int { L.Push(lua.LNumber(len(bufferAt(L, 1)))); return 1 })
	funcFor(b, "tostring", func(L *lua.LState) int { L.Push(lua.LString(bufferAt(L, 1))); return 1 })
	funcFor(b, "readstring", func(L *lua.LState) int {
		data, off, n := bufferAt(L, 1), L.CheckInt(2), L.CheckInt(3)
		L.Push(lua.LString(bufferPart(L, data, off, n)))
		return 1
	})
	funcFor(b, "writestring", func(L *lua.LState) int {
		data, off, s := bufferAt(L, 1), L.CheckInt(2), L.CheckString(3)
		n := L.OptInt(4, len(s))
		if n < 0 || n > len(s) {
			L.ArgError(4, "invalid string length")
		}
		copy(bufferPart(L, data, off, n), s[:n])
		return 0
	})
	funcFor(b, "copy", func(L *lua.LState) int {
		dst, off, src := bufferAt(L, 1), L.CheckInt(2), bufferAt(L, 3)
		ix := L.OptInt(4, 0)
		n := L.OptInt(5, len(src)-ix)
		copy(bufferPart(L, dst, off, n), bufferPart(L, src, ix, n))
		return 0
	})
	funcFor(b, "fill", func(L *lua.LState) int {
		data, off, value := bufferAt(L, 1), L.CheckInt(2), byte(L.CheckInt(3))
		n := L.OptInt(4, len(data)-off)
		dest := bufferPart(L, data, off, n)
		for i := range dest {
			dest[i] = value
		}
		return 0
	})
	for _, typ := range strings.Fields("i8 u8 i16 u16 i32 u32 f32 f64") {
		width, _ := strconv.Atoi(typ[1:])
		width /= 8
		funcFor(b, "read"+typ, func(L *lua.LState) int {
			data := bufferPart(L, bufferAt(L, 1), L.CheckInt(2), width)
			L.Push(lua.LNumber(readNumber(data, typ[0], false)))
			return 1
		})
		funcFor(b, "write"+typ, func(L *lua.LState) int {
			data := bufferPart(L, bufferAt(L, 1), L.CheckInt(2), width)
			writeNumber(data, typ[0], false, float64(L.CheckNumber(3)))
			return 0
		})
	}
	funcFor(b, "pack", func(L *lua.LState) int { return luaPack(L, true, false, false) })
	funcFor(b, "unpack", func(L *lua.LState) int { return luaPack(L, true, true, false) })
	funcFor(str, "pack", func(L *lua.LState) int { return luaPack(L, false, false, false) })
	funcFor(str, "packsize", func(L *lua.LState) int { return luaPack(L, false, false, true) })
	funcFor(str, "unpack", func(L *lua.LState) int { return luaPack(L, false, true, false) })
	L.SetGlobal("buffer", b)
}

func readNumber(data []byte, kind byte, big bool) float64 {
	var u uint64
	for i := range data {
		j := i
		if big {
			j = len(data) - i - 1
		}
		u |= uint64(data[j]) << (8 * i)
	}
	if kind == 'f' {
		if len(data) == 4 {
			return float64(math.Float32frombits(uint32(u)))
		}
		return math.Float64frombits(u)
	}
	if kind == 'i' {
		shift := 64 - 8*len(data)
		return float64(int64(u<<shift) >> shift)
	}
	return float64(u)
}

func writeNumber(data []byte, kind byte, big bool, n float64) {
	v := uint64(int64(n))
	if n >= 0 {
		v = uint64(n)
	}
	if kind == 'f' {
		if len(data) == 4 {
			v = uint64(math.Float32bits(float32(n)))
		} else {
			v = math.Float64bits(n)
		}
	}
	for i := range data {
		j := i
		if big {
			j = len(data) - i - 1
		}
		data[j] = byte(v >> (i * 8))
	}
}

// luaPack shares a layout parser. String offsets start at 1, buffer
// offsets at 0. No native Go layout or pointer is exposed to Lua.
func luaPack(L *lua.LState, buf, read, sizeOnly bool) int {
	var data []byte
	var format string
	pos, arg, results := 0, 2, 0
	if buf {
		data = bufferAt(L, 1)
		pos = L.CheckInt(2)
		format = L.CheckString(3)
		arg = 4
	} else {
		format = L.CheckString(1)
		if read {
			data = []byte(L.CheckString(2))
			pos = utfPos(L.OptInt(3, 1), len(data))
		}
	}
	if pos < 0 || pos > len(data) {
		L.RaiseError("initial offset out of range")
	}
	base := pos
	take := func(n int) []byte {
		if n < 0 || n > maxRepBytes-pos {
			L.RaiseError("packed data too large")
		}
		old := pos
		pos += n
		if sizeOnly {
			return nil
		}
		if read || buf {
			if pos > len(data) {
				L.RaiseError("data is too short")
			}
		} else {
			data = append(data, make([]byte, n)...)
		}
		return data[old:pos]
	}
	number := func(def int) int {
		i := 0
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			i++
		}
		if i == 0 {
			return def
		}
		n, err := strconv.Atoi(format[:i])
		if err != nil || n > maxRepBytes {
			L.RaiseError("format size out of range")
		}
		format = format[i:]
		return n
	}
	nativeBig := binary.NativeEndian.Uint16([]byte{0, 1}) == 1
	big, alignment := nativeBig, 1
	alignNext := false
	for len(format) > 0 {
		code := format[0]
		format = format[1:]
		n := 1
		kind := byte('u')
		switch code {
		case ' ':
			continue
		case '<':
			big = false
			continue
		case '>':
			big = true
			continue
		case '=':
			big = nativeBig
			continue
		case '!':
			alignment = number(8)
			if alignment < 1 || alignment > 16 || bits.OnesCount(uint(alignment)) != 1 {
				L.RaiseError("invalid alignment")
			}
			continue
		case 'X':
			alignNext = true
			continue
		case 'b', 'B':
			n = 1
		case 'h', 'H':
			n = 2
		case 'l', 'L', 'j', 'J', 'T':
			n = 8
		case 'i', 'I':
			n = number(4)
		case 'f':
			n = 4
			kind = 'f'
		case 'd', 'n':
			n = 8
			kind = 'f'
		case 'x':
			n = 1
		case 'c':
			kind = 'c'
			n = number(-1)
			if n < 0 {
				L.RaiseError("missing string length")
			}
		case 'z':
			kind = 'z'
		case 's':
			kind = 's'
			n = number(8)
		default:
			L.RaiseError("invalid pack option %q", code)
		}
		if strings.ContainsRune("bhilj", rune(code)) {
			kind = 'i'
		}
		if kind != 'c' && (n < 1 || n > 8) {
			L.RaiseError("invalid numeric field size")
		}
		align := min(n, alignment)
		if kind == 'c' {
			align = 1
		}
		if align > 1 {
			if align&(align-1) != 0 {
				L.RaiseError("invalid field alignment")
			}
			pad := take((align - (pos-base)%align) % align)
			if !read {
				clear(pad)
			}
		}
		if alignNext {
			alignNext = false
			continue
		}
		if sizeOnly {
			if kind == 'z' || kind == 's' {
				L.RaiseError("variable size format")
			}
			take(n)
			continue
		}
		if code == 'x' {
			p := take(1)
			if !read {
				p[0] = 0
			}
			continue
		}
		if kind == 's' || kind == 'c' || kind == 'z' {
			if read {
				count := n
				if kind == 's' {
					count = int(readNumber(take(n), 'u', big))
				}
				if kind == 'z' {
					count = 0
					for pos+count < len(data) && data[pos+count] != 0 {
						count++
					}
					if pos+count >= len(data) {
						L.RaiseError("unterminated string")
					}
				}
				L.Push(lua.LString(take(count)))
				results++
				if kind == 'z' {
					take(1)
				}
			} else {
				s := L.CheckString(arg)
				arg++
				switch kind {
				case 's':
					if n < 8 && uint64(len(s)) >= uint64(1)<<(8*n) {
						L.RaiseError("string length overflow")
					}
					writeNumber(take(n), 'u', big, float64(len(s)))
					copy(take(len(s)), s)
				case 'z':
					if strings.IndexByte(s, 0) >= 0 {
						L.RaiseError("string contains zeros")
					}
					copy(take(len(s)), s)
					take(1)[0] = 0
				case 'c':
					if len(s) > n {
						L.RaiseError("string too long")
					}
					p := take(n)
					clear(p)
					copy(p, s)
				}
			}
		} else if read {
			L.Push(lua.LNumber(readNumber(take(n), kind, big)))
			results++
		} else {
			v := float64(L.CheckNumber(arg))
			arg++
			if kind != 'f' && n < 8 {
				limit := float64(uint64(1) << (8 * n))
				if kind == 'i' && (v < -limit/2 || v >= limit/2) || kind == 'u' && (v < 0 || v >= limit) {
					L.RaiseError("integer overflow")
				}
			}
			writeNumber(take(n), kind, big, v)
		}
	}
	if alignNext {
		L.RaiseError("missing alignment field")
	}
	switch {
	case sizeOnly || buf:
		L.Push(lua.LNumber(pos))
	case read:
		L.Push(lua.LNumber(pos + 1))
	default:
		L.Push(lua.LString(data))
	}
	return results + 1
}
