// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Everything the UI does is an action named ui.* (TUI-KEY-002): bound to
// keys, run from the palette, or asked for from outside with
// client.perform. The server learns them through client.keymap, with
// their descriptions and argument schemas.

// Env is what actions act on: the UI, or a fake in tests.
type Env interface {
	// Call makes a request on the control connection.
	Call(ctx context.Context, method string, payload, out any) error
	SessionID() string
	View() *clientcore.View
	// Focused is the focused block of the active window, or "".
	Focused() string
	// Prompt asks the user for a line of text, starting from initial, and
	// calls done with it unless the user cancels.
	Prompt(title, initial string, done func(string))
	// Text is a format of the client configuration, filled from vals
	// (name, value pairs; TUI-CFG-002).
	Text(name string, vals ...string) string
	// Templates are the client file's templates (TUI-TPL-001).
	Templates() []clientcore.Template
	// Local runs an action that only the UI's own state is part of
	// (detach, the sidebar, the palette, finders, scroll mode).
	Local(name string, args json.RawMessage) error
}

// Action is one ui.* action.
type Action struct {
	Name        string
	Title       string
	Description string
	Category    string
	// Args is the JSON schema of its arguments; nil when it takes none.
	Args map[string]any
	Run  func(ctx context.Context, e Env, args json.RawMessage) error
	// Local: the action is the UI's alone (Env.Local); the UI runs it at
	// once, in order with the keys around it.
	Local bool
}

// ErrNoPane is returned by pane actions when no pane is focused.
var ErrNoPane = errors.New("no pane is focused")

// shellBlock is a new pane's block: the user's shell.
var shellBlock = map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{}}

func object(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func local(name, title, desc, cat string, args map[string]any) Action {
	return Action{Name: name, Title: title, Description: desc, Category: cat, Args: args, Local: true,
		Run: func(_ context.Context, e Env, a json.RawMessage) error { return e.Local(name, a) }}
}

// sessionCall is an action that makes one request about the session.
func sessionCall(name, title, desc, cat, method string, extra map[string]any) Action {
	return Action{Name: name, Title: title, Description: desc, Category: cat,
		Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
			req := map[string]any{"session_id": e.SessionID()}
			for k, v := range extra {
				req[k] = v
			}
			return e.Call(ctx, method, req, nil)
		}}
}

func split(name, title, desc, direction, side string) Action {
	return Action{Name: name, Title: title, Description: desc, Category: "Panes",
		Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
			anchor := e.Focused()
			if anchor == "" {
				return ErrNoPane
			}
			return e.Call(ctx, "session.new_split", map[string]any{"session_id": e.SessionID(), "anchor_id": anchor,
				"direction": direction, "side": side, "ratio": 0.5, "layout": map[string]any{"block": shellBlock}, "focus": true}, nil)
		}}
}

func focusDir(dir string) Action {
	return Action{Name: "ui.focus_" + dir, Title: "Focus the pane " + where(dir), Description: "Move the focus to the pane " + where(dir) + " of the focused one.", Category: "Focus",
		Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
			return e.Call(ctx, "session.focus_direction", map[string]any{"session_id": e.SessionID(), "direction": dir}, nil)
		}}
}

func where(dir string) string {
	switch dir {
	case "up":
		return "above"
	case "down":
		return "below"
	}
	return "to the " + dir
}

// activeWindow returns the active window, or an error.
func activeWindow(e Env) (clientcore.ViewWindow, error) {
	v := e.View()
	if v == nil {
		return clientcore.ViewWindow{}, errors.New("no session is shown")
	}
	w, ok := v.Window(v.ActiveWindowID)
	if !ok {
		return w, errors.New("the session has no window")
	}
	return w, nil
}

// layerOf returns the floating layer holding block id, if any.
func layerOf(w clientcore.ViewWindow, id string) (clientcore.ViewLayer, bool) {
	for _, l := range w.Layers {
		if l.Kind == "floating" && l.Layout.Has(id) {
			return l, true
		}
	}
	return clientcore.ViewLayer{}, false
}

// templateSchema is the arguments of the template actions.
func templateSchema(session bool) map[string]any {
	props := map[string]any{
		"template": str("the template's name; the finder offers them when left out"),
		"args":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "the template's arguments; those it needs and lacks are asked for"},
	}
	if session {
		props["label"] = str("the session's label, instead of the template's")
	}
	return object(props)
}

// applySchema is the arguments of ui.apply_template.
func applySchema() map[string]any {
	s := templateSchema(false)
	s["properties"].(map[string]any)["close_extra"] = map[string]any{"type": "boolean", "description": "close the panes the template leaves out, instead of keeping them at the right"}
	return s
}

// Actions lists every ui.* action, by name.
func Actions() []Action {
	acts := []Action{
		// Windows, shown as tabs.
		{Name: "ui.new_tab", Title: "New tab", Description: "Open a window and show it: the default template's first tab, else a shell.", Category: "Tabs",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error { return openDefault(ctx, e, false) }},
		{Name: "ui.new_session", Title: "New session", Description: "Make a session and show it: from the default template, else with a shell.", Category: "Sessions",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error { return openDefault(ctx, e, true) }},
		local("ui.new_tab_from", "New tab from template", "Open a template's tabs in this session; without a name, pick it.", "Tabs", templateSchema(false)),
		local("ui.new_session_from", "New session from template", "Make a session from a template and show it; without a name, pick it.", "Sessions", templateSchema(true)),
		local("ui.apply_template", "Apply template", "Lay out this tab (or, with a session template, the session) as a template says, keeping its programs.", "Tabs", applySchema()),
		{Name: "ui.close_tab", Title: "Close tab", Description: "Close the active window and its panes (ui.undo_close brings it back).", Category: "Tabs",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				w, err := activeWindow(e)
				if err != nil {
					return err
				}
				return e.Call(ctx, "session.close_window", map[string]any{"session_id": e.SessionID(), "window_id": w.WindowID, "undoable": true}, nil)
			}},
		sessionCall("ui.next_tab", "Next tab", "Show the next window.", "Tabs", "session.focus_next_window", nil),
		sessionCall("ui.previous_tab", "Previous tab", "Show the previous window.", "Tabs", "session.focus_previous_window", nil),
		{Name: "ui.goto_tab", Title: "Go to tab", Description: "Show the window at a position, counting from 1.", Category: "Tabs",
			Args: object(map[string]any{"index": map[string]any{"type": "integer", "minimum": 1, "description": "the window's position"}}, "index"),
			Run: func(ctx context.Context, e Env, args json.RawMessage) error {
				var a struct {
					Index int `json:"index"`
				}
				if err := json.Unmarshal(args, &a); err != nil || a.Index < 1 {
					return fmt.Errorf("index must be a position from 1")
				}
				v := e.View()
				if v == nil || a.Index > len(v.Windows) {
					return fmt.Errorf("there is no window %d", a.Index)
				}
				return e.Call(ctx, "session.focus_window", map[string]any{"session_id": e.SessionID(), "window_id": v.Windows[a.Index-1].WindowID}, nil)
			}},
		{Name: "ui.rename_tab", Title: "Rename tab", Description: "Set the active window's label; without one, ask for it.", Category: "Tabs",
			Args: object(map[string]any{"label": str("the new label")}),
			Run: func(ctx context.Context, e Env, args json.RawMessage) error {
				w, err := activeWindow(e)
				if err != nil {
					return err
				}
				set := func(ctx context.Context, label string) error {
					return e.Call(ctx, "session.set_window_label", map[string]any{"session_id": e.SessionID(), "window_id": w.WindowID, "label": label}, nil)
				}
				var a struct {
					Label *string `json:"label"`
				}
				_ = json.Unmarshal(args, &a)
				if a.Label != nil {
					return set(ctx, *a.Label)
				}
				// The answer comes after this action has returned.
				e.Prompt(e.Text("prompt.rename_tab"), w.Label, func(s string) { later(func(ctx context.Context) error { return set(ctx, s) }) })
				return nil
			}},
		{Name: "ui.move_tab_left", Title: "Move tab left", Description: "Move the active window one place to the left.", Category: "Tabs",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error { return moveTab(ctx, e, -1) }},
		{Name: "ui.move_tab_right", Title: "Move tab right", Description: "Move the active window one place to the right.", Category: "Tabs",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error { return moveTab(ctx, e, +1) }},

		// Panes.
		split("ui.split_right", "Split right", "Open a shell in a new pane to the right of the focused one.", "horizontal", "after"),
		split("ui.split_left", "Split left", "Open a shell in a new pane to the left of the focused one.", "horizontal", "before"),
		split("ui.split_down", "Split down", "Open a shell in a new pane below the focused one.", "vertical", "after"),
		split("ui.split_up", "Split up", "Open a shell in a new pane above the focused one.", "vertical", "before"),
		{Name: "ui.close_pane", Title: "Close pane", Description: "Close the focused pane and end its program (ui.undo_close brings it back).", Category: "Panes",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				id := e.Focused()
				if id == "" {
					return ErrNoPane
				}
				return e.Call(ctx, "block.close", map[string]any{"session_id": e.SessionID(), "block_id": id, "undoable": true}, nil)
			}},
		{Name: "ui.rename_pane", Title: "Rename pane", Description: "Set the focused pane's label; without one, ask for it.", Category: "Panes",
			Args: object(map[string]any{"label": str("the new label")}),
			Run: func(ctx context.Context, e Env, args json.RawMessage) error {
				id := e.Focused()
				if id == "" {
					return ErrNoPane
				}
				set := func(ctx context.Context, label string) error {
					return e.Call(ctx, "session.set_block_label", map[string]any{"session_id": e.SessionID(), "block_id": id, "label": label}, nil)
				}
				var a struct {
					Label *string `json:"label"`
				}
				_ = json.Unmarshal(args, &a)
				if a.Label != nil {
					return set(ctx, *a.Label)
				}
				e.Prompt("Rename pane", blockLabel(e, id), func(s string) { later(func(ctx context.Context) error { return set(ctx, s) }) })
				return nil
			}},
		{Name: "ui.zoom", Title: "Zoom", Description: "Show the focused pane over its whole window, or end the zoom.", Category: "Panes",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				w, err := activeWindow(e)
				if err != nil {
					return err
				}
				id := e.Focused()
				if id == "" {
					return ErrNoPane
				}
				return e.Call(ctx, "session.zoom_block", map[string]any{"session_id": e.SessionID(), "block_id": id, "zoom": w.ZoomedBlockID != id}, nil)
			}},
		{Name: "ui.undo_close", Title: "Undo close", Description: "Bring back the pane or window closed last.", Category: "Panes",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				return e.Call(ctx, "client.undo_close", map[string]any{}, nil)
			}},

		// Focus.
		focusDir("left"), focusDir("right"), focusDir("up"), focusDir("down"),
		sessionCall("ui.focus_next", "Focus the next pane", "Move the focus to the next pane, floating ones after the tiled ones.", "Focus", "session.focus_next_pane", nil),
		sessionCall("ui.focus_previous", "Focus the previous pane", "Move the focus to the previous pane.", "Focus", "session.focus_previous_pane", nil),

		// Floating layers.
		{Name: "ui.new_float", Title: "New floating pane", Description: "Open a shell in a floating pane over the window.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				return e.Call(ctx, "session.new_layer", map[string]any{"session_id": e.SessionID(), "bounds": defaultBounds, "layout": map[string]any{"block": shellBlock}, "focus": true}, nil)
			}},
		{Name: "ui.float", Title: "Float pane", Description: "Lift the focused pane out of the tiled layout into a floating layer.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				id := e.Focused()
				if id == "" {
					return ErrNoPane
				}
				return e.Call(ctx, "session.float_block", map[string]any{"session_id": e.SessionID(), "block_id": id, "bounds": defaultBounds}, nil)
			}},
		{Name: "ui.close_layer", Title: "Close floating layer", Description: "Close the floating layer of the focused pane and its panes.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				l, err := focusedLayer(e)
				if err != nil {
					return err
				}
				return e.Call(ctx, "session.close_layer", map[string]any{"session_id": e.SessionID(), "layer_id": l.LayerID}, nil)
			}},
		{Name: "ui.minimize_layer", Title: "Minimize floating layer", Description: "Hide the floating layer of the focused pane until it is focused again.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				l, err := focusedLayer(e)
				if err != nil {
					return err
				}
				return e.Call(ctx, "session.set_layer_state", map[string]any{"session_id": e.SessionID(), "layer_id": l.LayerID, "state": "minimized"}, nil)
			}},
		{Name: "ui.raise_layer", Title: "Raise floating layer", Description: "Bring the floating layer of the focused pane to the front.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				l, err := focusedLayer(e)
				if err != nil {
					return err
				}
				return e.Call(ctx, "session.raise_layer", map[string]any{"session_id": e.SessionID(), "layer_id": l.LayerID}, nil)
			}},
		{Name: "ui.lower_layer", Title: "Lower floating layer", Description: "Send the floating layer of the focused pane to the back.", Category: "Layers",
			Run: func(ctx context.Context, e Env, _ json.RawMessage) error {
				l, err := focusedLayer(e)
				if err != nil {
					return err
				}
				return e.Call(ctx, "session.lower_layer", map[string]any{"session_id": e.SessionID(), "layer_id": l.LayerID}, nil)
			}},

		// The UI itself.
		local("ui.detach", "Detach", "Leave the UI; the session keeps running.", "UI", nil),
		local("ui.palette", "Command palette", "Find and run any action.", "UI", nil),
		local("ui.find_session", "Find session", "Pick one of the server's sessions and show it.", "Find", nil),
		local("ui.find_window", "Find tab", "Pick one of the session's windows and show it.", "Find", nil),
		local("ui.find_pane", "Find pane", "Pick any pane of the session, in any window, and focus it.", "Find", nil),
		local("ui.find", "Find with a source", "Open the entries of a finder source from a plugin or the server; without a source, pick one.", "Find",
			object(map[string]any{"source": str("the finder source, such as git.branches"), "query": str("what to pass to the source")})),
		local("ui.switch_session", "Switch session", "Show another session, named by its label or ID.", "Find",
			object(map[string]any{"session": map[string]any{"type": "string", "description": "the session's label or ID"}}, "session")),
		local("ui.toggle_sidebar", "Toggle sidebar", "Show or hide the session sidebar.", "UI", nil),
		local("ui.focus_sidebar", "Focus sidebar", "Move the keys into the session sidebar.", "UI", nil),
		local("ui.redraw", "Redraw", "Draw the whole screen again.", "UI", nil),
		local("ui.reload_config", "Reload the configuration", "Load client.lua again.", "UI", nil),
		local("ui.send_prefix", "Send the prefix key", "Send settings.prefix to the focused pane, as pressing it twice does.", "UI", nil),
		local("ui.scroll_mode", "Scroll mode", "Freeze the focused pane and move through its scrollback.", "Scroll", nil),
		local("ui.scroll_exit", "Leave scroll mode", "Go back to the live screen.", "Scroll", nil),
		local("ui.scroll_up", "Scroll up", "Move up through the scrollback, entering scroll mode.", "Scroll", object(map[string]any{"lines": map[string]any{"type": "integer", "minimum": 1, "description": "how many rows; 1 when left out"}})),
		local("ui.scroll_down", "Scroll down", "Move down; past the bottom, leave scroll mode.", "Scroll", object(map[string]any{"lines": map[string]any{"type": "integer", "minimum": 1, "description": "how many rows; 1 when left out"}})),
		local("ui.scroll_page_up", "Page up", "Scroll up by screens, entering scroll mode.", "Scroll", object(map[string]any{"pages": map[string]any{"type": "number", "exclusiveMinimum": 0, "description": "how many screens; 1 when left out, 0.5 for half"}})),
		local("ui.scroll_page_down", "Page down", "Scroll down by screens; past the bottom, leave scroll mode.", "Scroll", object(map[string]any{"pages": map[string]any{"type": "number", "exclusiveMinimum": 0, "description": "how many screens; 1 when left out, 0.5 for half"}})),
		local("ui.scroll_top", "Scroll to the top", "Go to the oldest row of the scrollback.", "Scroll", nil),
		local("ui.scroll_bottom", "Scroll to the bottom", "Go to the newest row.", "Scroll", nil),
		local("ui.cursor_left", "Cursor left", "In scroll mode, move the cursor one column left.", "Scroll", nil),
		local("ui.cursor_right", "Cursor right", "In scroll mode, move the cursor one column right.", "Scroll", nil),
		local("ui.cursor_line_start", "Cursor to line start", "In scroll mode, move the cursor to the start of its row.", "Scroll", nil),
		local("ui.cursor_line_end", "Cursor to line end", "In scroll mode, move the cursor to the last text of its row.", "Scroll", nil),
		local("ui.cursor_word_next", "Next word", "In scroll mode, move the cursor to the next word.", "Scroll", nil),
		local("ui.cursor_word_previous", "Previous word", "In scroll mode, move the cursor to the word before.", "Scroll", nil),
		local("ui.search_forward", "Search down", "Find text in the scrollback, below the cursor.", "Scroll", nil),
		local("ui.search_backward", "Search up", "Find text in the scrollback, above the cursor.", "Scroll", nil),
		local("ui.search_next", "Next match", "Go to the next match of the search.", "Scroll", nil),
		local("ui.search_previous", "Previous match", "Go to the match before.", "Scroll", nil),
		local("ui.select", "Select", "In scroll mode, start or end a selection at the cursor.", "Scroll",
			object(map[string]any{"kind": map[string]any{"type": "string", "enum": []string{"char", "word", "line", "block"}, "description": "by character (the default), word, line or block"}})),
		local("ui.copy", "Copy", "Copy the selection to the clipboard and leave scroll mode.", "Scroll",
			object(map[string]any{"stay": map[string]any{"type": "boolean", "description": "stay in scroll mode"}})),
		local("ui.paste", "Paste", "Paste what was copied last into the focused pane.", "Scroll", nil),
	}
	sort.Slice(acts, func(i, j int) bool { return acts[i].Name < acts[j].Name })
	return acts
}

// later runs f with a context of its own, for work a prompt's answer
// starts once the action that asked has returned.
func later(f func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), laterTimeout)
	defer cancel()
	_ = f(ctx)
}

const laterTimeout = 10 * time.Second

// defaultBounds places a new floating layer in the middle of the window.
var defaultBounds = []float64{0.15, 0.15, 0.7, 0.7}

func focusedLayer(e Env) (clientcore.ViewLayer, error) {
	w, err := activeWindow(e)
	if err != nil {
		return clientcore.ViewLayer{}, err
	}
	l, ok := layerOf(w, e.Focused())
	if !ok {
		return l, errors.New("the focused pane is not floating")
	}
	return l, nil
}

func blockLabel(e Env, id string) string {
	w, err := activeWindow(e)
	if err != nil {
		return ""
	}
	for _, l := range w.Layers {
		for _, b := range l.Blocks {
			if b.BlockID == id {
				return b.Label
			}
		}
	}
	return ""
}

// moveTab moves the active window by one place.
func moveTab(ctx context.Context, e Env, by int) error {
	v := e.View()
	if v == nil {
		return errors.New("no session is shown")
	}
	i := -1
	for j, w := range v.Windows {
		if w.WindowID == v.ActiveWindowID {
			i = j
		}
	}
	to := i + by
	if i < 0 || to < 0 || to >= len(v.Windows) {
		return nil // already at the end
	}
	req := map[string]any{"session_id": e.SessionID(), "window_id": v.ActiveWindowID}
	// before_window_id: the window it goes in front of; none for the end.
	if by < 0 {
		req["before_window_id"] = v.Windows[to].WindowID
	} else if to+1 < len(v.Windows) {
		req["before_window_id"] = v.Windows[to+1].WindowID
	}
	return e.Call(ctx, "session.move_window", req, nil)
}

// Find returns the action named name.
func Find(acts []Action, name string) (Action, bool) {
	i := sort.Search(len(acts), func(i int) bool { return acts[i].Name >= name })
	if i < len(acts) && acts[i].Name == name {
		return acts[i], true
	}
	return Action{}, false
}
