// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

// knownMethods are the methods the reference API defines. Those nemo has not
// implemented answer not_supported instead of method_not_found (SRV-API-001).
var localMethods = map[string]bool{"nemo.pair.join": true, "nemo.pair.complete": true, "nemo.pair.here": true}

var knownMethods = func() map[string]bool {
	m := map[string]bool{}
	entries, _ := fs.ReadDir(apispec.FS, "methods")
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		m[name] = true
		var spec struct {
			Local bool `json:"local"`
		}
		b, err := fs.ReadFile(apispec.FS, path.Join("methods", e.Name()))
		if err != nil || json.Unmarshal(b, &spec) != nil {
			panic("invalid embedded method schema: " + name)
		}
		if spec.Local {
			localMethods[name] = true
		}
	}
	return m
}()

var (
	helpOnce  sync.Once
	helpBytes []byte
)

// helpJSON lists every implemented method with its schemas (SRV-API-001).
func helpJSON() []byte {
	helpOnce.Do(func() {
		var names []string
		for n := range methods {
			names = append(names, n)
		}
		sort.Strings(names)
		out := []json.RawMessage{}
		for _, n := range names {
			b, err := fs.ReadFile(apispec.FS, path.Join("methods", n+".json"))
			if err != nil {
				b, _ = json.Marshal(o("name", n, "invoke", map[string]string{"method": n}))
			}
			out = append(out, withDescription(b, methodDescriptions[n]))
		}
		helpBytes, _ = json.Marshal(o("http", map[string]string{
			"help_path": "/api/help", "control_path": "/api/control", "data_path": "/api/data",
		}, "methods", out, "block_types", blockTypesHelp()))
	})
	return helpBytes
}

var (
	sessionHelpOnce  sync.Once
	sessionHelpBytes []byte
)

// sessionHelpJSON lists, in the reference's order and with its schemas for
// this view, the session methods nemo implements (SRV-API-004).
func sessionHelpJSON() []byte {
	sessionHelpOnce.Do(func() {
		var spec struct {
			HTTP    map[string]string `json:"http"`
			Methods []json.RawMessage `json:"methods"`
		}
		b, _ := fs.ReadFile(apispec.FS, "session_help.json")
		_ = json.Unmarshal(b, &spec)
		out := []json.RawMessage{}
		for _, m := range spec.Methods {
			var n struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(m, &n) != nil || methods[n.Name] == nil {
				continue
			}
			out = append(out, withDescription(m, methodDescriptions[n.Name]))
		}
		// The paths in the reference's order; the spec file sorts keys.
		var paths obj
		for _, k := range []string{"help_path", "control_path", "llms_txt_path", "llms_html_path"} {
			paths = append(paths, kv{k, spec.HTTP[k]})
		}
		sessionHelpBytes, _ = json.Marshal(o("http", paths, "methods", out, "block_types", blockTypesHelp()))
	})
	return sessionHelpBytes
}

// blockMethodSpec is the structure spec/api keeps of one block method.
type blockMethodSpec struct {
	Name    string          `json:"name"`
	Invoke  json.RawMessage `json:"invoke"`
	Args    json.RawMessage `json:"args_schema"`
	Output  json.RawMessage `json:"output_schema"`
	Actions []struct {
		Name      string `json:"name"`
		Category  string
		Repeats   bool
		NoPalette bool `json:"no_palette"`
	} `json:"actions"`
}

// terminalMethods reads the terminal block methods of spec/api, by name.
func terminalMethods() []blockMethodSpec { return creatorMethods(TerminalCreator) }

// creatorMethods reads a block type's methods from spec/api, by name.
func readCreatorMethods(creator string) []blockMethodSpec {
	dir := path.Join("blocks", creator)
	entries, _ := fs.ReadDir(apispec.FS, dir)
	var out []blockMethodSpec
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "_") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(apispec.FS, path.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m blockMethodSpec
		if json.Unmarshal(b, &m) == nil && m.Name != "" {
			out = append(out, m)
		}
	}
	return out
}

// actionsJSON is the "actions" list of a block method: each action's name
// and category from spec/api, its title as the reference shows it, and
// nemo's own description and search keywords (TREE-M-BLOCKS-002).
func (m blockMethodSpec) actionsJSON() []any {
	out := []any{}
	for _, a := range m.Actions {
		t := blockActionText[a.Name]
		v := o("name", a.Name, "title", actionTitle(a.Name))
		desc := t.description
		if desc == "" {
			desc = actionTitle(a.Name) + "."
		}
		v = append(v, kv{"description", desc})
		if a.Category != "" {
			v = append(v, kv{"category", a.Category})
		}
		if t.keywords != "" {
			v = append(v, kv{"keywords", t.keywords})
		}
		if a.Repeats {
			v = append(v, kv{"repeats", true})
		}
		if a.NoPalette {
			v = append(v, kv{"no_palette", true})
		}
		out = append(out, v)
	}
	return out
}

// terminalAPI is the api object describe_block returns for terminal blocks
// (TREE-M-BLOCKS-002): per method its description (nemo's own words),
// input_schema, output_schema and, when it offers any, actions.
func terminalAPI() map[string]any { return creatorAPI(TerminalCreator) }

// creatorAPI is a block type's "api" object: its events and its methods,
// with nemo's descriptions and the schemas spec/api records
// (SRV-CREATOR-001, TREE-M-DESCRIBE-001).
func creatorAPI(creator string) map[string]any {
	return apiFor(creator, true)
}
func apiFor(creator string, preview bool) map[string]any {
	api := map[string]any{}
	cat := catalog()[creator]
	if len(cat.events) > 0 {
		api["events"] = cat.events
	}
	if preview && len(cat.keys) > 0 {
		api["keys"] = cat.keys
	}
	ms := map[string]any{}
	for _, m := range creatorMethods(creator) {
		entry := o("description", methodDescription(creator, m.Name), "input_schema", orEmptySchema(m.Args), "output_schema", orEmptySchema(m.Output))
		if len(m.Actions) > 0 && (preview || creator == TerminalCreator) {
			entry = append(entry, kv{"actions", m.actionsJSON()})
		}
		ms[m.Name] = entry
	}
	api["methods"] = ms
	return api
}

// orEmptySchema is a schema, or the empty-object schema when there is none.
func orEmptySchema(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage(`{"additionalProperties":false,"type":"object"}`)
	}
	return r
}

// withDescription puts "name", "description" and "invoke" first in a method
// entry, as the reference orders them, keeping the other keys in their
// order (SRV-API-003).
func withDescription(entry []byte, desc string) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(entry))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return entry
	}
	out := obj{{"name", nil}, {"description", desc}, {"invoke", nil}}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return entry
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return entry
		}
		switch k {
		case "description":
		case "name":
			out[0].v = v
		case "invoke":
			out[2].v = v
		default:
			out = append(out, kv{k, v})
		}
	}
	if out[2].v == nil {
		out = slices.Delete(out, 2, 3)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return entry
	}
	return b
}
