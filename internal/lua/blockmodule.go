// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

// Explicit block plugins and manifest-based server extensions have
// different lifetimes. A block plugin can be replaced independently.
// Only a running server instantiates modules. A local configuration
// check validates declarations without executing module code.
type moduleSpec struct {
	name, path, module, source string
	command                    []string
	env                        map[string]string
	settings                   any
	disabled                   bool
	restart                    sync.Mutex
	current                    *Config // protected by parent's pmu
	failure                    string
}

var moduleName = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*$`)

func stringField(t *lua.LTable, k string) string {
	v, _ := t.RawGetString(k).(lua.LString)
	return string(v)
}

func luaStrings(v lua.LValue) ([]string, error) {
	if v == lua.LNil {
		return nil, nil
	}
	if s, ok := v.(lua.LString); ok {
		return []string{string(s)}, nil
	}
	a, ok := v.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("expected a list of strings")
	}
	out := make([]string, 0, a.Len())
	for i := 1; i <= a.Len(); i++ {
		x, ok := a.RawGetInt(i).(lua.LString)
		if !ok {
			return nil, fmt.Errorf("item %d is not a string", i)
		}
		out = append(out, string(x))
	}
	return out, nil
}

func (r *runtime) installModules(rex *lua.LTable) {
	L := r.L
	if r.cfg != nil && r.cfg.module != nil {
		rex.RawSetString("block_type", L.NewFunction(r.blockType))
		rex.RawSetString("tui", tuiTable(L))
		settings := ToLua(L, r.cfg.module.settings)
		if settings == lua.LNil {
			settings = L.NewTable()
		}
		rex.RawSetString("settings", settings)
		for _, key := range []string{"plugin", "match", "ui", "set", "host", "template", "storage"} {
			rex.RawSetString(key, lua.LNil)
		}
		return
	}
	if r.cfg != nil && r.cfg.plugin != "" {
		return
	}
	t := L.NewTable()
	t.RawSetString("restart", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(1)
		c := r.apiCaller()
		if c == nil {
			return pushResult(L, lua.LNil, fmt.Errorf("no client in scope"))
		}
		_, err := r.callRaw(c, "server.plugin_restart", map[string]string{"name": name})
		return pushResult(L, lua.LTrue, err)
	}))
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *lua.LState) int {
		if r.kind != kindConfig || !r.loading {
			L.RaiseError("rex.plugin: only available while loading a configuration")
		}
		opt := L.CheckTable(2)
		m, err := r.parseModule(opt)
		if err != nil {
			r.diag("warning", "rex.plugin: "+err.Error())
			return 0
		}
		m.source = relativize(r.dir, r.where())
		c := r.cfg
		if i := slices.IndexFunc(c.modules, func(old *moduleSpec) bool { return old.name == m.name }); i >= 0 {
			c.modules[i] = m
		} else {
			c.modules = append(c.modules, m)
		}
		return 0
	}))
	L.SetMetatable(t, mt)
	rex.RawSetString("plugin", t)
}

func (r *runtime) parseModule(t *lua.LTable) (*moduleSpec, error) {
	m := &moduleSpec{name: stringField(t, "name"), module: stringField(t, "module"), disabled: t.RawGetString("enabled") == lua.LFalse}
	if !moduleName.MatchString(m.name) {
		return nil, fmt.Errorf("expected a plugin name")
	}
	var invalid string
	t.ForEach(func(k, v lua.LValue) {
		switch k.String() {
		case "name", "module", "command", "env", "enabled", "settings":
		default:
			invalid = k.String()
		}
	})
	if invalid != "" {
		return nil, fmt.Errorf("unknown member %q", invalid)
	}
	if v := t.RawGetString("settings"); v != lua.LNil {
		if _, ok := v.(*lua.LTable); !ok {
			return nil, fmt.Errorf("settings must be a table")
		}
		var err error
		if m.settings, err = ToGo(v); err != nil {
			return nil, err
		}
	}
	command := t.RawGetString("command")
	if (command == lua.LNil) == (m.module == "") {
		return nil, fmt.Errorf("give one of module or command")
	}
	if command != lua.LNil {
		argv, err := luaStrings(command)
		if err != nil || len(argv) == 0 || argv[0] == "" || command.Type() != lua.LTTable {
			return nil, fmt.Errorf("command must contain a program and optional arguments")
		}
		m.command = argv
		if env := t.RawGetString("env"); env != lua.LNil {
			table, ok := env.(*lua.LTable)
			if !ok {
				return nil, fmt.Errorf("env must be a table of strings")
			}
			m.env = make(map[string]string)
			table.ForEach(func(k, v lua.LValue) {
				key, ok := k.(lua.LString)
				val, yes := v.(lua.LString)
				if !ok || !yes || key == "" || strings.ContainsAny(string(key), "=\x00") || strings.ContainsRune(string(val), 0) {
					err = fmt.Errorf("env must contain valid variable names and string values")
					return
				}
				m.env[string(key)] = string(val)
			})
			if err != nil {
				return nil, err
			}
		}
		return m, nil
	}
	if !moduleName.MatchString(m.module) {
		return nil, fmt.Errorf("invalid Lua module name %q", m.module)
	}
	base := filepath.Join(r.dir, strings.ReplaceAll(m.module, ".", string(filepath.Separator)))
	for _, path := range []string{base + ".lua", filepath.Join(base, "init.lua")} {
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			m.path = path
			return m, nil
		}
	}
	return nil, fmt.Errorf("module %q not found in %s", m.module, r.dir)
}

func (c *Config) loadModules() {
	if c.Failed || !c.opts.LoadBlockPlugins {
		return
	}
	for _, m := range c.modules {
		if m.disabled || len(m.command) != 0 {
			continue
		}
		if err := c.RestartModule(m.name); err != nil {
			m.failure = err.Error()
			c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "warning", Source: m.source, Message: "plugin " + m.name + ": " + err.Error()})
		} else if pc := m.current; pc != nil {
			c.Diagnostics = append(c.Diagnostics, pc.Diagnostics...)
		}
	}
}

func (c *Config) RestartModule(name string) error {
	for _, m := range c.modules {
		if m.name != name {
			continue
		}
		m.restart.Lock()
		defer m.restart.Unlock()
		if m.disabled {
			return fmt.Errorf("plugin %q is disabled", name)
		}
		if m.path == "" {
			return fmt.Errorf("plugin %q is managed by the server", name)
		}
		src, more, err := clientcore.ReadRegularFile(m.path, maxRepBytes)
		if err != nil {
			return err
		}
		if more {
			return fmt.Errorf("module exceeds the file limit")
		}
		opts := c.opts
		opts.LoadBlockPlugins = false
		pc := newConfig(m.path, opts)
		pc.plugin, pc.parent, pc.module, pc.Exists = m.name, c, m, true
		pc.dir = c.dir
		pc.run(m.path, string(src))
		pc.validateBlockCreators()
		if pc.Failed || len(pc.blockTypes) == 0 {
			pc.Close()
			for _, d := range pc.Diagnostics {
				if d.Severity == "error" {
					return fmt.Errorf("%s", d.Message)
				}
			}
			return fmt.Errorf("module did not register a block type")
		}
		c.pmu.Lock()
		if c.retired {
			c.pmu.Unlock()
			pc.Close()
			return fmt.Errorf("configuration retired")
		}
		for _, other := range c.modules {
			if other == m || other.current == nil {
				continue
			}
			for _, a := range other.current.blockTypes {
				for _, b := range pc.blockTypes {
					if a.Creator == b.Creator {
						c.pmu.Unlock()
						pc.Close()
						return fmt.Errorf("creator %q is already registered", a.Creator)
					}
				}
			}
		}
		old := m.current
		m.current = pc
		m.failure = ""
		caller := c.moduleCaller
		c.pmu.Unlock()
		if caller != nil {
			pc.activateTimers(caller(m.name))
		}
		if old != nil {
			old.Close()
		}
		return nil
	}
	return fmt.Errorf("no plugin named %q", name)
}

func (c *Config) BlockTypes() []*BlockType {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	var out []*BlockType
	for _, m := range c.modules {
		if pc := m.current; pc != nil {
			out = append(out, pc.blockTypes...)
		}
	}
	return out
}

func (c *Config) activateModules(caller func(string) Caller) {
	c.pmu.Lock()
	if c.retired {
		c.pmu.Unlock()
		return
	}
	c.moduleCaller = caller
	var modules []*Config
	for _, m := range c.modules {
		if m.current != nil {
			modules = append(modules, m.current)
		}
	}
	c.pmu.Unlock()
	for _, pc := range modules {
		pc.activateTimers(caller(pc.plugin))
	}
}

func (c *Config) retireModules() {
	c.pmu.Lock()
	var active []*Config
	for _, m := range c.modules {
		if m.current != nil {
			active = append(active, m.current)
			m.current = nil
		}
	}
	c.pmu.Unlock()
	for _, pc := range active {
		pc.Close()
	}
}

func (m *moduleSpec) info() Plugin {
	program := ""
	if len(m.command) > 0 {
		program = m.command[0]
	}
	enabled := !m.disabled
	return Plugin{Name: m.name, Source: m.source, Module: m.module, ModuleFile: m.path, Program: &program, Enabled: &enabled, Err: m.failure}
}

// ProgramPlugin is only for the process launcher. Do not serialize it
// into the public configuration or plugin inventory.
type ProgramPlugin struct {
	Name     string
	Command  []string
	Env      map[string]string
	Settings any
}

// ProgramPlugins returns immutable declarations, without running anything.
func (c *Config) ProgramPlugins() []ProgramPlugin {
	var list []ProgramPlugin
	for _, m := range c.modules {
		if len(m.command) > 0 && !m.disabled && !c.Failed && c.opts.LoadBlockPlugins {
			list = append(list, ProgramPlugin{m.name, m.command, m.env, m.settings})
		}
	}
	return list
}
