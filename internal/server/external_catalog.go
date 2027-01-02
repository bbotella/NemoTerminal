// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bbotella/NemoTerminal/internal/blockplugin"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
)

// Program launch, stop, retry and reload are serialized. API readers
// only consult immutable published metadata, including under Server.mu.
type programManager struct {
	mu         sync.Mutex
	items      map[string]*program
	closed     bool
	generation int64
	restarts   map[string]int
	index      atomic.Pointer[programIndex]
}

type program struct {
	spec     nlua.ProgramPlugin
	proc     *blockplugin.Process
	creators []*programCreator
	failures int
	starts   int
	reason   string
}

type programIndex struct {
	hasLua     bool
	generation int64
	entries    []any
	creators   map[string]*programCreator
	flavors    map[string]*programCreator
	status     []any
}

type programCreator struct {
	actions      map[string]programAction
	keys         []actionKey
	name, plugin string
	proc         *blockplugin.Process
	fields       map[string]any
	flavors      map[string]blockFlavor
	methods      map[string]any
	api          json.RawMessage
}

var creatorIdent = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)+$`)
var methodIdent = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func (s *Server) programIndex() *programIndex {
	if idx := s.programs.index.Load(); idx != nil {
		return idx
	}
	return &programIndex{}
}

func (s *Server) parseProgram(name string, proc *blockplugin.Process) ([]*programCreator, error) {
	seen := map[string]bool{}
	for _, d := range s.moduleTypes() {
		seen[d.Creator] = true
	}
	for key, item := range s.programs.items {
		if key != name {
			for _, d := range item.creators {
				seen[d.name] = true
			}
		}
	}
	var list []*programCreator
	for _, raw := range proc.Welcome.Creators {
		var v struct {
			Name    string
			Flavors []blockFlavor
			API     json.RawMessage
		}
		if json.Unmarshal(raw, &v) != nil || !creatorIdent.MatchString(v.Name) || len(v.Flavors) == 0 ||
			seen[v.Name] || knownCreators()[v.Name] || strings.HasPrefix(v.Name, "com.superlogical.") {
			return nil, fmt.Errorf("invalid or conflicting plugin creator")
		}
		seen[v.Name] = true
		d := &programCreator{name: v.Name, plugin: name, proc: proc, flavors: map[string]blockFlavor{}, api: v.API}
		for _, f := range v.Flavors {
			if !methodIdent.MatchString(f.Name) || f.Flavor != v.Name+"."+f.Name || d.flavors[f.Flavor].Name != "" {
				return nil, fmt.Errorf("invalid plugin flavor")
			}
			d.flavors[f.Flavor] = f
		}
		if len(d.api) == 0 || string(d.api) == "null" {
			d.api = json.RawMessage(`{"methods":{}}`)
		}
		api := d.blockAPI()
		d.methods, _ = api["methods"].(map[string]any)
		for method, v := range d.methods {
			if _, ok := v.(map[string]any); !ok || !methodIdent.MatchString(method) {
				return nil, fmt.Errorf("invalid plugin method")
			}
		}
		if e := d.indexActions(); e != nil {
			return nil, e
		}
		var supplied map[string]any
		_ = json.Unmarshal(raw, &supplied)
		d.fields = map[string]any{"name": v.Name, "plugin": name, "host_id": s.hostID, "api": d.api}
		for _, k := range []string{"flavors", "title", "description"} {
			if val, ok := supplied[k]; ok {
				d.fields[k] = val
			}
		}
		list = append(list, d)
	}
	return list, nil
}

func (d *programCreator) blockAPI() map[string]any {
	var api map[string]any
	_ = json.Unmarshal(d.api, &api)
	if api == nil {
		api = map[string]any{}
	}
	if _, ok := api["methods"].(map[string]any); !ok {
		api["methods"] = map[string]any{}
	}
	return api
}

func (s *Server) publishPrograms() {
	m := &s.programs
	idx := &programIndex{creators: map[string]*programCreator{}, flavors: map[string]*programCreator{}}
	types := s.moduleTypes()
	idx.hasLua = len(types) > 0
	idx.entries = s.moduleCreators(types)
	modules := map[string][]string{}
	var names []string
	for _, d := range types {
		if _, ok := modules[d.Plugin]; !ok {
			names = append(names, d.Plugin)
		}
		if !slices.Contains(modules[d.Plugin], d.Creator) {
			modules[d.Plugin] = append(modules[d.Plugin], d.Creator)
		}
	}
	for k := range m.items {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		item := o("name", k)
		if creators, ok := modules[k]; ok {
			slices.Sort(creators)
			item = append(item, kv{"pid", os.Getpid()}, kv{"version", s.cfg.Version})
			if n := m.restarts[k]; n > 0 {
				item = append(item, kv{"restarts", n})
			}
			idx.status = append(idx.status, append(item, kv{"creators", creators}))
			continue
		}
		pg := m.items[k]
		var creators []string
		for _, d := range pg.creators {
			creators = append(creators, d.name)
			visible := d
			if pg.proc == nil {
				clone := *d
				clone.proc = nil
				clone.fields = make(map[string]any)
				for key, val := range d.fields {
					clone.fields[key] = val
				}
				clone.fields["availability"] = o("reason", pg.reason)
				visible = &clone
			}
			idx.entries = append(idx.entries, visible.fields)
			idx.creators[d.name] = visible
			for f := range d.flavors {
				idx.flavors[f] = visible
			}
		}
		if pg.proc != nil {
			item = append(item, kv{"pid", pg.proc.PID}, kv{"version", pg.proc.Welcome.Version})
		} else {
			item = append(item, kv{"state", pg.reason})
		}
		if pg.starts > 1 {
			item = append(item, kv{"restarts", pg.starts - 1})
		}
		if len(creators) > 0 {
			item = append(item, kv{"creators", creators})
		}
		idx.status = append(idx.status, item)
	}
	sortCreators(idx.entries)
	old := s.programIndex()
	changed := !reflect.DeepEqual(old.entries, idx.entries)
	if changed {
		m.generation++
	}
	idx.generation = m.generation
	m.index.Store(idx)
	if !changed && reflect.DeepEqual(old.status, idx.status) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		c.sendEvent(o("type", "plugins_changed", "payload", o("generation", m.generation)))
		if changed {
			c.sendEvent(o("type", "block_creators_changed", "payload", o("generation", m.generation)))
		}
	}
}

func (s *Server) programActions() []nlua.KeymapAction {
	var actions []nlua.KeymapAction
	for _, d := range s.programIndex().creators {
		var api struct {
			Methods map[string]struct {
				Input   any `json:"input_schema"`
				Actions []struct {
					Name, Title, Description, Category string
					Repeats                            bool
					NoPalette                          bool `json:"no_palette"`
				}
			}
			Keys []actionKey
		}
		_ = json.Unmarshal(d.api, &api)
		for method, def := range api.Methods {
			for _, a := range def.Actions {
				if a.Name == "" {
					a.Name = method
				}
				k := nlua.KeymapAction{
					Name:        d.name + "." + a.Name,
					Kind:        "block",
					Title:       a.Title,
					Description: a.Description,
					Category:    a.Category,
					Repeats:     a.Repeats,
					NoPalette:   a.NoPalette,
					Args:        def.Input,
				}
				for _, pair := range api.Keys {
					if pair.Action == a.Name {
						k.Keys = append(k.Keys, nlua.ActionKey{Key: pair.Key})
					}
				}
				actions = append(actions, k)
			}
		}
	}
	slices.SortFunc(actions, func(a, b nlua.KeymapAction) int { return strings.Compare(a.Name, b.Name) })
	return actions
}
