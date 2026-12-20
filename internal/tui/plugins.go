// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/tui/draw"
	"github.com/bbotella/NemoTerminal/internal/tui/finder"
	"github.com/bbotella/NemoTerminal/internal/tui/layout"
	"github.com/bbotella/NemoTerminal/internal/tui/plugin"
)

// Client plugins (TUI-PLUG-003): loaded from plugins/ next to
// client.lua, at start and with the configuration. The UI draws what
// they last gave and tells them what happens.

// pluginsChanged says that what the plugins draw changed.
type pluginsChanged struct{}

// pluginDir is where the client plugins are, or "".
func (u *UI) pluginDir() string {
	if u.o.ConfigPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(u.o.ConfigPath), "plugins")
}

// reloadPlugins starts the client plugins again, off the loop since each
// may take up to plugin.LoadLimit, keeping what the old ones stored; then
// it puts them in place and declares their actions and keys. A load that
// a later one overtook is dropped.
func (u *UI) reloadPlugins() {
	u.pluginSeq++
	seq, dir := u.pluginSeq, u.pluginDir()
	old := u.plugins
	go func() {
		// The old ones stop first, so that what they stored last is kept.
		old.Close()
		u.post(func() {
			saved := u.pluginSaved()
			go func() {
				m := plugin.Load(dir, saved, uiHost{u})
				u.post(func() {
					if seq != u.pluginSeq {
						go m.Close()
						return
					}
					u.setPlugins(m)
				})
			}()
		})
	}()
}

// setPlugins puts loaded plugins in place.
func (u *UI) setPlugins(m *plugin.Manager) {
	declared := len(u.plugins.Actions()) > 0 || len(u.plugins.Bindings()) > 0 ||
		len(m.Actions()) > 0 || len(m.Bindings()) > 0
	u.plugins = m
	acts := append(Actions(), u.pluginActions()...)
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].Name < acts[j].Name }) // Find searches by name
	u.acts = acts
	for _, d := range m.Diagnostics {
		u.say(d)
	}
	u.tabSig = ""
	u.seen = struct {
		session, window, block string
		w, h                   int
	}{}
	u.pluginTabs()
	u.syncMatching()
	if declared {
		u.refetchKeymap() // the actions and keys to declare changed
	}
	u.dirty()
}

// pluginEventOf hands an event frame from the server to the plugins: a
// session event by its own type, others by theirs.
func (u *UI) pluginEventOf(raw json.RawMessage) {
	var f struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	if f.Type != "session_event" {
		u.pluginServerEvent(f.Type, f.Payload)
		return
	}
	var se struct {
		SessionID string `json:"session_id"`
		Event     struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	if json.Unmarshal(f.Payload, &se) != nil {
		return
	}
	var p map[string]any
	_ = json.Unmarshal(se.Event.Payload, &p)
	u.plugins.Event(se.Event.Type, map[string]any{"source": "server", "session_id": se.SessionID, "payload": p})
}

// pluginSaved is what the plugins keep, for the state file: what was
// saved, with what the running plugins hold now.
func (u *UI) pluginSaved() map[string]json.RawMessage {
	var out map[string]json.RawMessage
	put := func(k string, v json.RawMessage) {
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		out[k] = v
	}
	for k, v := range u.o.State.Plugins {
		put(k, v)
	}
	if u.plugins != nil {
		running := map[string]bool{}
		for _, s := range u.plugins.States() {
			if !s.Disabled && s.Err == "" {
				running[s.Name] = true
			}
		}
		now := u.plugins.Saved()
		for k := range running {
			if v, ok := now[k]; ok {
				put(k, v)
			} else if out != nil {
				delete(out, k)
			}
		}
	}
	return out
}

func (u *UI) pluginActions() []Action {
	var out []Action
	for _, a := range u.plugins.Actions() {
		name := a.Name
		out = append(out, Action{Name: name, Title: a.Title, Description: a.Description, Category: a.Category, Args: a.Args,
			Run: func(ctx context.Context, _ Env, args json.RawMessage) error {
				return u.plugins.RunAction(ctx, name, args)
			}})
	}
	return out
}

// keysFree reports whether nothing (a prompt, a finder, the sidebar, an
// overlay) has the keys, so the bindings do.
func (u *UI) keysFree() bool {
	if u.prompt != nil || u.finder != nil || u.sideFocus {
		return false
	}
	_, ok := u.plugins.Focused()
	return !ok
}

func (u *UI) syncMatching() { u.router.SetMatching(u.keysFree()) }

// pluginTabs hands the tabs to the plugins when they changed.
func (u *UI) pluginTabs() {
	v := u.st.View
	if v == nil || u.plugins == nil {
		return
	}
	var tabs []plugin.Tab
	var sig strings.Builder
	for i, w := range v.Windows {
		t := plugin.Tab{WindowID: w.WindowID, Label: w.Label, Index: i + 1, Active: w.WindowID == v.ActiveWindowID,
			Activity: u.activity[w.WindowID], Bell: u.bell[w.WindowID]}
		tabs = append(tabs, t)
		fmt.Fprintf(&sig, "%s\x00%s\x00%v%v%v\x01", t.WindowID, t.Label, t.Active, t.Activity, t.Bell)
	}
	if sig.String() == u.tabSig {
		return
	}
	u.tabSig = sig.String()
	u.plugins.SetTabs(tabs)
}

// pluginWhere tells the plugins when the focus, the tab, the session or
// the size changed.
func (u *UI) pluginWhere() {
	if u.plugins == nil {
		return
	}
	v := u.st.View
	sid, wid := u.o.SessionID, ""
	if v != nil {
		wid = v.ActiveWindowID
	}
	focus := u.focused()
	if sid != u.seen.session {
		u.plugins.Event("session", map[string]any{"session_id": sid})
	}
	if wid != u.seen.window {
		u.plugins.Event("tab", map[string]any{"window_id": wid})
	}
	if focus != u.seen.block {
		u.plugins.Event("focus", map[string]any{"block_id": focus})
	}
	if u.w != u.seen.w || u.h != u.seen.h {
		u.plugins.Event("resize", map[string]any{"width": u.w, "height": u.h})
	}
	u.seen.session, u.seen.window, u.seen.block, u.seen.w, u.seen.h = sid, wid, focus, u.w, u.h
	u.pluginTabs()
}

// pluginServerEvent hands a server event to the plugins, by its type.
func (u *UI) pluginServerEvent(typ string, payload json.RawMessage) {
	if u.plugins == nil || typ == "" {
		return
	}
	var p map[string]any
	_ = json.Unmarshal(payload, &p)
	ev := map[string]any{"source": "server", "payload": p}
	if sid, ok := p["session_id"].(string); ok {
		ev["session_id"] = sid
	}
	u.plugins.Event(typ, ev)
}

// ---- overlays -------------------------------------------------------------

// overlayRect places an overlay: centred, each one a little lower and to
// the right of the one below it.
func overlayRect(o plugin.Overlay, i int, screen layout.Rect) layout.Rect {
	w, h := min(o.Width+2, screen.W), min(o.Height+2, screen.H)
	x := screen.X + (screen.W-w)/2 + i
	y := screen.Y + (screen.H-h)/2 + i
	return layout.Rect{X: max(screen.X, min(x, screen.X+screen.W-w)), Y: max(screen.Y, min(y, screen.Y+screen.H-h)), W: w, H: h}
}

type overlayView struct {
	o       plugin.Overlay
	i       int
	focused bool
	look    uv.Style
	border  uv.Style
	borders draw.Borders
}

func (v overlayView) Draw(buf *uv.Buffer, screen layout.Rect) {
	r := overlayRect(v.o, v.i, screen)
	if r.W < 3 || r.H < 3 {
		return
	}
	draw.Box(buf, r, v.o.Title, v.look, v.border, v.borders)
	for row, segs := range v.o.Lines {
		if row >= r.H-2 {
			break
		}
		x, end := r.X+1, r.X+r.W-1
		for _, s := range segs {
			if x >= end {
				break
			}
			x += draw.Text(buf, x, r.Y+1+row, end-x, s.Text, mergeStyle(v.look, s.Style))
		}
	}
}

func mergeStyle(base, o uv.Style) uv.Style {
	if o.Fg != nil {
		base.Fg = o.Fg
	}
	if o.Bg != nil {
		base.Bg = o.Bg
	}
	base.Attrs |= o.Attrs
	if o.Underline != 0 {
		base.Underline = o.Underline
	}
	return base
}

// pluginOverlays are the overlays to draw, bottom first.
func (u *UI) pluginOverlays() []draw.Overlay {
	ovs := u.plugins.Overlays()
	out := make([]draw.Overlay, 0, len(ovs))
	t := u.theme()
	for i, o := range ovs {
		border := u.cfg.Theme["finder_border"]
		out = append(out, overlayView{o: o, i: i, focused: i == len(ovs)-1, look: u.cfg.Theme["finder"], border: border, borders: t.Borders})
	}
	return out
}

// overlayInput hands keys and mouse events to the focused overlay.
func (u *UI) overlayInput(o plugin.Overlay, e keyEvent) {
	switch {
	case e.mouse != nil:
		ovs := u.plugins.Overlays()
		r := overlayRect(o, len(ovs)-1, layout.Rect{W: u.w, H: u.h})
		m := e.mouse
		x, y := m.X-r.X-1, m.Y-r.Y-1
		if x < 0 || y < 0 || x >= r.W-2 || y >= r.H-2 {
			return
		}
		u.plugins.OverlayMouse(o.ID, map[string]any{"x": x, "y": y, "button": m.Button, "release": m.Release, "motion": m.Motion,
			"shift": m.Shift, "alt": m.Alt, "ctrl": m.Ctrl})
	case e.key != nil:
		k := e.key
		if k.Action == "release" {
			return
		}
		u.plugins.OverlayKey(o.ID, map[string]any{"key": strings.TrimPrefix(k.Key, "key_"), "text": k.Text, "mods": k.Mods})
	}
}

type keyEvent struct {
	key   *keyenc.Key
	mouse *keyenc.Mouse
}

// ---- the host ---------------------------------------------------------------

// uiHost is the UI as the plugins see it.
type uiHost struct{ u *UI }

func (h uiHost) Call(ctx context.Context, method string, payload, out any) error {
	return uiEnv(h).Call(ctx, method, payload, out)
}

// Run runs an action by name: a plugin's, the UI's or the server's.
func (h uiHost) Run(ctx context.Context, name string, args json.RawMessage) error {
	return h.u.runNamed(ctx, name, args)
}

func (h uiHost) Notify(s string) { h.u.post(noticeMsg(s)) }
func (h uiHost) Changed()        { h.u.post(pluginsChanged{}) }

func (h uiHost) Context() plugin.Context {
	u := h.u
	u.snapMu.Lock()
	defer u.snapMu.Unlock()
	c := plugin.Context{SessionID: u.snap.sid, BlockID: u.snap.focused, Width: u.snap.w, Height: u.snap.h}
	if v := u.snap.view; v != nil {
		c.WindowID = v.ActiveWindowID
	}
	return c
}

func (h uiHost) Pick(title string, items []plugin.Item, done func(int)) {
	h.u.post(func() {
		fi := make([]finder.Item, len(items))
		for i, it := range items {
			fi[i] = finder.Item{Title: it.Text, Hint: it.Detail, Value: i}
		}
		h.u.showFinderCancel(finder.New(title, fi, nil), func(it finder.Item) { done(it.Value.(int)) }, func() { done(-1) })
	})
}

// runNamed runs an action by name from off the loop: a plugin's, the
// UI's (local ones on the loop) or, failing those, the server's.
func (u *UI) runNamed(ctx context.Context, name string, args json.RawMessage) error {
	if u.plugins.HasAction(name) {
		return u.plugins.RunAction(ctx, name, args)
	}
	if a, ok := Find(Actions(), name); ok {
		if a.Local {
			u.post(localMsg{name, args})
			return nil
		}
		return a.Run(ctx, u.env(), args)
	}
	u.snapMu.Lock()
	c, sid, focused := u.snap.conn, u.snap.sid, u.snap.focused
	u.snapMu.Unlock()
	if c == nil {
		return errors.New("not connected: reconnecting")
	}
	req := map[string]any{"action": name, "session_id": sid}
	if focused != "" {
		req["block_id"] = focused
	}
	if len(args) > 0 && string(args) != "null" {
		req["args"] = args
	}
	return c.Call(ctx, "client.action", req, nil)
}

// ---- ui.find ----------------------------------------------------------------

// findSource is ui.find: the entries of a finder source, the UI's
// plugins' or the server's; with no source named, a finder of them.
func (u *UI) findSource(raw json.RawMessage) {
	var a struct {
		Source string `json:"source"`
		Query  string `json:"query"`
	}
	_ = json.Unmarshal(raw, &a)
	c := u.st.Conn
	sid, focused := u.o.SessionID, u.focused()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		type source struct{ name, title, from string }
		var sources []source
		for _, f := range u.plugins.Finders() {
			sources = append(sources, source{f.Name, f.Title, "client"})
		}
		if c != nil {
			var out struct {
				Finders []struct{ Name, Title string } `json:"finders"`
			}
			if err := c.Call(ctx, "nemo.finder.list", nil, &out); err == nil {
				for _, f := range out.Finders {
					sources = append(sources, source{f.Name, f.Title, "server"})
				}
			}
		}
		if a.Source == "" {
			if len(sources) == 0 {
				u.post(noticeMsg(u.text("message.no_finder")))
				return
			}
			sort.SliceStable(sources, func(i, j int) bool { return sources[i].title < sources[j].title })
			items := make([]finder.Item, len(sources))
			for i, s := range sources {
				items[i] = finder.Item{Title: s.title, Keywords: s.name, Hint: s.from, Value: s.name}
			}
			u.post(func() {
				u.showFinder(finder.New(u.text("finder.sources"), items, nil), func(it finder.Item) {
					b, _ := json.Marshal(map[string]string{"source": it.Value.(string)})
					u.findSource(b)
				})
			})
			return
		}
		var items []plugin.Item
		var err error
		title := a.Source
		found := false
		for _, s := range sources {
			if s.name != a.Source {
				continue
			}
			found, title = true, s.title
			if s.from == "client" {
				items, err = u.plugins.FinderItems(ctx, s.name, a.Query)
			} else {
				var out struct {
					Items []plugin.Item `json:"items"`
				}
				err = c.Call(ctx, "nemo.finder.items", map[string]any{"name": s.name, "query": a.Query, "session_id": sid, "block_id": focused}, &out)
				items = out.Items
			}
			break
		}
		switch {
		case !found:
			err = fmt.Errorf("no finder source is named %q", a.Source)
		case err == nil && len(items) == 0:
			err = errors.New(u.text("message.finder_empty"))
		}
		if err != nil {
			u.post(noticeMsg(title + ": " + err.Error()))
			return
		}
		fi := make([]finder.Item, len(items))
		for i, it := range items {
			fi[i] = finder.Item{Title: it.Text, Hint: it.Detail, Value: it}
		}
		u.post(func() {
			u.showFinder(finder.New(title, fi, nil), func(it finder.Item) {
				pi := it.Value.(plugin.Item)
				if pi.Action == "" {
					return
				}
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
					defer cancel()
					if err := u.runNamed(ctx, pi.Action, pi.Args); err != nil {
						u.post(noticeMsg(pi.Action + ": " + err.Error()))
					}
				}()
			})
		})
	}()
}
