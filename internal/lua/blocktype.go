// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

// BlockType is immutable after a module has loaded. Only the module
// coroutine may inspect its Lua values.
type BlockType struct {
	Name, Creator, Flavor, Title, Description, Plugin string
	Options                                           any
	Methods                                           []*BlockMethod
	owner                                             *Config
	def                                               *lua.LTable
	create, draw, key, close                          *lua.LFunction
}

type BlockMethod struct {
	Name, Title, Description, Category, Hint string
	Priority                                 int
	Keys                                     []string
	Repeats, NoPalette                       bool
	Args, Output                             any
	run, when, checked                       *lua.LFunction
}

func (d *BlockType) Lookup(name string) *BlockMethod {
	for _, m := range d.Methods {
		if m.Name == name {
			return m
		}
	}
	return nil
}

func (d *BlockType) Validate(raw json.RawMessage) error {
	_, err := checkedObject(d.Options, raw)
	return err
}

func checkedObject(schema any, raw json.RawMessage) (map[string]any, error) {
	var a map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("expected a JSON object: %w", err)
		}
	}
	if a == nil {
		a = map[string]any{}
	}
	if msg := checkArgs(schema, a); msg != "" {
		return nil, fmt.Errorf("%s", msg)
	}
	return a, nil
}

func (r *runtime) blockType(L *lua.LState) int {
	if !r.loading {
		L.RaiseError("rex.block_type can only be used while loading a plugin")
	}
	t := L.CheckTable(1)
	d, err := r.parseType(t)
	if err != nil {
		r.diag("error", "rex.block_type: "+err.Error())
		return 0
	}
	c := r.cfg
	for _, old := range c.blockTypes {
		if old.Name == d.Name {
			r.diag("error", "rex.block_type: duplicate "+d.Name)
			return 0
		}
	}
	c.blockTypes = append(c.blockTypes, d)
	return 0
}

func (r *runtime) parseType(t *lua.LTable) (*BlockType, error) {
	d := &BlockType{
		Name:        stringField(t, "name"),
		Title:       stringField(t, "title"),
		Description: stringField(t, "description"),
		Plugin:      r.cfg.plugin,
		def:         t,
		owner:       r.cfg,
		Options:     true,
	}
	if t.RawGetString("keys") != lua.LNil {
		return nil, fmt.Errorf("put keys on a titled method, or handle input in key(self, event)")
	}
	dot := strings.LastIndexByte(d.Name, '.')
	if dot < 0 || strings.Count(d.Name, ".") < 2 || !moduleName.MatchString(d.Name) || strings.HasPrefix(d.Name, "com.superlogical.") {
		return nil, fmt.Errorf("invalid or reserved name %q; supply a creator and a flavor", d.Name)
	}
	d.Creator, d.Flavor = d.Name[:dot], d.Name[dot+1:]
	if d.Title == "" {
		return nil, fmt.Errorf("%s requires a title", d.Name)
	}
	if d.Description == "" {
		d.Description = d.Title
	}
	if opt := t.RawGetString("options"); opt != lua.LNil {
		schema, err := argsSchema(opt)
		if err != nil {
			return nil, err
		}
		d.Options = schema
	}
	for name, ptr := range map[string]**lua.LFunction{"create": &d.create, "draw": &d.draw, "key": &d.key, "close": &d.close} {
		if v := t.RawGetString(name); v != lua.LNil {
			fn, ok := v.(*lua.LFunction)
			if !ok {
				return nil, fmt.Errorf("%s must be a function", name)
			}
			*ptr = fn
		}
	}
	if v := t.RawGetString("methods"); v != lua.LNil {
		ms, ok := v.(*lua.LTable)
		if !ok {
			return nil, fmt.Errorf("expected a methods table")
		}
		// Next visits named fields in insertion order. Declaration order
		// decides the first visible action when multiple methods share a key.
		for k, v := ms.Next(lua.LNil); k != lua.LNil; k, v = ms.Next(k) {
			name := k.String()
			if !validActionName(name) || name == "menu" {
				return nil, fmt.Errorf("invalid or reserved method %q", name)
			}
			m, err := r.parseBlockMethod(name, v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if !d.Screen() && len(m.Keys) > 0 {
				r.diag("warning", "rex.block_type: ignored keys on a method without a screen: "+name)
				m.Keys = nil
			}
			d.Methods = append(d.Methods, m)
		}
	}
	if hook := t.RawGetString("menu"); hook != lua.LNil {
		menu, ok := hook.(*lua.LFunction)
		if !ok {
			return nil, fmt.Errorf("menu must be a function")
		}
		d.Methods = append(d.Methods, &BlockMethod{Name: "menu", Description: "Context actions for a cell or the current selection.", run: menu})
	}

	if d.Lookup("shortcuts") != nil {
		return d, nil
	}
	for _, m := range d.Methods {
		if len(m.Keys) > 0 {
			d.Methods = append(d.Methods, &BlockMethod{
				Name:        "shortcuts",
				Title:       "Keyboard Shortcuts",
				Description: "Show available commands and their keys.",
				Keys:        []string{"?"},
				NoPalette:   true,
				Hint:        "help",
				Priority:    -1,
			})
			break
		}
	}
	return d, nil
}

func (r *runtime) parseBlockMethod(name string, v lua.LValue) (*BlockMethod, error) {
	m := &BlockMethod{Name: name}
	if fn, ok := v.(*lua.LFunction); ok {
		m.run = fn
		return m, nil
	}
	t, ok := v.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("expected a method definition")
	}
	for k, ptr := range map[string]**lua.LFunction{"run": &m.run, "when": &m.when, "checked": &m.checked} {
		if val := t.RawGetString(k); val != lua.LNil {
			f, ok := val.(*lua.LFunction)
			if !ok {
				return nil, fmt.Errorf("%s must be a function", k)
			}
			*ptr = f
		}
	}
	if m.run == nil {
		return nil, fmt.Errorf("missing run function")
	}
	m.Title = stringField(t, "title")
	m.Description = stringField(t, "description")
	m.Category = stringField(t, "category")
	m.Hint = stringField(t, "hint")
	if n, ok := t.RawGetString("hint_priority").(lua.LNumber); ok {
		m.Priority = int(n)
	}
	m.Repeats = t.RawGetString("repeats") == lua.LTrue
	m.NoPalette = t.RawGetString("palette") == lua.LFalse
	keys, err := luaStrings(t.RawGetString("keys"))
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 && m.Title == "" {
		return nil, fmt.Errorf("keys require a title")
	}
	for _, key := range keys {
		k, err := clientcore.BlockKey(key, false)
		if err != nil {
			r.diag("warning", fmt.Sprintf("rex.block_type: methods.%s ignores %q: %v", name, key, err))
			continue
		}
		if slices.Contains(m.Keys, k) {
			return nil, fmt.Errorf("duplicate key %q", k)
		}
		m.Keys = append(m.Keys, k)
	}
	for k, ptr := range map[string]*any{"args": &m.Args, "output": &m.Output} {
		if opt := t.RawGetString(k); opt != lua.LNil {
			schema, e := argsSchema(opt)
			if e != nil {
				return nil, e
			}
			*ptr = schema
		}
	}
	return m, nil
}

func (d *BlockType) HasKeyHandler() bool { return d.key != nil }

// Screen reports whether this flavor draws a terminal surface.
func (d *BlockType) Screen() bool { return d.draw != nil }

// AutomaticHelp distinguishes the generated shortcut list from a plugin
// method which supplies its own result for the same name.
func (m *BlockMethod) AutomaticHelp() bool {
	return m != nil && m.Name == "shortcuts" && m.run == nil
}

// Validate after loading the module. One drawing flavor reserves terminal
// method names for every flavor of the same creator, in either load order.
// Transfers and drops can still belong to the plugin itself.
func (c *Config) validateBlockCreators() {
	draws := make(map[string]bool)
	for _, d := range c.blockTypes {
		if d.Screen() {
			draws[d.Creator] = true
		}
	}
	c.blockTypes = slices.DeleteFunc(c.blockTypes, func(d *BlockType) bool {
		if !draws[d.Creator] {
			return false
		}
		for _, m := range d.Methods {
			switch m.Name {
			case "blob_read", "clear", "clipboard_read", "format", "input", "input_mode",
				"list_dir", "modes", "ports", "process", "program_resume_records", "program_status",
				"pwd", "reset", "resize", "set_theme", "size", "title", "write":
				c.Diagnostics = append(c.Diagnostics, Diagnostic{Severity: "error",
					Message: fmt.Sprintf("rex.block_type: %s.%s conflicts with a terminal method", d.Name, m.Name)})
				return true
			}
		}
		return false
	})
}
