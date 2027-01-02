// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"strings"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Immutable per connection. Keep defaults from the app separate from the
// keys a block itself handles. Only an explicit override is delivered to
// the block. The application can still handle its own defaults.
type ownerKeys struct {
	defaults, overrides []nlua.KeymapLayer
}

var emptyKeyLayers = &ownerKeys{}

// Under Server.mu, distinguish a missing client from a connected client
// which inherits its entire keymap from init.lua.
func (c *conn) keyLayers() *ownerKeys {
	if c == nil {
		return nil
	}
	if c.blockKeys == nil {
		return emptyKeyLayers
	}
	return c.blockKeys
}

func (s *Server) updateOwnerKeys(c *conn, req nlua.KeymapRequest) *ownerKeys {
	var keys *ownerKeys
	if len(req.Defaults)+len(req.Overrides) > 0 {
		keys = &ownerKeys{defaults: req.Defaults, overrides: req.Overrides}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.blockKeys == keys {
		return keys
	}
	c.blockKeys = keys
	for _, sess := range s.sessions {
		for _, b := range sess.allBlocks() {
			if b.owner == c {
				s.syncOwnerKeys(b)
			}
		}
	}
	return keys
}

// With s.mu held, publish only the immutable snapshot. The panel may
// already be in a callback that needs the tree lock.
func (s *Server) syncOwnerKeys(b *Block) {
	layers := b.owner.keyLayers()
	if x := b.external; x != nil {
		if x.ownerKeys.Swap(layers) != layers {
			x.refreshKeys(false)
		}
		return
	}
	if b.term == nil || b.term.ui == nil {
		return
	}
	if p := b.term.ui; p.ownerKeys.Swap(layers) != layers {
		go p.redraw()
	}
}

func (p *panel) syncKeysLocked() {
	if p.lastKeys != p.ownerKeys.Load() {
		p.setKeys()
	}
}

type actionBinding struct{ action, key string }

func layerBinding(action, mode string, keys []string) (actionBinding, bool) {
	if mode != "" || len(keys) != 1 || action == "" {
		return actionBinding{}, false
	}
	k, err := clientcore.BlockKey(keys[0], true)
	return actionBinding{action, k}, err == nil
}

// Merge each action's bindings once. An application binding or a key
// assigned to another creator never removes a block default. Keep other
// actions on this key for when the preferred action becomes hidden.
type bindingStack struct {
	explicit []actionBinding
	values   map[actionBinding]string
	removed  map[actionBinding]bool
}

func buildBindings(cfg *nlua.Config, owner *ownerKeys, app bool) *bindingStack {
	stack := &bindingStack{values: map[actionBinding]string{}, removed: map[actionBinding]bool{}}
	if owner != nil {
		stack.merge(owner.defaults, app)
	}
	if cfg != nil {
		for _, r := range cfg.Removals {
			if key := r.BlockKey(); key != "" && r.Action != "" {
				stack.remove(actionBinding{r.Action, key})
			}
		}
		seen := map[actionKey]bool{}
		for _, b := range cfg.Bindings {
			if b.BlockKey() == "" || b.Action == "" {
				continue
			}
			id := actionBinding{b.Action, b.BlockKey()}
			args := bindingArguments(b.Args)
			k := actionKey{Key: id.key, Action: id.action, args: args}
			if !seen[k] {
				stack.add(id, args)
				seen[k] = true
			}
		}
	}
	if owner != nil {
		stack.merge(owner.overrides, true)
	}
	return stack
}

func bindingArguments(args any) string {
	if args == nil {
		return ""
	}
	return string(rawJSON(args))
}

func (s *bindingStack) remove(id actionBinding) {
	s.removed[id] = true
	delete(s.values, id)
}

func (s *bindingStack) add(id actionBinding, args string) {
	s.explicit = append(s.explicit, id)
	s.values[id] = args
}

func (s *bindingStack) merge(layers []nlua.KeymapLayer, bind bool) {
	for _, l := range layers {
		for _, r := range l.Removals {
			if id, ok := layerBinding(r.Action, r.Mode, r.Keys); ok {
				s.remove(id)
			}
		}
		if bind {
			for _, b := range l.Bindings {
				if id, ok := layerBinding(b.Action, b.Mode, b.Keys); ok {
					s.add(id, bindingArguments(b.Args))
				}
			}
		}
	}
}

func (s *bindingStack) effective(creator string, defaults []actionKey) []actionKey {
	prefix := creator + "."
	out := make([]actionKey, 0, len(defaults))
	seen := map[actionBinding]bool{}
	for _, id := range slices.Backward(s.explicit) {
		name, ok := strings.CutPrefix(id.action, prefix)
		if !ok || strings.Contains(name, ".") || seen[id] {
			continue
		}
		if args, exists := s.values[id]; exists {
			seen[id] = true
			out = append(out, actionKey{Key: id.key, Action: name, bound: true, args: args})
		}
	}
	for _, k := range defaults {
		id := actionBinding{prefix + k.Action, k.Key}
		if !s.removed[id] && !seen[id] {
			out = append(out, k)
		}
	}
	return out
}

func (s *bindingStack) apply(actions []nlua.KeymapAction) {
	byAction := map[string][]nlua.ActionKey{}
	seen := map[actionBinding]bool{}
	for _, id := range slices.Backward(s.explicit) {
		args, ok := s.values[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		byAction[id.action] = append(byAction[id.action], nlua.ActionKey{Key: id.key, Args: json.RawMessage(args)})
	}
	for i := range actions {
		a := &actions[i]
		keys := byAction[a.Name]
		for _, k := range a.Keys {
			id := actionBinding{a.Name, k.Key}
			if !s.removed[id] && !seen[id] {
				keys = append(keys, k)
			}
		}
		a.Keys = keys
	}
}
