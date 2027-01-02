// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

type listColumn struct {
	width int
	auto  bool
	align string
}

func listColumns(L *lua.LState, v lua.LValue, width int) []listColumn {
	if v == lua.LNil {
		return []listColumn{{width: width}}
	}
	spec, ok := v.(*lua.LTable)
	if !ok || spec.Len() == 0 || spec.Len() > 256 {
		L.RaiseError("frame:list: expected 1 to 256 columns")
	}
	cols := make([]listColumn, spec.Len())
	for i := range cols {
		c := &cols[i]
		value := spec.RawGetInt(i + 1)
		if t, ok := value.(*lua.LTable); ok {
			c.align = stringField(t, "align")
			value = t.RawGetString("width")
		}
		switch n := value.(type) {
		case lua.LNumber:
			c.width = min(width, max(0, int(n)))
		case lua.LString:
			if n != "auto" {
				L.RaiseError("frame:list: unknown column width %s", n)
			}
			c.auto = true
		case *lua.LNilType:
			c.auto = true
		default:
			L.RaiseError("frame:list: invalid width for column %d", i+1)
		}
	}
	return cols
}

func listCell(L *lua.LState, item lua.LValue, column, count int) (string, style) {
	v := item
	if t, ok := item.(*lua.LTable); ok {
		if t.Len() > count {
			L.RaiseError("frame:list: a row with %d columns needs columns", t.Len())
		}
		v = t.RawGetInt(column + 1)
	} else if column > 0 {
		return "", style{}
	}
	if v == lua.LNil {
		return "", style{}
	}
	s, attr, ok := spanText(v)
	if !ok {
		L.RaiseError("frame:list: invalid cell text")
	}
	return safeFrameText(s), attr
}

func drawList(L *lua.LState, opt *lua.LTable, x, y, w, h int, put func(int, int, string)) *lua.LUserData {
	items, ok := opt.RawGetString("items").(*lua.LTable)
	if !ok {
		L.RaiseError("frame:list: items must be a table")
	}
	n := items.Len()
	selected := 0
	if value := opt.RawGetString("selected"); value != lua.LNil {
		index, ok := value.(lua.LNumber)
		if !ok {
			L.RaiseError("frame:list: selected must be a number")
		}
		selected = min(n, max(1, int(index)))
	}
	selStyle := style{prefix: "\x1b[7m"}
	if s := opt.RawGetString("selected_style"); s != lua.LNil {
		v, ok := s.(*lua.LUserData)
		if ok {
			selStyle, ok = v.Value.(style)
		}
		if !ok {
			L.RaiseError("frame:list: expected a selected style")
		}
	}
	top := max(1, selected-h+1)
	end := min(n, top+h-1)
	columns := listColumns(L, opt.RawGetString("columns"), w)
	for col := range columns {
		if !columns[col].auto {
			continue
		}
		for i := top; i <= end; i++ {
			text, _ := listCell(L, items.RawGetInt(i), col, len(columns))
			columns[col].width = min(w, max(columns[col].width, ansi.StringWidth(text)))
		}
	}
	for i := top; i <= end; i++ {
		var line strings.Builder
		offset := 0
		for col, spec := range columns {
			if offset >= w {
				break
			}
			cell, attr := listCell(L, items.RawGetInt(i), col, len(columns))
			width := min(w-offset, spec.width)
			text := ansi.Truncate(cell, width, "")
			pad := max(0, width-ansi.StringWidth(text))
			left := 0
			switch spec.align {
			case "right":
				left = pad
			case "center":
				left = pad / 2
			}
			line.WriteString(strings.Repeat(" ", left))
			line.WriteString(attr.render(text))
			if col+1 < len(columns) {
				line.WriteString(strings.Repeat(" ", pad-left+1))
			}
			offset += width + 1
		}
		text := line.String()
		if i == selected {
			text = selStyle.render(text)
		}
		put(1, i-top+1, text)
	}
	meta := L.NewTable()
	meta.RawSetString("top", lua.LNumber(top))
	meta.RawSetString("height", lua.LNumber(h))
	if selected > 0 {
		meta.RawSetString("selected", lua.LNumber(selected))
	}
	// Coordinates are absolute and refer to this immutable drawing. Keep
	// only geometry in the hit test, so storing it does not retain the frame.
	u := widgetValue(L, "list", meta, map[string]lua.LGFunction{
		"at": func(L *lua.LState) int {
			px, py := L.CheckInt(2), L.CheckInt(3)
			if px >= x && px < x+w && py >= y && py < y+h && py-y+top <= n {
				L.Push(lua.LNumber(py - y + top))
			} else {
				L.Push(lua.LNil)
			}
			return 1
		},
		"scroll": func(L *lua.LState) int {
			delta := L.CheckInt(2)
			L.Push(lua.LBool(delta > 0 && end < n || delta < 0 && top > 1))
			return 1
		},
	})
	label := fmt.Sprintf("rex.tui.list (%d items)", n)
	L.GetMetatable(u).(*lua.LTable).RawSetString("__tostring", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LString(label))
		return 1
	}))
	return u
}
