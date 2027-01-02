// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"fmt"
	"math"

	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	lua "github.com/yuin/gopher-lua"
)

type previewRuntime struct {
	epoch     time.Time
	locks     map[string]*scriptLock
	profile   *luaProfile
	callbacks map[string]*callbackStats
	inDraw    bool
}

type callbackStats struct {
	Count    int     `json:"count"`
	Duration float64 `json:"duration"`
	Max      float64 `json:"max"`
}

func (r *runtime) releaseResources() {
	for _, l := range r.extra.locks {
		l.release()
	}
}

type scriptLock struct {
	name  string
	owner *runtime
}

var luaLocks = struct {
	sync.Mutex
	names map[string]*scriptLock
}{names: map[string]*scriptLock{}}

func (l *scriptLock) release() {
	luaLocks.Lock()
	defer luaLocks.Unlock()
	if luaLocks.names[l.name] == l {
		delete(luaLocks.names, l.name)
		delete(l.owner.extra.locks, l.name)
	}
}

func (r *runtime) lockTable() *lua.LTable {
	L := r.L
	t := L.NewTable()
	methods := L.NewTable()
	methods.RawSetString("release", L.NewFunction(func(L *lua.LState) int {
		lk, ok := L.CheckUserData(1).Value.(*scriptLock)
		if !ok {
			L.ArgError(1, "expected a lock")
		}
		lk.release()
		return 0
	}))
	methods.RawSetString("__index", methods)
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(2)
		if name == "" {
			L.RaiseError("rex.lock: name is empty")
		}
		lk := &scriptLock{name, r}
		luaLocks.Lock()
		if luaLocks.names[name] != nil {
			luaLocks.Unlock()
			return pushResult(L, lua.LNil, fmt.Errorf("busy"))
		}
		if r.extra.locks == nil {
			r.extra.locks = map[string]*scriptLock{}
		}
		r.extra.locks[name] = lk
		luaLocks.names[name] = lk
		luaLocks.Unlock()
		u := L.NewUserData()
		u.Value = lk
		L.SetMetatable(u, methods)
		L.Push(u)
		return 1
	}))
	L.SetMetatable(t, mt)
	return t
}

func (r *runtime) installPreview(rex *lua.LTable) {
	L := r.L
	r.installModules(rex)
	r.extra.epoch = time.Now()
	r.extra.callbacks = map[string]*callbackStats{}
	rex.RawSetString("text", textTable(L))
	rex.RawSetString("time", r.timeTable())
	rex.RawSetString("profile", r.profileTable())
	rex.RawSetString("fs", r.fsTable())
	rex.RawSetString("lock", r.lockTable())
	rex.RawSetString("time_left", L.NewFunction(func(L *lua.LState) int {
		left := math.Inf(1)
		if dl, ok := r.context().Deadline(); ok {
			left = max(0, time.Until(dl).Seconds())
		}
		if b, ok := r.context().(*scriptBudget); ok {
			left = max(0, min(left, time.Until(b.expires).Seconds()))
		}
		L.Push(lua.LNumber(left))
		return 1
	}))
	if r.kind == kindConfig {
		rex.RawSetString("after", L.NewFunction(func(L *lua.LState) int { return r.configTimer(L, false) }))
		if r.cfg.plugin != "" {
			rex.RawSetString("every", L.NewFunction(func(L *lua.LState) int { return r.configTimer(L, true) }))
		}
		rex.RawSetString("sleep", L.NewFunction(r.configSleep))
	}
	exec := rex.RawGetString("exec").(*lua.LTable)
	exec.RawSetString("login_path", L.NewFunction(r.loginPath))
	installCoreLibraries(L)
}

func (r *runtime) configSleep(L *lua.LState) int {
	secs := float64(L.CheckNumber(1))
	if secs < 0 || math.IsNaN(secs) || secs > 86400 {
		L.ArgError(1, "expected seconds between 0 and 86400")
	}
	if r.loading || r.extra.inDraw {
		L.RaiseError("rex.sleep: cannot sleep in this context")
	}
	ctx := r.context()
	r.unlocked(func() {
		timer := time.NewTimer(time.Duration(secs * float64(time.Second)))
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
	})
	if err := ctx.Err(); err != nil {
		return pushResult(L, lua.LNil, err)
	}
	return 0
}

func (r *runtime) timeTable() *lua.LTable {
	L := r.L
	return L.SetFuncs(L.NewTable(), map[string]lua.LGFunction{
		"now":       func(L *lua.LState) int { L.Push(lua.LNumber(float64(time.Now().UnixNano()) / 1e9)); return 1 },
		"monotonic": func(L *lua.LState) int { L.Push(lua.LNumber(time.Since(r.extra.epoch).Seconds())); return 1 },
		"format": func(L *lua.LState) int {
			n, ok := L.Get(1).(lua.LNumber)
			if !ok || math.IsNaN(float64(n)) || n < -62167219200 || n >= 253402300800 {
				return pushResult(L, lua.LNil, fmt.Errorf("rex.time.format: expected a timestamp"))
			}
			sec, frac := math.Modf(float64(n))
			v := time.Unix(int64(sec), int64(math.Round(frac*1e9)))
			L.Push(lua.LString(v.UTC().Format(time.RFC3339Nano)))
			return 1
		},
		"parse": func(L *lua.LState) int {
			v, e := time.Parse(time.RFC3339Nano, L.CheckString(1))
			if e != nil {
				return pushResult(L, lua.LNil, fmt.Errorf("rex.time.parse: %w", e))
			}
			L.Push(lua.LNumber(float64(v.Unix()) + float64(v.Nanosecond())/1e9))
			return 1
		},
	})
}

func textTable(L *lua.LState) *lua.LTable {
	t := L.NewTable()
	for _, name := range []string{"width", "truncate", "truncate_left", "wrap", "pad"} {
		t.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			text := L.CheckString(1)
			if name == "width" {
				L.Push(lua.LNumber(ansi.StringWidth(text)))
				return 1
			}
			w := L.CheckInt(2)
			if w < 0 || w > maxRepBytes {
				L.ArgError(2, "cell count out of range")
			}
			switch name {
			case "truncate", "truncate_left":
				suffix := L.OptString(3, "")
				n := ansi.StringWidth(text)
				if n > w {
					if name == "truncate" {
						text = ansi.Truncate(text, w, suffix)
					} else {
						mark := ansi.Truncate(suffix, w, "")
						text = mark + ansi.Cut(text, n-w+ansi.StringWidth(mark), n)
					}
				}
			case "pad":
				text += strings.Repeat(" ", max(0, w-ansi.StringWidth(text)))
			case "wrap":
				if w < 1 {
					w = 1
				}
				a := L.NewTable()
				for _, line := range strings.Split(ansi.Wrap(text, w, ""), "\n") {
					a.Append(lua.LString(line))
				}
				L.Push(a)
				return 1
			}
			L.Push(lua.LString(text))
			return 1
		}))
	}
	return t
}

// recordCallback measures time in Lua callbacks with the owning state
// locked. It does not instrument the Go process or expose other scripts.
func (r *runtime) recordCallback(name string, start time.Time) {
	if r.extra.callbacks == nil {
		return
	}
	a := r.extra.callbacks[name]
	if a == nil {
		a = &callbackStats{}
		r.extra.callbacks[name] = a
	}
	elapsed := time.Since(start).Seconds()
	a.Count++
	a.Duration += elapsed
	a.Max = max(a.Max, elapsed)
}

func (r *runtime) profileTable() *lua.LTable {
	L := r.L
	return L.SetFuncs(L.NewTable(), map[string]lua.LGFunction{
		"callbacks": func(L *lua.LState) int { L.Push(ToLua(L, r.extra.callbacks)); return 1 },
		"start": func(L *lua.LState) int {
			interval := 0.001
			if opt, ok := L.Get(1).(*lua.LTable); ok {
				if v, ok := opt.RawGetString("interval").(lua.LNumber); ok {
					interval = float64(v)
				}
			}
			if interval <= 0 || math.IsNaN(interval) || math.IsInf(interval, 0) {
				L.RaiseError("rex.profile: invalid interval")
			}
			if r.extra.profile != nil {
				return pushResult(L, lua.LNil, fmt.Errorf("already profiling"))
			}
			d := time.Duration(min(max(interval*1e9, 1), 86400e9))
			now := time.Now()
			r.extra.profile = &luaProfile{
				start:     now,
				next:      now.Add(d),
				interval:  d,
				functions: make(map[frameKey]*functionCount),
				lines:     make(map[frameKey]*lineCount),
			}
			r.extra.profile.attach(L)
			return 0
		},
		"stop": func(L *lua.LState) int {
			if r.extra.profile == nil {
				return pushResult(L, lua.LNil, fmt.Errorf("no profile is running"))
			}
			result := r.extra.profile.finish(L)
			r.extra.profile = nil
			L.Push(ToLua(L, result))
			return 1
		},
	})
}

func (r *runtime) ioContext() (context.Context, context.CancelFunc) {
	parent := r.context()
	if r.kind == kindScript && r.script.ctx != nil {
		parent = r.script.ctx
	}
	if r.cfg != nil && r.cfg.plugin != "" {
		return context.WithTimeout(parent, 250*time.Millisecond)
	}
	return context.WithCancel(parent)
}
