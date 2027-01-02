// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type programAction struct {
	method string
	repeat bool
}

type pluginKey struct {
	Key     string          `json:"key"`
	Action  string          `json:"action"`
	Default bool            `json:"default,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
}

func (d *programCreator) indexActions() error {
	var api struct {
		Methods map[string]struct {
			Actions []struct {
				Name    string
				Repeats bool
			}
		}
		Keys []actionKey
	}
	if err := json.Unmarshal(d.api, &api); err != nil {
		return fmt.Errorf("invalid methods in plugin API")
	}
	d.actions = map[string]programAction{}
	d.keys = api.Keys
	for name, m := range api.Methods {
		for _, a := range m.Actions {
			if a.Name == "" {
				a.Name = name
			}
			if !methodIdent.MatchString(a.Name) || d.actions[a.Name].method != "" {
				return fmt.Errorf("invalid or duplicate action %q", a.Name)
			}
			d.actions[a.Name] = programAction{method: name, repeat: a.Repeats}
		}
	}
	return nil
}

// Send only overrides. An empty payload restores the original map.
func (d *programCreator) overrides(cfg *nlua.Config, layers *ownerKeys) []pluginKey {
	if cfg == nil {
		return nil
	}
	keys := buildBindings(cfg, layers, false).effective(d.name, d.keys)
	if slices.Equal(keys, d.keys) {
		return nil
	}
	result := make([]pluginKey, 0, len(keys))
	for _, k := range keys {
		result = append(result, pluginKey{Key: k.Key, Action: k.Action, Default: !k.bound, Args: json.RawMessage(k.args)})
	}
	return result
}

// Called with the tree lock. Replay on a new process even if the shortcut
// list was unchanged during a restart.
func (x *externalBlock) refreshKeys(force bool) {
	d := x.s.programIndex().creators[x.b.Creator]
	if d == nil || x.proc.Load() == nil {
		return
	}
	cfg := x.s.configState().current.Load()
	keys := d.overrides(cfg, x.ownerKeys.Load())
	now := ""
	body := o()
	if keys != nil {
		body = o("keys", keys)
		now = string(rawJSON(body))
	}
	if (force && now != "") || now != x.lastKeys {
		x.event("keys_changed", body)
	}
	x.lastKeys = now
}

func (s *Server) updateProgramKeys() {
	if len(s.programIndex().creators) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		for _, b := range sess.allBlocks() {
			if x := b.external; x != nil {
				x.refreshKeys(false)
			}
		}
	}
}

func (x *externalBlock) key(c *conn, k keyenc.Key) bool {
	d := x.s.programIndex().creators[x.b.Creator]
	if d == nil {
		return false
	}
	keys := d.overrides(x.s.configState().current.Load(), x.ownerKeys.Load())
	if len(keys) == 0 {
		return false
	}
	names := clientcore.KeyNames(clientcore.KeyEvent(k))
	for _, bind := range keys {
		if bind.Default || !names.Has(bind.Key) && k.Text != bind.Key {
			continue
		}
		a, ok := d.actions[bind.Action]
		if !ok {
			continue
		}
		if k.Action == "release" || k.Action == "repeat" && !a.repeat {
			return true
		}
		_, e := x.callAction(c, a.method, bind.Action, rawJSON(bind.Args))
		return e == nil
	}
	return false
}

func (s *Server) externalAction(c *conn, d *programCreator, method, action, sid, bid string, raw, args json.RawMessage) (any, *proto.Error) {
	// Actions must obey the same attachment and creator checks as direct calls.
	if e := s.routeSession(c, readFields(raw)); e != nil {
		return nil, e
	}
	s.mu.Lock()
	_, b, _, e := s.lookupBlock(blockReq{SessionID: sid, BlockID: bid})
	s.mu.Unlock()
	if e != nil {
		return nil, e
	}
	if b.Creator != d.name || b.external == nil {
		return nil, proto.Errorf("conflict", "action %q is for %s blocks", action, d.name)
	}
	return b.external.callAction(c, method, action, args)
}

func nonemptyResult(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case json.RawMessage:
		return len(x) > 0 && strings.TrimSpace(string(x)) != "null"
	case obj:
		return len(x) > 0
	}
	return true
}
