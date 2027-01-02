// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bbotella/NemoTerminal/internal/tui/config"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
)

// DefaultsLayer names the UI's default bindings in client.keymap: the
// bottom of the stack, under init.lua (CFG-KEYMAP-002).
const DefaultsLayer = "nemo ui defaults"

// DefaultBindings are the UI's default key bindings, as the defaults
// layer of its keymap declares them.
func DefaultBindings() []keymatch.Binding { return defaultBindings() }

// Default bindings use cmd (super) and ctrl+shift, keys programs in a
// terminal practically never get, so there is no prefix key
// (TUI-KEY-003). Both reach the UI only through the kitty keyboard
// protocol. Key names are as bindings write them: modifiers in the order
// ctrl, alt, shift, cmd.
func defaultBindings() []keymatch.Binding {
	b := []keymatch.Binding{}
	add := func(action string, keys ...string) {
		for _, k := range keys {
			b = append(b, keymatch.Binding{Keys: []string{k}, Action: action})
		}
	}
	add("ui.palette", "shift+cmd+p", "ctrl+shift+p")
	add("ui.find_session", "shift+cmd+s", "ctrl+shift+s")
	add("ui.find_window", "shift+cmd+o", "ctrl+shift+o")
	add("ui.find_pane", "shift+cmd+j", "ctrl+shift+j")
	add("ui.find", "shift+cmd+g", "ctrl+shift+g")
	add("ui.new_tab", "cmd+t", "ctrl+shift+t")
	add("ui.new_session", "shift+cmd+n", "ctrl+shift+n")
	add("ui.close_tab", "shift+cmd+w")
	add("ui.next_tab", "shift+cmd+]", "ctrl+tab", "ctrl+shift+pagedown")
	add("ui.previous_tab", "shift+cmd+[", "ctrl+shift+tab", "ctrl+shift+pageup")
	add("ui.rename_tab", "shift+cmd+r", "ctrl+shift+r")
	add("ui.move_tab_left", "ctrl+alt+shift+pageup")
	add("ui.move_tab_right", "ctrl+alt+shift+pagedown")
	add("ui.split_right", "cmd+d", "ctrl+shift+d")
	add("ui.split_down", "shift+cmd+d", "ctrl+shift+-")
	add("ui.close_pane", "cmd+w", "ctrl+shift+w")
	add("ui.zoom", "shift+cmd+enter", "ctrl+shift+z")
	add("ui.focus_left", "alt+cmd+left", "ctrl+shift+left")
	add("ui.focus_right", "alt+cmd+right", "ctrl+shift+right")
	add("ui.focus_up", "alt+cmd+up", "ctrl+shift+up")
	add("ui.focus_down", "alt+cmd+down", "ctrl+shift+down")
	add("ui.focus_next", "cmd+]", "ctrl+shift+]")
	add("ui.focus_previous", "cmd+[", "ctrl+shift+[")
	add("ui.new_float", "shift+cmd+f", "ctrl+shift+f")
	add("ui.undo_close", "shift+cmd+t", "ctrl+shift+u")
	add("ui.toggle_sidebar", "cmd+b", "ctrl+shift+b")
	add("ui.focus_sidebar", "shift+cmd+b")
	add("ui.scroll_mode", "shift+cmd+h", "ctrl+shift+h")
	add("ui.scroll_page_up", "shift+pageup")
	add("ui.paste", "shift+cmd+y", "ctrl+shift+y")
	// Scroll mode's keys.
	in := func(action, args string, keys ...string) {
		for _, k := range keys {
			bd := keymatch.Binding{Keys: []string{k}, Action: action, Mode: ScrollMode}
			if args != "" {
				bd.Args = json.RawMessage(args)
			}
			b = append(b, bd)
		}
	}
	in("ui.scroll_up", "", "k", "up")
	in("ui.scroll_down", "", "j", "down")
	in("ui.scroll_page_up", `{"pages":0.5}`, "ctrl+u")
	in("ui.scroll_page_down", `{"pages":0.5}`, "ctrl+d")
	in("ui.scroll_page_up", "", "pageup", "ctrl+b", "shift+pageup")
	in("ui.scroll_page_down", "", "pagedown", "ctrl+f", "space", "shift+pagedown")
	in("ui.scroll_top", "", "g", "home")
	in("ui.scroll_bottom", "", "shift+g", "end")
	in("ui.cursor_left", "", "h", "left")
	in("ui.cursor_right", "", "l", "right")
	in("ui.cursor_line_start", "", "0")
	in("ui.cursor_line_end", "", "shift+4")
	in("ui.cursor_word_next", "", "w")
	in("ui.cursor_word_previous", "", "b")
	in("ui.search_forward", "", "/")
	in("ui.search_backward", "", "shift+/")
	in("ui.search_next", "", "n")
	in("ui.search_previous", "", "shift+n")
	in("ui.select", "", "v")
	in("ui.select", `{"kind":"word"}`, "shift+w")
	in("ui.select", `{"kind":"line"}`, "shift+v")
	in("ui.select", `{"kind":"block"}`, "ctrl+v")
	in("ui.copy", "", "y", "enter")
	in("ui.scroll_exit", "", "escape", "q")
	add("ui.detach", "ctrl+shift+q")
	add("ui.redraw", "ctrl+shift+l")
	for i := 1; i <= 9; i++ {
		args := []byte(fmt.Sprintf(`{"index":%d}`, i))
		for _, k := range []string{fmt.Sprintf("cmd+%d", i), fmt.Sprintf("ctrl+shift+%d", i)} {
			b = append(b, keymatch.Binding{Keys: []string{k}, Action: "ui.goto_tab", Args: args})
		}
	}
	return b
}

// keymapAction is an action as client.keymap takes it.
type keymapAction struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Category    string         `json:"category,omitempty"`
	Args        map[string]any `json:"args,omitempty"`
}

type keymapLayer struct {
	Name     string             `json:"name"`
	Bindings []keymatch.Binding `json:"bindings"`
	Removals []config.Removal   `json:"removals,omitempty"`
}

// KeymapRequest is the client.keymap request that declares the UI's
// actions and default bindings (TUI-KEY-002, -003) and asks for the
// server's actions too. o are the client configuration's bindings and
// removals, above init.lua's (TUI-CFG-004).
func KeymapRequest(acts []Action, o Overrides) map[string]any {
	ka := make([]keymapAction, 0, len(acts))
	for _, a := range acts {
		ka = append(ka, keymapAction{Name: a.Name, Title: a.Title, Description: a.Description, Category: a.Category, Args: a.Args})
	}
	req := map[string]any{
		"actions":        ka,
		"defaults":       []keymapLayer{{Name: DefaultsLayer, Bindings: defaultBindings()}},
		"server_actions": "all",
	}
	if len(o.Bindings) > 0 || len(o.Removals) > 0 {
		b := o.Bindings
		if b == nil {
			b = []keymatch.Binding{}
		}
		req["overrides"] = []keymapLayer{{Name: config.FileName, Bindings: b, Removals: o.Removals}}
	}
	return req
}

// Diagnostic is a problem client.keymap reports.
type Diagnostic struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Source   string `json:"source,omitempty"`
}

// Keymap is what the UI keeps of client.keymap's reply.
type Keymap struct {
	keymatch.ServerKeymap
	// Entries are the server's actions, all it tells of them; they shadow
	// ServerKeymap.Actions, which stays empty.
	Entries     []ActionInfo `json:"actions"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// ActionInfo is a server action as client.keymap lists it.
type ActionInfo struct {
	NoPalette bool `json:"no_palette"`
	Keys      []struct {
		Key  string          `json:"key"`
		Args json.RawMessage `json:"args"`
	} `json:"keys"`
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Category    string          `json:"category"`
	Keywords    string          `json:"keywords"`
	Args        json.RawMessage `json:"args"`
	Source      string          `json:"source"`
}

// Caller makes requests: a *clientcore.Conn.
type Caller interface {
	Call(ctx context.Context, method string, payload, out any) error
}

// FetchKeymap declares the UI's actions and bindings and returns the
// keymap with a matcher for it. The matcher takes the UI's actions, the
// server's and the two every key-taking client performs.
func FetchKeymap(ctx context.Context, c Caller, acts []Action, overrides Overrides) (Keymap, *keymatch.Matcher, error) {
	var km Keymap
	if err := c.Call(ctx, "client.keymap", KeymapRequest(acts, overrides), &km); err != nil {
		return km, nil, err
	}
	can := map[string]bool{keymatch.ActionForward: true, keymatch.ActionSendKey: true}
	for _, a := range acts {
		can[a.Name] = true
	}
	for _, a := range km.Entries {
		can[a.Name] = true
	}
	// Scroll mode takes every key while it is on: one it does not bind
	// does nothing rather than reach the program.
	found := false
	for i := range km.Modes {
		if km.Modes[i].Name == ScrollMode {
			km.Modes[i].Exclusive, found = true, true
		}
	}
	if !found {
		km.Modes = append(km.Modes, keymatch.Mode{Name: ScrollMode, Exclusive: true})
	}
	return km, keymatch.New(km.Keymap, func(a string) bool { return can[a] }), nil
}
