// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"sync"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	apispec "github.com/bbotella/NemoTerminal/spec/api"
)

const (
	BrowserFlavor    = "com.superlogical.fs.browser"
	ViewerCreator    = "com.superlogical.viewer"
	ViewerFlavor     = ViewerCreator + ".file"
	AudioCreator     = "com.superlogical.audio"
	MicrophoneFlavor = AudioCreator + ".microphone"
	SpeakerFlavor    = AudioCreator + ".speaker"
)

type blockUI struct {
	UI   []string `json:"ui,omitempty"`
	Drag bool     `json:"drag,omitempty"`
	Drop []string `json:"drop,omitempty"`
}

type blockFlavor struct {
	Name    string          `json:"name"`
	Flavor  string          `json:"flavor"`
	Options json.RawMessage `json:"options_schema"`
	Open    json.RawMessage `json:"open,omitempty"`
	blockUI
}

type actionKey struct {
	// These fields belong to the effective keymap, not the advertised
	// defaults. Keep canonical JSON as a string to compare key sets.
	bound  bool
	args   string
	Key    string `json:"key"`
	Action string `json:"action"`
}

type catalogEntry struct {
	flavors []blockFlavor
	keys    []actionKey
	methods []blockMethodSpec
	events  json.RawMessage
}

// Parsed once, then read-only. Lists and metadata are shared by all
// clients and blocks. Client overrides work on private copies.
var catalog = sync.OnceValue(func() map[string]catalogEntry {
	out := map[string]catalogEntry{}
	for _, creator := range creatorNames() {
		read := func(name string) json.RawMessage {
			data, _ := fs.ReadFile(apispec.FS, path.Join("blocks", creator, name+".json"))
			return data
		}
		var entry catalogEntry
		_ = json.Unmarshal(read("_flavors"), &entry.flavors)
		_ = json.Unmarshal(read("_keys"), &entry.keys)
		entry.methods = readCreatorMethods(creator)
		entry.events = read("_events")
		out[creator] = entry
	}
	return out
})

func creatorMethods(creator string) []blockMethodSpec { return catalog()[creator].methods }

func flavorUI(creator, flavor string) blockUI {
	for _, f := range catalog()[creator].flavors {
		if f.Flavor == flavor {
			return f.blockUI
		}
	}
	return blockUI{}
}

func (a blockUI) fields() obj {
	var v obj
	if len(a.UI) > 0 {
		v = append(v, kv{"ui", a.UI})
	}
	if a.Drag {
		v = append(v, kv{"drag", true})
	}
	if len(a.Drop) > 0 {
		v = append(v, kv{"drop", a.Drop})
	}
	return v
}

func actionTitle(name string) string {
	if t := blockActionText[name].title; t != "" {
		return t
	}
	fields := strings.Split(name, "_")
	for i, w := range fields {
		if w != "" {
			fields[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(fields, " ")
}

func builtinActions(preview bool) []nlua.KeymapAction {
	var out []nlua.KeymapAction
	for _, creator := range creatorNames() {
		entry := catalog()[creator]
		for _, m := range entry.methods {
			a := nlua.KeymapAction{Name: creator + "." + m.Name, Kind: "block", Description: methodDescription(creator, m.Name)}
			if len(m.Actions) > 0 && (preview || creator == TerminalCreator) {
				action := m.Actions[0]
				t := blockActionText[action.Name]
				a.Name = creator + "." + action.Name
				a.Title = actionTitle(action.Name)
				if t.description != "" {
					a.Description = t.description
				}
				a.Category = action.Category
				a.Keywords = t.keywords
				a.Repeats = action.Repeats
				a.NoPalette = action.NoPalette
				if preview {
					for _, key := range entry.keys {
						if key.Action == action.Name {
							a.Keys = append(a.Keys, nlua.ActionKey{Key: key.Key})
						}
					}
				}
			}
			if preview || creator != TerminalCreator || len(m.Actions) == 0 {
				var sc nlua.Schema
				if json.Unmarshal(m.Args, &sc) != nil || sc == nil {
					sc = nlua.Schema{"type": "object", "additionalProperties": false}
				}
				a.Args = sc
			}
			out = append(out, a)
		}
	}
	return out
}
