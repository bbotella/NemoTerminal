// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"math"
	"strings"
	"weak"

	lua "github.com/yuin/gopher-lua"
)

// gopher-lua uses Go's collector and treats ordinary table slots as
// strong references. For a table with __mode, store the collectible
// objects as weak pointers instead. The visible table stays the same
// object. Its private metatable handles access and owns all the storage,
// so discarding the table also discards its index without a global registry.
type weakTable struct {
	mt           *lua.LTable
	keys, values bool
	slots        []weakSlot
	index        map[any]int
	nextSweep    int
}

type weakSlot struct{ key, value any }

var weakMarker = &lua.LUserData{}

func weakOf(t *lua.LTable) *weakTable {
	if t == nil || t.Metatable == lua.LNil {
		return nil
	}
	mt, ok := t.Metatable.(*lua.LTable)
	if !ok {
		return nil
	}
	data, ok := mt.RawGet(weakMarker).(*lua.LUserData)
	if !ok {
		return nil
	}
	w, _ := data.Value.(*weakTable)
	return w
}

func hold(v lua.LValue, weakly bool) any {
	if weakly {
		switch x := v.(type) {
		case *lua.LTable:
			return weak.Make(x)
		case *lua.LFunction:
			return weak.Make(x)
		case *lua.LUserData:
			return weak.Make(x)
		case *lua.LState:
			return weak.Make(x)
		}
	}
	return v
}

func live(v any) lua.LValue {
	switch x := v.(type) {
	case lua.LValue:
		return x
	case weak.Pointer[lua.LTable]:
		if p := x.Value(); p != nil {
			return p
		}
	case weak.Pointer[lua.LFunction]:
		if p := x.Value(); p != nil {
			return p
		}
	case weak.Pointer[lua.LUserData]:
		if p := x.Value(); p != nil {
			return p
		}
	case weak.Pointer[lua.LState]:
		if p := x.Value(); p != nil {
			return p
		}
	}
	return lua.LNil
}

func (w *weakTable) get(k lua.LValue) lua.LValue {
	if i, ok := w.index[hold(k, w.keys)]; ok {
		return live(w.slots[i].value)
	}
	return lua.LNil
}

func (w *weakTable) put(k, v lua.LValue) {
	id := hold(k, w.keys)
	if i, exists := w.index[id]; exists {
		w.slots[i].value = hold(v, w.values)
		return
	}
	if v == lua.LNil {
		return
	}
	if len(w.slots) >= w.nextSweep {
		w.sweep()
	}
	w.index[id] = len(w.slots)
	w.slots = append(w.slots, weakSlot{id, hold(v, w.values)})
}

// Compact before traversal and occasionally on insertion. Clear the
// unused tail so a dead weak key no longer retains its strong value.
func (w *weakTable) sweep() {
	clear(w.index)
	slots := w.slots[:0]
	for _, e := range w.slots {
		if live(e.key) != lua.LNil && live(e.value) != lua.LNil {
			w.index[e.key] = len(slots)
			slots = append(slots, e)
		}
	}
	clear(w.slots[len(slots):])
	w.slots = slots
	w.nextSweep = max(16, len(slots)*2)
}

func (w *weakTable) next(L *lua.LState) int {
	i := 0
	if k := L.Get(2); k != lua.LNil {
		pos, ok := w.index[hold(k, w.keys)]
		if !ok {
			L.Push(lua.LNil)
			return 1
		}
		i = pos + 1
	} else {
		w.sweep()
	}
	for ; i < len(w.slots); i++ {
		e := w.slots[i]
		k, v := live(e.key), live(e.value)
		if k != lua.LNil && v != lua.LNil {
			L.Push(k)
			L.Push(v)
			return 2
		}
	}
	L.Push(lua.LNil)
	return 1
}

func (w *weakTable) snapshot() *lua.LTable {
	t := &lua.LTable{Metatable: w.mt}
	for _, slot := range w.slots {
		k, v := live(slot.key), live(slot.value)
		if k != lua.LNil && v != lua.LNil {
			t.RawSet(k, v)
		}
	}
	return t
}

func (w *weakTable) read(L *lua.LState) int {
	k := L.CheckAny(2)
	if v := w.get(k); v != lua.LNil {
		L.Push(v)
	} else {
		switch fn := w.mt.RawGetString("__index").(type) {
		case *lua.LTable:
			L.Push(L.GetTable(fn, k))
		case *lua.LFunction:
			L.Push(fn)
			L.Push(L.Get(1))
			L.Push(k)
			L.Call(2, 1)
		default:
			L.Push(lua.LNil)
		}
	}
	return 1
}

func checkWeakKey(L *lua.LState, k lua.LValue) {
	if k == lua.LNil {
		L.RaiseError("table index is nil")
	}
	if n, ok := k.(lua.LNumber); ok && math.IsNaN(float64(n)) {
		L.RaiseError("table index is NaN")
	}
}

func (w *weakTable) write(L *lua.LState) int {
	k, v := L.CheckAny(2), L.CheckAny(3)
	checkWeakKey(L, k)
	if w.get(k) == lua.LNil {
		switch fn := w.mt.RawGetString("__newindex").(type) {
		case *lua.LTable:
			L.SetTable(fn, k, v)
			return 0
		case *lua.LFunction:
			L.Push(fn)
			L.Push(L.Get(1))
			L.Push(k)
			L.Push(v)
			L.Call(3, 0)
			return 0
		}
	}
	w.put(k, v)
	return 0
}

// Setting a new metatable detaches the old representation. The native
// setter still checks the argument types and protected metatables.
func weakMetatable(L *lua.LState, set lua.LGFunction) int {
	t := L.CheckTable(1)
	if w := weakOf(t); w != nil {
		if w.mt.RawGetString("__metatable") != lua.LNil {
			L.RaiseError("cannot change a protected metatable")
		}
		L.CheckTypes(2, lua.LTTable, lua.LTNil)
		*t = *w.snapshot()
	}
	n := set(L)
	mt, ok := t.Metatable.(*lua.LTable)
	if !ok {
		return n
	}
	mode, _ := mt.RawGetString("__mode").(lua.LString)
	if !strings.ContainsAny(string(mode), "kv") {
		return n
	}
	w := &weakTable{mt: mt, keys: strings.Contains(string(mode), "k"), values: strings.Contains(string(mode), "v"), index: map[any]int{}}
	t.ForEach(w.put)
	proxy := L.NewTable()
	mt.ForEach(proxy.RawSet)
	if proxy.RawGetString("__metatable") == lua.LNil {
		proxy.RawSetString("__metatable", mt)
	}
	data := L.NewUserData()
	data.Value = w
	proxy.RawSet(weakMarker, data)
	proxy.RawSetString("__index", L.NewFunction(w.read))
	proxy.RawSetString("__newindex", L.NewFunction(w.write))
	if proxy.RawGetString("__len") == lua.LNil {
		proxy.RawSetString("__len", L.NewFunction(func(L *lua.LState) int {
			n := 0
			for w.get(lua.LNumber(n+1)) != lua.LNil {
				n++
			}
			L.Push(lua.LNumber(n))
			return 1
		}))
	}
	*t = lua.LTable{Metatable: proxy}
	return n
}

// Raw table operations in the standard library bypass the metatable.
// Keep the original fast paths for normal tables and the original upvalues
// for the pairs and ipairs iterators.
func installWeakTables(L *lua.LState) {
	global := L.Get(lua.GlobalsIndex).(*lua.LTable)
	table := L.GetGlobal("table").(*lua.LTable)
	set := global.RawGetString("setmetatable").(*lua.LFunction).GFunction
	global.RawSetString("setmetatable", L.NewFunction(func(L *lua.LState) int { return weakMetatable(L, set) }))
	wrap := func(lib *lua.LTable, name string, f func(*lua.LState, *weakTable, lua.LGFunction) int) {
		orig := lib.RawGetString(name).(*lua.LFunction)
		var up []lua.LValue
		for _, u := range orig.Upvalues {
			up = append(up, u.Value())
		}
		lib.RawSetString(name, L.NewClosure(func(L *lua.LState) int {
			t, _ := L.Get(1).(*lua.LTable)
			if w := weakOf(t); w != nil {
				return f(L, w, orig.GFunction)
			}
			return orig.GFunction(L)
		}, up...))
	}
	wrap(global, "rawget", func(L *lua.LState, w *weakTable, _ lua.LGFunction) int {
		L.Push(w.get(L.CheckAny(2)))
		return 1
	})
	wrap(global, "rawset", func(L *lua.LState, w *weakTable, _ lua.LGFunction) int {
		k, v := L.CheckAny(2), L.CheckAny(3)
		checkWeakKey(L, k)
		w.put(k, v)
		return 0
	})
	wrap(global, "next", func(L *lua.LState, w *weakTable, _ lua.LGFunction) int { return w.next(L) })
	wrap(global, "pairs", func(L *lua.LState, w *weakTable, _ lua.LGFunction) int {
		L.Push(L.NewFunction(w.next))
		L.Push(L.Get(1))
		L.Push(lua.LNil)
		return 3
	})
	wrap(global, "ipairs", func(L *lua.LState, w *weakTable, _ lua.LGFunction) int {
		L.Push(L.NewFunction(func(L *lua.LState) int {
			i := lua.LNumber(L.CheckInt(2) + 1)
			v := w.get(i)
			if v == lua.LNil {
				return 0
			}
			L.Push(i)
			L.Push(v)
			return 2
		}))
		L.Push(L.Get(1))
		L.Push(lua.LNumber(0))
		return 3
	})
	// Pass a live array to the ordinary table functions for the duration
	// of a single operation. Keep its temporary contents off the weak table.
	for _, name := range []string{"insert", "remove", "sort", "concat", "unpack", "maxn"} {
		if table.RawGetString(name) == lua.LNil {
			continue
		}
		wrap(table, name, func(L *lua.LState, w *weakTable, fn lua.LGFunction) int {
			snapshot := w.snapshot()
			L.Replace(1, snapshot)
			n := fn(L)
			switch name {
			case "insert", "remove", "sort":
				clear(w.index)
				w.slots = nil
				snapshot.ForEach(w.put)
			}
			return n
		})
	}
	global.RawSetString("unpack", table.RawGetString("unpack"))
}
