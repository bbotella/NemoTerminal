// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"

	"github.com/bbotella/NemoTerminal/pkg/proto"
	lua "github.com/yuin/gopher-lua"
)

// menu receives an optional cell, not a method argument object.
func (b *CustomBlock) menu(L *lua.LState, m *BlockMethod, args map[string]any) (any, error) {
	c := b.def.owner
	c.rt.extra.inDraw = true
	defer func() { c.rt.extra.inDraw = false }()
	var cell lua.LValue = lua.LNil
	if at := args["at"]; at != nil {
		pos, ok := at.(map[string]any)
		if !ok {
			return nil, proto.Errorf("bad_request", "menu: expected a cell")
		}
		point := L.NewTable()
		for _, axis := range []string{"x", "y"} {
			coord, ok := pos[axis].(float64)
			if !ok || coord != float64(int(coord)) {
				return nil, proto.Errorf("bad_request", "menu: expected integer %s", axis)
			}
			point.RawSetString(axis, lua.LNumber(coord+1))
		}
		cell = point
	}
	value, err := evalBlock(L, m.run, b.self, cell)
	if err != nil {
		return nil, err
	}
	items := []any{}
	menu, ok := value.(*lua.LTable)
	if !ok && value != lua.LNil {
		return nil, fmt.Errorf("menu must return a list")
	}
	var section string
	if ok {
		for i := 1; i <= menu.Len(); i++ {
			v := menu.RawGetInt(i)
			title, name := "", ""
			switch v := v.(type) {
			case lua.LString:
				name = string(v)
			case *lua.LTable:
				name = lua.LVAsString(v.RawGetInt(1))
				title = stringField(v, "title")
				if name == "" && title != "" {
					section = title
					continue
				}
			}
			a := b.def.Lookup(name)
			if a == nil || a.Title == "" {
				return nil, fmt.Errorf("menu entry %d has no titled method", i)
			}
			status, e := b.test(L, a)
			if e != nil {
				status = BlockStatus{Visible: true}
			}
			if !status.Visible {
				continue
			}
			if title == "" {
				title = a.Title
			}
			entry := map[string]any{"action": name, "title": title}
			if status.Checked {
				entry["checked"] = true
			}
			if status.Disabled {
				entry["disabled_reason"] = status.Reason
			}
			if section != "" {
				items = append(items, map[string]string{"title": section})
				section = ""
			}
			items = append(items, entry)
		}
	}
	return map[string]any{"items": items}, nil
}
