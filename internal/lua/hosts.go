// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	lua "github.com/yuin/gopher-lua"
)

// HostDecl is one rex.host declaration (HOSTS-DECL-001). Err is set when its
// members are wrong; the server then leaves the host out and says why.
type HostDecl struct {
	Source    string // "init.lua:4"
	ID        string
	Label     string
	Endpoints []string
	Icon      string
	Err       string
}

var hostMembers = map[string]bool{"label": true, "endpoints": true, "endpoint": true, "id": true, "icon": true}

// host is rex.host{label=, endpoints= | endpoint=, id=, icon=}.
func (r *runtime) host(L *lua.LState) int {
	if !r.loadOnly("rex.host") || r.kind != kindConfig {
		if r.kind != kindConfig {
			L.RaiseError("rex.host: can only be called in the configuration file")
		}
		return 0
	}
	t, ok := L.Get(1).(*lua.LTable)
	if !ok {
		L.RaiseError("rex.host: expected a table, got %s", typeName(L.Get(1)))
	}
	d := HostDecl{Source: relativize(r.dir, r.where())}
	fail := func(format string, args ...any) int {
		d.Err = "rex.host: " + fmt.Sprintf(format, args...) + ", so this host is ignored"
		r.cfg.Hosts = append(r.cfg.Hosts, d)
		return 0
	}
	var unknown []string
	t.ForEach(func(k, _ lua.LValue) {
		if s, ok := k.(lua.LString); !ok || !hostMembers[string(s)] {
			unknown = append(unknown, lua.LVAsString(k))
		}
	})
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fail("unknown member %q", unknown[0])
	}
	str := func(name string, into *string) bool {
		switch v := t.RawGetString(name).(type) {
		case *lua.LNilType:
		case lua.LString:
			*into = string(v)
		default:
			fail("member %q must be a string, got %s", name, typeName(v))
			return false
		}
		return true
	}
	if !str("label", &d.Label) || !str("icon", &d.Icon) || !str("id", &d.ID) {
		return 0
	}
	if d.ID != "" {
		if err := CheckHostID(d.ID); err != nil {
			return fail("member \"id\": %v", err)
		}
	}
	one, many := t.RawGetString("endpoint"), t.RawGetString("endpoints")
	switch {
	case one != lua.LNil && many != lua.LNil:
		return fail("set \"endpoint\" or \"endpoints\", not both")
	case one != lua.LNil:
		s, ok := one.(lua.LString)
		if !ok {
			return fail("member \"endpoint\" must be a string, got %s", typeName(one))
		}
		d.Endpoints = []string{string(s)}
	case many == lua.LNil:
		return fail("member \"endpoints\" is required")
	default:
		list, ok := many.(*lua.LTable)
		if !ok {
			return fail("member \"endpoints\" must be a list of strings, got %s", typeName(many))
		}
		for i := 1; i <= list.Len(); i++ {
			v := list.RawGetInt(i)
			s, ok := v.(lua.LString)
			if !ok {
				return fail("member \"endpoints\" item %d must be a string, got %s", i, typeName(v))
			}
			d.Endpoints = append(d.Endpoints, string(s))
		}
	}
	r.cfg.Hosts = append(r.cfg.Hosts, d)
	return 0
}

// CheckHostID checks a host ID: "host:" and a UUID (HOSTS-PUT-002).
func CheckHostID(id string) error {
	rest, ok := strings.CutPrefix(id, "host:")
	if !ok {
		return fmt.Errorf("host ID must start with \"host:\": %q", id)
	}
	if _, err := uuid.Parse(rest); err != nil {
		return fmt.Errorf("invalid host ID UUID: %v", err)
	}
	return nil
}
