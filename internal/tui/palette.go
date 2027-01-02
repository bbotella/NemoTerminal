// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/tui/finder"
	"github.com/bbotella/NemoTerminal/internal/tui/input"
)

// The command palette and the other finders (TUI-PALETTE-001, -002), and
// switching sessions (TUI-LAYOUT-005).

// openFinder shows a finder; done gets the item chosen, on the loop.
type openFinder struct {
	f      *finder.Finder
	done   func(finder.Item)
	cancel func() // called when it closes with nothing chosen
}

// showFinderCancel is showFinder with a call for when nothing is chosen.
func (u *UI) showFinderCancel(f *finder.Finder, done func(finder.Item), cancel func()) {
	if u.finder != nil && u.finder.cancel != nil {
		u.finder.cancel()
	}
	u.showFinder(f, done)
	u.finder.cancel = cancel
}

func (u *UI) showFinder(f *finder.Finder, done func(finder.Item)) {
	f.Style = u.finderStyle()
	u.prompt = nil
	u.finder = &openFinder{f: f, done: done}
	u.router.SetMatching(false)
	u.dirty()
}

func (u *UI) closeFinder() {
	var cancel func()
	if u.finder != nil {
		cancel = u.finder.cancel
	}
	u.finder = nil
	u.syncMatching()
	u.dirty()
	if cancel != nil {
		cancel()
	}
}

// finderInput takes keys while a finder is open.
func (u *UI) finderInput(e input.Event) {
	f := u.finder.f
	switch e.Kind {
	case input.Paste:
		f.Type(string(e.Text))
		return
	case input.Mouse:
		if e.Mouse.Button == 64 {
			f.Move(-1)
		} else if e.Mouse.Button == 65 {
			f.Move(1)
		}
		return
	case input.Key, input.Perform:
	default:
		return
	}
	k := e.Key
	if k.Action == "release" {
		return
	}
	switch {
	case k.Key == "enter":
		it, ok := f.Selected()
		done := u.finder.done
		if ok {
			u.finder.cancel = nil
		}
		u.closeFinder()
		if ok && done != nil {
			done(it)
		}
	case k.Key == "escape" || (k.Key == "key_c" && k.Mods == "ctrl") || (k.Key == "key_g" && k.Mods == "ctrl"):
		u.closeFinder()
	case k.Key == "arrow_up" || (k.Key == "key_p" && k.Mods == "ctrl") || (k.Key == "tab" && k.Mods == "shift"):
		f.Move(-1)
	case k.Key == "arrow_down" || (k.Key == "key_n" && k.Mods == "ctrl") || (k.Key == "tab" && k.Mods == ""):
		f.Move(1)
	case k.Key == "page_up":
		f.Page(-1)
	case k.Key == "page_down":
		f.Page(1)
	case k.Key == "backspace" && k.Mods == "":
		f.Backspace()
	case (k.Key == "backspace" && (k.Mods == "alt" || k.Mods == "ctrl")) || (k.Key == "key_w" && k.Mods == "ctrl"):
		f.DeleteWord()
	case k.Key == "key_u" && k.Mods == "ctrl":
		f.SetQuery("")
	case k.Text != "" && (k.Mods == "" || k.Mods == "shift"):
		f.Type(k.Text)
	}
}

// paletteEntry is what a palette item runs.
type paletteEntry struct {
	name   string
	ui     *Action // nil: a server action
	schema json.RawMessage
	title  string
}

// palette opens the finder over every action: the UI's and the server's
// (init.lua's, the panes').
func (u *UI) palette() {
	keys := map[string][]string{}
	creator := u.focusedCreator()
	for _, b := range u.keymap.Bindings {
		if b.BlockType != "" && b.BlockType != creator {
			continue
		}
		if b.Mode == "" && len(b.Args) == 0 {
			keys[b.Action] = append(keys[b.Action], strings.Join(b.Keys, " "))
		}
	}
	var items []finder.Item
	add := func(name, title, desc, cat, words string, e paletteEntry) {
		if title == "" {
			title = name
		}
		if t, ok := u.cfg.Formats["action."+name]; ok {
			title = t
		}
		e.title = title
		items = append(items, finder.Item{Title: title, Detail: desc, Keywords: name + " " + cat + " " + words,
			Hint: strings.Join(keys[name], " · "), Value: e})
	}
	for i := range u.acts {
		a := &u.acts[i]
		if a.Name == "ui.palette" {
			continue
		}
		schema, _ := json.Marshal(a.Args)
		add(a.Name, a.Title, a.Description, a.Category, "", paletteEntry{name: a.Name, ui: a, schema: schema})
	}
	for _, a := range u.keymap.Entries {
		if !a.inPalette(creator) {
			continue
		}
		if len(a.Keys) > 0 {
			keys[a.Name] = nil
			for _, k := range a.Keys {
				if len(k.Args) == 0 {
					keys[a.Name] = append(keys[a.Name], k.Key)
				}
			}
		}
		add(a.Name, a.Title, a.Description, a.Category, a.Keywords, paletteEntry{name: a.Name, schema: a.Args})
	}
	rank := map[string]int{}
	for i, n := range u.recent {
		rank[n] = len(u.recent) - i
	}
	boost := func(i int) int { return rank[items[i].Value.(paletteEntry).name] }
	u.showFinder(finder.New(u.text("finder.palette"), items, boost), func(it finder.Item) {
		e := it.Value.(paletteEntry)
		u.used(e.name)
		u.askArgs(e.title, e.schema, func(args json.RawMessage) { u.runEntry(e, args) })
	})
}

// used puts an action first among the recent ones.
func (u *UI) used(name string) {
	out := []string{name}
	for _, n := range u.recent {
		if n != name && len(out) < u.cfg.Settings.PaletteRecent {
			out = append(out, n)
		}
	}
	u.recent = out
}

func (u *UI) runEntry(e paletteEntry, args json.RawMessage) {
	if e.ui != nil {
		u.runAction(*e.ui, args)
		return
	}
	sid, id := u.o.SessionID, u.focused()
	u.call(func(ctx context.Context, env Env) error {
		req := map[string]any{"action": e.name, "session_id": sid, "block_id": id}
		if len(args) > 0 {
			req["args"] = args
		}
		return env.Call(ctx, "client.action", req, nil)
	})
}

// askArgs asks, one prompt each, for the arguments an action requires,
// and gives done the arguments as JSON (nil when it requires none).
// Optional ones are left out: actions ask for those themselves.
func (u *UI) askArgs(title string, schema json.RawMessage, done func(json.RawMessage)) {
	var s struct {
		Properties map[string]struct {
			Type        any    `json:"type"`
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(schema, &s)
	args := map[string]any{}
	var ask func(i int)
	ask = func(i int) {
		if i == len(s.Required) {
			if len(args) == 0 {
				done(nil)
				return
			}
			b, _ := json.Marshal(args)
			done(b)
			return
		}
		name := s.Required[i]
		p := s.Properties[name]
		what := name
		if p.Description != "" {
			what = p.Description
		}
		u.prompt = u.newPrompt(u.text("prompt.argument", "action", title, "name", what), "")
		u.prompt.onLoop = func(text string) {
			v, err := argValue(p.Type, text)
			if err != nil {
				u.say(u.text("message.bad_argument", "name", name, "error", err.Error()))
				return
			}
			args[name] = v
			ask(i + 1)
		}
		u.router.SetMatching(false)
		u.dirty()
	}
	ask(0)
}

// argValue reads text as a value of a JSON schema type.
func argValue(typ any, text string) (any, error) {
	t, _ := typ.(string)
	switch t {
	case "integer":
		return strconv.Atoi(strings.TrimSpace(text))
	case "number":
		return strconv.ParseFloat(strings.TrimSpace(text), 64)
	case "boolean":
		return strconv.ParseBool(strings.TrimSpace(text))
	case "object", "array":
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			return nil, fmt.Errorf("not JSON: %w", err)
		}
		return v, nil
	}
	return text, nil
}

// findWindow picks a window of the session.
func (u *UI) findWindow() {
	v := u.st.View
	if v == nil {
		return
	}
	var items []finder.Item
	for i, w := range v.Windows {
		label := w.Label
		if label == "" {
			label = fmt.Sprint(i + 1)
		}
		n := 0
		for _, l := range w.Layers {
			n += len(l.Layout.Leaves(nil))
		}
		hint := fmt.Sprintf("%d pane", n)
		if n != 1 {
			hint += "s"
		}
		if w.WindowID == v.ActiveWindowID {
			hint = "shown · " + hint
		}
		items = append(items, finder.Item{Title: label, Detail: fmt.Sprint(i + 1), Hint: hint, Value: w.WindowID})
	}
	u.showFinder(finder.New(u.text("finder.tabs"), items, nil), func(it finder.Item) {
		u.showWindow(it.Value.(string), "")
	})
}

// findPane picks any pane of the session.
func (u *UI) findPane() {
	v := u.st.View
	if v == nil {
		return
	}
	type target struct{ window, block string }
	var items []finder.Item
	for i, w := range v.Windows {
		wl := w.Label
		if wl == "" {
			wl = fmt.Sprint(i + 1)
		}
		for _, l := range w.Layers {
			for _, id := range l.Layout.Leaves(nil) {
				title := u.blockLabelByID(id)
				if p := u.panes[id]; p != nil && p.Title() != "" {
					if title == "" {
						title = p.Title()
					} else {
						title += " — " + p.Title()
					}
				}
				if title == "" {
					title = id
				}
				hint := wl
				if id == u.focused() {
					hint = "focused · " + wl
				}
				items = append(items, finder.Item{Title: title, Keywords: id + " " + wl, Hint: hint, Value: target{w.WindowID, id}})
			}
		}
	}
	u.showFinder(finder.New(u.text("finder.panes"), items, nil), func(it finder.Item) {
		t := it.Value.(target)
		u.showWindow(t.window, t.block)
	})
}

// showWindow shows window w and, when block is not "", focuses it.
func (u *UI) showWindow(w, block string) {
	sid, cur := u.o.SessionID, u.st.View.ActiveWindowID
	u.call(func(ctx context.Context, e Env) error {
		if w != cur {
			if err := e.Call(ctx, "session.focus_window", map[string]any{"session_id": sid, "window_id": w}, nil); err != nil {
				return err
			}
		}
		if block == "" {
			return nil
		}
		return e.Call(ctx, "session.focus_block", map[string]any{"session_id": sid, "block_id": block}, nil)
	})
}

// findSession picks one of the server's sessions.
func (u *UI) findSession() {
	c := u.st.Conn
	if c == nil {
		return
	}
	cur := u.o.SessionID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		var out struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
				Label     string `json:"label"`
				Windows   int    `json:"window_count"`
				Clients   int    `json:"client_count"`
			} `json:"sessions"`
		}
		if err := c.Call(ctx, "session.list", nil, &out); err != nil {
			u.post(noticeMsg("sessions: " + err.Error()))
			return
		}
		var items []finder.Item
		for _, s := range out.Sessions {
			label := s.Label
			if label == "" {
				label = shortID(s.SessionID)
			}
			hint := ""
			if s.SessionID == cur {
				hint = "shown"
			}
			items = append(items, finder.Item{Title: label, Keywords: s.SessionID, Hint: hint, Value: s.SessionID})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].Title < items[j].Title })
		u.post(func() {
			u.showFinder(finder.New(u.text("finder.sessions"), items, func(i int) int {
				if items[i].Value == cur {
					return -1 // the one shown last
				}
				return 0
			}), func(it finder.Item) { u.switchSession(it.Value.(string)) })
		})
	}()
}

// switchSession shows session sid in place of the one shown.
func (u *UI) switchSession(sid string) {
	if sid == u.o.SessionID {
		return
	}
	f := u.f
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if err := f.Switch(ctx, sid); err != nil {
			u.post(noticeMsg("switching sessions: " + err.Error()))
		}
	}()
}

// switchSessionNamed is ui.switch_session: a label or an ID.
func (u *UI) switchSessionNamed(args json.RawMessage) {
	var a struct {
		Session string `json:"session"`
	}
	if json.Unmarshal(args, &a) != nil || a.Session == "" {
		u.say(u.text("message.needs_session"))
		return
	}
	for _, s := range u.sessions {
		if s.SessionID == a.Session || s.Label == a.Session {
			u.switchSession(s.SessionID)
			return
		}
	}
	if strings.HasPrefix(a.Session, "session:") {
		u.switchSession(a.Session)
		return
	}
	u.say(u.text("message.no_session", "session", a.Session))
}

// sessionChanged starts over on the session the follower moved to.
func (u *UI) sessionChanged() {
	for id, p := range u.panes {
		p.Close()
		delete(u.panes, id)
	}
	u.o.SessionID = u.st.SessionID
	u.activity, u.bell = map[string]bool{}, map[string]bool{}
	u.drag = drag{}
	u.sideSel = -1
	u.leaveScroll()
}

func (a ActionInfo) inPalette(creator string) bool {
	if a.NoPalette {
		return false
	}
	if a.Kind != "block" {
		return true
	}
	i := strings.LastIndexByte(a.Name, '.')
	return i > 0 && a.Name[:i] == creator
}

func (u *UI) focusedCreator() string {
	v := u.st.View
	if v == nil {
		return ""
	}
	w, _ := v.Window(v.ActiveWindowID)
	id := u.focused()
	for _, l := range w.Layers {
		if b := viewBlock(l, id); b != nil {
			return b.Creator()
		}
	}
	return ""
}
