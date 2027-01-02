// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/localipc"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func (s *Server) moduleTypes() []*nlua.BlockType {
	cfg := s.configuration.current.Load()
	if cfg == nil {
		return nil
	}
	return cfg.BlockTypes()
}

func (s *Server) findType(flavor string) *nlua.BlockType {
	for _, d := range s.moduleTypes() {
		if d.Name == flavor {
			return d
		}
	}
	return nil
}

func (s *Server) pluginMethod(creator, method string) (known, defined bool) {
	if d := s.programIndex().creators[creator]; d != nil {
		_, ok := d.methods[method]
		return true, ok
	}
	if !strings.Contains(creator, ".") {
		return
	}
	for _, d := range s.moduleTypes() {
		if d.Creator != creator {
			continue
		}
		known = true
		if d.Lookup(method) != nil {
			return true, true
		}
	}
	return
}

func moduleKeys(d *nlua.BlockType) []actionKey {
	var out []actionKey
	for _, m := range d.Methods {
		for _, k := range m.Keys {
			out = append(out, actionKey{Key: k, Action: m.Name})
		}
	}
	return out
}

// Group by creator in declaration order. The public catalog is shared,
// but execution always consults the target block's own type.
func moduleAPI(types []*nlua.BlockType, creator string) map[string]any {
	ms := map[string]any{}
	var keys []actionKey
	for _, d := range types {
		if d.Creator != creator {
			continue
		}
		for _, k := range moduleKeys(d) {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		for _, m := range d.Methods {
			if _, done := ms[m.Name]; done {
				continue
			}
			e := map[string]any{}
			if m.Description != "" {
				e["description"] = m.Description
			}
			// Lua menus and generated help expose the same cell and
			// shortcut schemas as the built-in browser.
			if m.Name == "menu" || m.AutomaticHelp() {
				for _, shared := range creatorMethods(FSCreator) {
					if shared.Name == m.Name {
						e["input_schema"] = shared.Args
						e["output_schema"] = shared.Output
						break
					}
				}
			}
			if m.Args != nil {
				e["input_schema"] = m.Args
			}
			if m.Output != nil {
				e["output_schema"] = m.Output
			}
			if m.Title != "" {
				a := map[string]any{"name": m.Name, "title": m.Title}
				if m.Description != "" {
					a["description"] = m.Description
				}
				if m.Category != "" {
					a["category"] = m.Category
				}
				if m.NoPalette {
					a["no_palette"] = true
				}
				if m.Repeats {
					a["repeats"] = true
				}
				e["actions"] = []any{a}
			}
			ms[m.Name] = e
		}
	}
	api := map[string]any{"methods": ms}
	if len(keys) > 0 {
		api["keys"] = keys
	}
	return api
}

func (s *Server) blockAPI(b *Block, preview bool) map[string]any {
	if b.remote != nil && b.remote.api != nil {
		return b.remote.api
	}
	var api map[string]any
	if b.external != nil {
		d := s.programIndex().flavors[b.Flavor]
		if d == nil {
			d = &programCreator{api: b.external.api}
		}
		api = d.blockAPI()
	} else if b.term != nil && b.term.ui != nil && b.term.ui.isLua() {
		api = moduleAPI(s.moduleTypes(), b.Creator)
	} else {
		api = apiFor(b.Creator, preview)
	}
	if !b.hasTerminalUI() || b.term.ui == nil {
		return api
	}
	// Terminal-backed panels have the common viewport API, without a
	// shell's child, transfer and resume operations. A panel's own methods win.
	methods := api["methods"].(map[string]any)
	terminal := apiFor(TerminalCreator, true)["methods"].(map[string]any)
	for _, name := range panelMethods {
		if _, ok := methods[name]; !ok {
			methods[name] = terminal[name]
		}
	}
	events := map[string]json.RawMessage{}
	if ev, ok := api["events"].(json.RawMessage); ok {
		_ = json.Unmarshal(ev, &events)
	}
	for k, v := range panelEvents {
		events[k] = v
	}
	api["events"] = events
	return api
}

var panelMethods = []string{
	"blob_read", "clipboard_read", "format", "input", "modes", "process", "program_status",
	"pwd", "resize", "set_theme", "size", "title", "write",
}

var panelEvents = func() map[string]json.RawMessage {
	var v map[string]json.RawMessage
	_ = json.Unmarshal(catalog()[TerminalCreator].events, &v)
	keep := map[string]json.RawMessage{}
	for _, name := range []string{
		"bell", "clipboard_written", "desktop_notification", "progress_report", "pwd_changed",
		"selection_copied", "size_changed", "title_changed", "url_clicked",
	} {
		if e, ok := v[name]; ok {
			keep[name] = e
		}
	}
	return keep
}()

func (s *Server) moduleCreators(types []*nlua.BlockType) []any {
	var out []any
	seen := map[string]bool{}
	for _, d := range types {
		if seen[d.Creator] {
			continue
		}
		seen[d.Creator] = true
		var siblings []*nlua.BlockType
		for _, f := range types {
			if f.Creator == d.Creator {
				siblings = append(siblings, f)
			}
		}
		slices.SortFunc(siblings, func(a, b *nlua.BlockType) int { return strings.Compare(a.Flavor, b.Flavor) })
		flavors := make([]obj, 0, len(siblings))
		for _, f := range siblings {
			entry := o("name", f.Flavor, "flavor", f.Name, "title", f.Title,
				"description", f.Description, "options_schema", f.Options)
			if f.Screen() {
				entry = append(entry, kv{"ui", []string{"terminal"}})
			}
			flavors = append(flavors, entry)
		}
		out = append(out, o("name", d.Creator, "title", d.Title, "description", d.Description,
			"host_id", s.hostID, "flavors", flavors,
			"api", moduleAPI(types, d.Creator), "plugin", d.Plugin))
	}
	return out
}

func (s *Server) mPluginRestart(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Name string `json:"name"`
	}
	if e := decode(payload, &req); e != nil {
		return nil, e
	}
	if req.Name == "" {
		return nil, proto.Errorf("bad_request", "name is required")
	}
	if c != nil && c.principal.Transport != "" && c.principal.Transport != localipc.Transport {
		return nil, proto.Errorf("refused", "plugin restart requires a local caller")
	}
	if ok, e := s.restartProgram(req.Name); ok {
		if e != nil {
			return nil, e
		}
		return o(), nil
	}
	good, _, _ := s.configState().snapshot()
	if err := good.RestartModule(req.Name); err != nil {
		code := "conflict"
		if strings.HasPrefix(err.Error(), "no plugin") {
			code = "not_found"
		}
		return nil, proto.Errorf(code, "%s", err)
	}
	m := &s.programs
	m.mu.Lock()
	if !m.closed {
		if m.restarts == nil {
			m.restarts = map[string]int{}
		}
		m.restarts[req.Name]++
		s.publishPrograms()
	}
	m.mu.Unlock()
	s.refreshPanels()
	return o(), nil
}

// Take a list under the tree lock. Keymaps and plugin code can call
// back into the server and must run after releasing the lock.
func (s *Server) refreshPanels() {
	s.mu.Lock()
	var list []*panel
	for _, sess := range s.sessions {
		for _, b := range sess.allBlocks() {
			if b.term != nil && b.term.ui != nil {
				list = append(list, b.term.ui)
			}
		}
	}
	s.mu.Unlock()
	for _, p := range list {
		p.refreshConfig()
	}
}

func (s *Server) serverActions(cfg *nlua.Config, preview bool) []nlua.KeymapAction {
	out := append(builtinActions(preview), s.programActions()...)
	seen := map[string]int{}
	for _, d := range cfg.BlockTypes() {
		for _, m := range d.Methods {
			name := d.Creator + "." + m.Name
			if idx, ok := seen[name]; ok {
				for _, k := range m.Keys {
					if !slices.ContainsFunc(out[idx].Keys, func(key nlua.ActionKey) bool { return key.Key == k }) {
						out[idx].Keys = append(out[idx].Keys, nlua.ActionKey{Key: k})
					}
				}
				continue
			}
			seen[name] = len(out)
			a := nlua.KeymapAction{
				Name:        name,
				Kind:        "block",
				Title:       m.Title,
				Description: m.Description,
				Category:    m.Category,
				Args:        m.Args,
				Repeats:     m.Repeats,
				NoPalette:   m.NoPalette,
			}
			for _, k := range m.Keys {
				a.Keys = append(a.Keys, nlua.ActionKey{Key: k})
			}
			out = append(out, a)
		}
	}
	return out
}
