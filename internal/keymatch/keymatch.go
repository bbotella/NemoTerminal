// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package keymatch is the client side of key bindings (ATTACH-KEYS-003): it
// matches key presses against a client.keymap result, waits for the rest of
// a key sequence and keeps the stack of active modes. The server keeps no
// state between keys, so this is the client's job.
package keymatch

import (
	"encoding/json"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Binding is one entry of client.keymap's bindings.
type Binding struct {
	BlockType string          `json:"block_type,omitempty"`
	Keys      []string        `json:"keys"`
	Action    string          `json:"action"`
	Args      json.RawMessage `json:"args,omitempty"`
	Mode      string          `json:"mode,omitempty"`
}

// Mode is one entry of client.keymap's modes.
type Mode struct {
	Name      string     `json:"name"`
	Exclusive bool       `json:"exclusive"`
	Blocked   [][]string `json:"blocked,omitempty"`
}

// Keymap is the part of a client.keymap result the matcher uses. Bindings
// are listed top of each stack first, as the server sends them.
type Keymap struct {
	Bindings []Binding `json:"bindings"`
	Modes    []Mode    `json:"modes"`
}

// Kind says what to do with a key.
type Kind int

const (
	// Pass: the key is not bound; send it to the block as typed.
	Pass Kind = iota
	// Perform: run Binding's action. Prefix holds the keys before the last
	// one when the binding is a sequence.
	Perform
	// Consumed: the key was used up (a sequence continues, a mode changed,
	// or the key is ignored in a mode).
	Consumed
)

// Result is the matcher's decision for one key.
type Result struct {
	Kind    Kind
	Binding Binding
	Prefix  []string
}

// Mode actions are performed by the matcher itself.
const (
	ActionModeEnter   = "client.mode.enter"
	ActionModeExit    = "client.mode.exit"
	ActionModeExitAll = "client.mode.exit_all"
)

type active struct {
	name string
	once bool
}

// Matcher holds one client's key state: the keys of an unfinished
// sequence and the active modes, most recent last.
type Matcher struct {
	creator string
	scoped  bool
	km      Keymap
	modes   map[string]Mode
	can     func(action string) bool

	prefix     []string // keys of the unfinished sequence, as bound
	prefixMode string   // the mode the sequence started in
	active     []active
}

// New returns a matcher for km. can reports whether the client can perform
// an action; bindings it cannot perform are skipped, so the binding below
// them on the stack applies. The mode actions are always performable.
func New(km Keymap, can func(action string) bool) *Matcher {
	m := &Matcher{can: can}
	m.SetKeymap(km)
	return m
}

// SetKeymap replaces the keymap (after keymap_changed). An unfinished
// sequence is dropped; modes that no longer exist are left.
func (m *Matcher) SetKeymap(km Keymap) {
	m.km = km
	m.scoped = false
	for _, b := range km.Bindings {
		if b.BlockType != "" {
			m.scoped = true
			break
		}
	}
	m.modes = map[string]Mode{}
	for _, md := range km.Modes {
		m.modes[md.Name] = md
	}
	m.prefix, m.prefixMode = nil, ""
	kept := m.active[:0]
	for _, a := range m.active {
		if _, ok := m.modes[a.name]; ok {
			kept = append(kept, a)
		}
	}
	m.active = kept
}

// KeepModes activates the modes active in old that this keymap has, in
// the same order. An unfinished sequence of old is dropped.
func (m *Matcher) KeepModes(old *Matcher) {
	for _, a := range old.active {
		if _, ok := m.modes[a.name]; ok {
			m.active = append(m.active, a)
		}
	}
}

// Modes lists the active modes, most recent last.
func (m *Matcher) Modes() []string {
	var out []string
	for _, a := range m.active {
		out = append(out, a.name)
	}
	return out
}

// EnterMode activates mode name for the client's own reasons, as
// client.mode.enter does for a key.
func (m *Matcher) EnterMode(name string) {
	m.active = append(m.active, active{name: name})
	if _, ok := m.modes[name]; !ok {
		m.modes[name] = Mode{Name: name}
	}
}

// ExitMode ends the latest activation of mode name, if it is active.
func (m *Matcher) ExitMode(name string) {
	for i := len(m.active) - 1; i >= 0; i-- {
		if m.active[i].name == name {
			m.active = append(m.active[:i], m.active[i+1:]...)
			return
		}
	}
}

// InMode reports whether mode name is active.
func (m *Matcher) InMode(name string) bool {
	for _, a := range m.active {
		if a.name == name {
			return true
		}
	}
	return false
}

// Pending returns the keys of an unfinished sequence.
func (m *Matcher) Pending() []string { return append([]string(nil), m.prefix...) }

func (m *Matcher) performable(b Binding) bool {
	switch b.Action {
	case ActionModeEnter, ActionModeExit, ActionModeExitAll:
		return true
	}
	return m.can == nil || m.can(b.Action)
}

// top returns the highest binding in mode whose keys continue prefix with
// key, among those the client can perform.
func (m *Matcher) top(mode string, prefix []string, names clientcore.Names, logical string) (Binding, bool) {
	for _, b := range m.km.Bindings {
		if b.Mode != mode || len(b.Keys) <= len(prefix) {
			continue
		}
		key := b.Keys[len(prefix)]
		if b.BlockType != "" {
			if b.BlockType != m.creator || key != logical && key != strings.Replace(names.Physical, "cmd+", "super+", 1) {
				continue
			}
		} else if !names.Has(key) {
			continue
		}
		match := true
		for i, p := range prefix {
			if b.Keys[i] != p {
				match = false
				break
			}
		}
		if match && m.performable(b) {
			return b, true
		}
	}
	return Binding{}, false
}

func isEscape(k keyenc.Key) bool { return k.Key == "escape" && k.Mods == "" }

// Key decides what a key press does (KEY-MATCH-002).
func (m *Matcher) Key(k keyenc.Key) Result {
	names := clientcore.KeyNames(clientcore.KeyEvent(k))
	logical := ""
	if m.scoped && m.creator != "" {
		raw := clientcore.BlockEventKey(clientcore.KeyEvent(k))
		logical, _ = clientcore.BlockKey(raw, true)
	}
	if len(m.prefix) > 0 {
		prefix, mode := m.prefix, m.prefixMode
		m.prefix, m.prefixMode = nil, ""
		b, ok := m.top(mode, prefix, names, logical)
		switch {
		case ok && len(b.Keys) == len(prefix)+1:
			return m.perform(b, prefix, mode)
		case ok:
			m.prefix = append(prefix, b.Keys[len(prefix)])
			m.prefixMode = mode
			return Result{Kind: Consumed}
		case isEscape(k):
			return Result{Kind: Consumed} // Escape cancels the sequence.
		}
		return Result{Kind: Pass}
	}
	for i := len(m.active) - 1; i >= 0; i-- {
		md := m.modes[m.active[i].name]
		for _, bk := range md.Blocked {
			if len(bk) == 1 && names.Has(bk[0]) {
				return Result{Kind: Consumed}
			}
		}
		if b, ok := m.top(md.Name, nil, names, logical); ok {
			return m.start(b, md.Name)
		}
		if isEscape(k) {
			m.active = m.active[:i]
			return Result{Kind: Consumed}
		}
		if md.Exclusive {
			return Result{Kind: Consumed}
		}
	}
	if b, ok := m.top("", nil, names, logical); ok {
		return m.start(b, "")
	}
	return Result{Kind: Pass}
}

func (m *Matcher) start(b Binding, mode string) Result {
	if len(b.Keys) == 1 {
		return m.perform(b, nil, mode)
	}
	m.prefix, m.prefixMode = []string{b.Keys[0]}, mode
	return Result{Kind: Consumed}
}

func (m *Matcher) perform(b Binding, prefix []string, mode string) Result {
	// A mode entered with once ends after one of its own keys performs.
	if mode != "" {
		for i := len(m.active) - 1; i >= 0; i-- {
			if m.active[i].name == mode {
				if m.active[i].once {
					m.active = append(m.active[:i], m.active[i+1:]...)
				}
				break
			}
		}
	}
	switch b.Action {
	case ActionModeEnter:
		var args struct {
			Name string `json:"name"`
			Once bool   `json:"once"`
		}
		_ = json.Unmarshal(b.Args, &args)
		if args.Name != "" {
			m.active = append(m.active, active{name: args.Name, once: args.Once})
			if _, ok := m.modes[args.Name]; !ok {
				m.modes[args.Name] = Mode{Name: args.Name}
			}
		}
		return Result{Kind: Consumed}
	case ActionModeExit:
		if n := len(m.active); n > 0 {
			m.active = m.active[:n-1]
		}
		return Result{Kind: Consumed}
	case ActionModeExitAll:
		m.active = nil
		return Result{Kind: Consumed}
	}
	return Result{Kind: Perform, Binding: b, Prefix: prefix}
}

// SetBlockType scopes keymap bindings to the focused block's creator.
// The empty scope ignores block keys and retains application bindings.
func (m *Matcher) SetBlockType(creator string) { m.creator = creator }
