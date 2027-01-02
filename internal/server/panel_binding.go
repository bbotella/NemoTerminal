// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/blockui"
)

// executeBinding consumes the panel lock. Deliver the original object to a
// Lua method, whose schema can differ from the built-in panel argument set.
func (p *panel) executeBinding(c *conn, name string, raw json.RawMessage) {
	var a blockui.Args
	if len(raw) > 0 {
		if m, ok := p.model.(*luaPanel); ok && !m.def.Lookup(name).AutomaticHelp() {
			m.invoke(c, name, raw)
			return
		}
		if e := decode(raw, &a); e != nil {
			p.status = e.Message
			p.drawLocked()
			p.mu.Unlock()
			return
		}
	}
	p.execute(c, name, a)
}

func shortcutTitle(title string, raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
		return title
	}
	parts := make([]string, 0, len(fields))
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		data := fields[name]
		value := string(data)
		switch value {
		case "true":
			value = "yes"
		case "false":
			value = "no"
		default:
			if data[0] == '"' {
				_ = json.Unmarshal(data, &value)
			}
		}
		if len(fields) > 1 {
			value = name + " " + value
		}
		parts = append(parts, value)
	}
	return title + ": " + strings.Join(parts, ", ")
}

// Event names use pageup and cmd, whereas block keys use pgup and super.
// A modified named key can invoke its plain action when no exact binding
// applies. A typed character is always matched exactly, including case.
func panelKey(key string) (string, string) {
	if key == " " {
		return "space", ""
	}
	key = strings.Replace(key, "cmd+", "super+", 1)
	i := strings.LastIndexByte(key, '+') + 1
	name := key[i:]
	switch name {
	case "pageup":
		name = "pgup"
	case "pagedown":
		name = "pgdown"
	}
	if i > 0 && len([]rune(name)) > 1 {
		return key[:i] + name, name
	}
	return key[:i] + name, ""
}
