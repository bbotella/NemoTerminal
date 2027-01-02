// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

type BlockHint struct {
	Key, Label string
	Priority   int
}

type frame struct {
	lines []string
	w     int
	hints []BlockHint
	done  bool
}

func newFrame(w, h int) *frame {
	return &frame{w: max(1, min(1024, w)), lines: make([]string, max(1, min(h, 512)))}
}

// Coordinates count terminal cells, starting at one. Plugin text is data:
// never pass raw escapes from a string on to an attached terminal.
func (f *frame) write(x, y int, s string) {
	if x < 1 || x > f.w || y < 1 || y > len(f.lines) {
		return
	}
	old := f.lines[y-1]
	text := ansi.Truncate(s, f.w-x+1, "")
	if old == "" {
		f.lines[y-1] = strings.Repeat(" ", x-1) + text
		return
	}
	a := ansi.Truncate(old, x-1, "")
	left := a + strings.Repeat(" ", max(0, x-1-ansi.StringWidth(a)))
	end := x - 1 + ansi.StringWidth(text)
	tail := ""
	if end < ansi.StringWidth(old) {
		tail = ansi.Cut(old, end, f.w)
	}
	f.lines[y-1] = left + text + tail
}

type widget struct {
	kind      string
	data      *lua.LTable
	textState *textState
}

func widgetValue(L *lua.LState, kind string, data *lua.LTable, methods map[string]lua.LGFunction) *lua.LUserData {
	u := L.NewUserData()
	u.Value = &widget{kind: kind, data: data}
	mt := L.NewTable()
	api := L.SetFuncs(L.NewTable(), methods)
	mt.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		k := L.CheckString(2)
		v := api.RawGetString(k)
		if v == lua.LNil {
			v = data.RawGetString(k)
		}
		L.Push(v)
		return 1
	}))
	mt.RawSetString("__tostring", L.NewFunction(func(L *lua.LState) int { L.Push(lua.LString("rex.tui." + kind)); return 1 }))
	L.SetMetatable(u, mt)
	return u
}

func tuiTable(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	for _, name := range []string{"style", "field", "text_view"} {
		t.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			opt := L.OptTable(1, L.NewTable())
			if name == "style" {
				L.Push(styleValue(L, opt))
				return 1
			}
			L.Push(textWidget(L, name, opt))
			return 1
		}))
	}
	return t
}

func (f *frame) value(L *lua.LState) *lua.LUserData { return f.region(L, 1, 1, f.w, len(f.lines)) }

func (f *frame) region(L *lua.LState, x, y, w, h int) *lua.LUserData {
	meta := L.NewTable()
	meta.RawSetString("width", lua.LNumber(w))
	meta.RawSetString("height", lua.LNumber(h))
	methods := map[string]lua.LGFunction{}
	add := func(name string, fn lua.LGFunction) {
		methods[name] = func(L *lua.LState) int {
			if f.done {
				L.RaiseError("frame is no longer active")
			}
			return fn(L)
		}
	}
	putStyled := func(i, j int, s string) {
		if i > 0 && i <= w && j > 0 && j <= h {
			f.write(x+i-1, y+j-1, ansi.Truncate(s, w-i+1, ""))
		}
	}
	put := func(i, j int, s string) { putStyled(i, j, safeFrameText(s)) }
	add("print", func(L *lua.LState) int {
		i, j := L.CheckInt(2), L.CheckInt(3)
		var line strings.Builder
		for n := 4; n <= L.GetTop(); n++ {
			text, attr, ok := spanText(L.Get(n))
			if !ok {
				L.RaiseError("frame:print: argument %d must be text, a number or a span", n-1)
			}
			line.WriteString(attr.render(safeFrameText(text)))
		}
		putStyled(i, j, line.String())
		return 0
	})
	add("row", func(L *lua.LState) int {
		n := L.CheckInt(2)
		height := 1
		if n < 1 || n > h {
			height = 0
		}
		L.Push(f.region(L, x, y+n-1, w, height))
		return 1
	})
	add("fill", func(L *lua.LState) int {
		attr := style{}
		if v := L.Get(2); v != lua.LNil {
			ud, ok := v.(*lua.LUserData)
			if ok {
				attr, ok = ud.Value.(style)
			}
			if !ok {
				L.ArgError(2, "expected a style from rex.tui.style")
			}
		}
		text := attr.render(strings.Repeat(" ", w))
		for i := 1; i <= h; i++ {
			putStyled(1, i, text)
		}
		return 0
	})
	add("hints", func(L *lua.LState) int {
		hints := slices.Clone(f.hints)
		if L.Get(2) != lua.LNil {
			t := L.CheckTable(2)
			hints = nil
			for i := 1; i <= t.Len(); i++ {
				a, ok := t.RawGetInt(i).(*lua.LTable)
				if !ok || a.RawGetString("key").Type() != lua.LTString || a.RawGetString("label").Type() != lua.LTString {
					L.RaiseError("frame:hints: expected key and label in entry %d", i)
				}
				hints = append(hints, BlockHint{stringField(a, "key"), stringField(a, "label"), int(lua.LVAsNumber(a.RawGetString("priority")))})
			}
		}
		slices.SortStableFunc(hints, func(a, b BlockHint) int {
			if a.Priority > b.Priority {
				return -1
			}
			if a.Priority < b.Priority {
				return 1
			}
			return 0
		})
		type hit struct {
			start, end int
			key        string
		}
		var keys []hit
		var parts []string
		n := 0
		for _, hint := range hints {
			s := strings.TrimSpace(hint.Key + " " + hint.Label)
			used := ansi.StringWidth(s)
			if len(parts) > 0 {
				used += 3
			}
			if n+used > w && n > 0 {
				continue
			}
			keys = append(keys, hit{x + n + used - ansi.StringWidth(s), x + min(w, n+used), hint.Key})
			parts = append(parts, s)
			n += used
		}
		put(1, 1, strings.Join(parts, " · "))
		L.Push(widgetValue(L, "hints", L.NewTable(), map[string]lua.LGFunction{
			"at": func(L *lua.LState) int {
				a, b := L.CheckInt(2), L.CheckInt(3)
				if b == y && h > 0 {
					for _, k := range keys {
						if a >= k.start && a < k.end {
							L.Push(lua.LString(k.key))
							return 1
						}
					}
				}
				L.Push(lua.LNil)
				return 1
			},
		}))
		return 1
	})
	add("list", func(L *lua.LState) int {
		L.Push(drawList(L, L.CheckTable(2), x, y, w, h, putStyled))
		return 1
	})
	for _, name := range []string{"text_view", "field"} {
		add(name, func(L *lua.LState) int {
			u := L.CheckUserData(2)
			wd, ok := u.Value.(*widget)
			if !ok || wd.kind != name {
				L.ArgError(2, "wrong widget type")
			}
			wd.textState.draw(w, h, put)
			return 0
		})
	}
	return widgetValue(L, "frame", meta, methods)
}
