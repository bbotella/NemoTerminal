// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package plugin runs the terminal UI's client plugins (TUI-PLUG-001,
// -003, -004): each in a Lua state of its own, on a goroutine of its own,
// so that a slow plugin holds up neither the keys nor the drawing. The UI
// draws what the plugins last gave (status segments, tab decorations,
// overlays); the plugins hear of what happens through events.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	lua "github.com/yuin/gopher-lua"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/tui/config"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// FailureLimit is how many failures in a row turn a plugin off until the
// plugins are loaded again.
const FailureLimit = 3

// LoadLimit bounds running a plugin's file; CallLimit one call into it
// (an action, a handler, a segment, a key).
var (
	LoadLimit = 2 * time.Second
	CallLimit = 10 * time.Second
)

// MaxState bounds what one plugin keeps, as JSON.
const MaxState = 256 << 10

// Host is what the plugins act on: the UI. Its methods may be called from
// any goroutine.
type Host interface {
	// Call makes a request to the server, as the UI does.
	Call(ctx context.Context, method string, payload, out any) error
	// Run runs an action by name: the UI's, a plugin's or the server's.
	Run(ctx context.Context, action string, args json.RawMessage) error
	// Notify shows text in the status bar.
	Notify(text string)
	// Changed says that what the plugins draw changed.
	Changed()
	// Context is where the UI is.
	Context() Context
	// Pick shows a finder of items; done gets the index chosen, or -1.
	Pick(title string, items []Item, done func(int))
}

// Context is where the UI is: what actions and handlers see as ctx.
type Context struct {
	SessionID string `json:"session_id,omitempty"`
	WindowID  string `json:"window_id,omitempty"`
	BlockID   string `json:"block_id,omitempty"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

// Segment is a piece of styled text.
type Segment struct {
	Text  string
	Style uv.Style
}

// Item is a finder entry: what it shows, and the action choosing it runs.
type Item struct {
	Text   string          `json:"text"`
	Detail string          `json:"detail,omitempty"`
	Action string          `json:"action,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Action is an action a plugin declares.
type Action struct {
	Name, Title, Description, Category string
	Args                               map[string]any
}

// Finder is a finder source a plugin declares.
type Finder struct{ Name, Title string }

// Tab is a tab as decorations see it.
type Tab struct {
	WindowID string `json:"window_id"`
	Label    string `json:"label"`
	Index    int    `json:"index"`
	Active   bool   `json:"active"`
	Activity bool   `json:"activity"`
	Bell     bool   `json:"bell"`
}

// Overlay is a floating panel a plugin draws.
type Overlay struct {
	ID            int
	Plugin        string
	Title         string
	Width, Height int // inside the border
	Lines         [][]Segment
}

// State is a plugin as the manager found it.
type State struct {
	Name, Version, Dir string
	Disabled           bool
	Err                string
}

// Manager holds the loaded client plugins.
type Manager struct {
	host Host
	// Diagnostics are the problems found loading, one line each.
	Diagnostics []string

	mu       sync.Mutex
	plugins  []*Plugin
	states   []State
	overlays []*overlay // bottom first; the last one has the keys
	nextID   int
	closed   bool
}

// Plugin is one running client plugin.
type Plugin struct {
	m                  *Manager
	Name, Version, Dir string

	reqs chan func()
	quit chan struct{}
	done chan struct{}
	L    *lua.LState // used only on the plugin's goroutine
	tick *time.Ticker

	loading  bool
	actions  map[string]*lua.LFunction
	decls    []Action
	binds    []keymatch.Binding
	segs     []*segment
	decorate *lua.LFunction
	finders  map[string]*lua.LFunction
	fdecls   []Finder
	handlers []handler

	// Under m.mu.
	err         string
	failures    int
	decorations map[string]string
	stateData   map[string]map[string]any
	stateRaw    json.RawMessage
}

type handler struct {
	name string
	fn   *lua.LFunction
}

type segment struct {
	name  string
	right bool
	every time.Duration
	fn    *lua.LFunction
	value []Segment // under m.mu
}

type overlay struct {
	Overlay
	p     *Plugin
	draw  *lua.LFunction
	key   *lua.LFunction
	mouse *lua.LFunction
}

// Load runs the enabled client plugins under dir. saved is what they
// kept the last time (state.File.Plugins).
func Load(dir string, saved map[string]json.RawMessage, host Host) *Manager {
	m := &Manager{host: host}
	if dir == "" {
		return m
	}
	found, _, err := clientcore.DiscoverPlugins(dir)
	if err != nil {
		m.Diagnostics = append(m.Diagnostics, "plugins: "+err.Error())
	}
	for _, f := range found {
		if f.Err == nil && !f.Manifest.Client() {
			continue // a server plugin
		}
		st := State{Name: f.Name(), Version: f.Manifest.Version, Dir: f.Dir}
		switch {
		case f.Err != nil:
			st.Err = f.Err.Error()
		case f.Disabled():
			st.Disabled = true
		default:
			p, err := m.start(f, saved[f.Name()])
			if err != nil {
				st.Err = err.Error()
			} else {
				m.plugins = append(m.plugins, p)
			}
		}
		if st.Err != "" {
			m.Diagnostics = append(m.Diagnostics, fmt.Sprintf("plugin %s is off: %s", st.Name, st.Err))
		}
		m.states = append(m.states, st)
	}
	return m
}

// start loads one plugin and starts its goroutine.
func (m *Manager) start(f clientcore.FoundPlugin, saved json.RawMessage) (*Plugin, error) {
	path := filepath.Join(f.Dir, clientcore.PluginClientFile)
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &Plugin{m: m, Name: f.Name(), Version: f.Manifest.Version, Dir: f.Dir, reqs: make(chan func(), 64),
		quit: make(chan struct{}), done: make(chan struct{}), actions: map[string]*lua.LFunction{},
		finders: map[string]*lua.LFunction{}, decorations: map[string]string{}, stateData: map[string]map[string]any{}}
	if len(saved) > 0 {
		_ = json.Unmarshal(saved, &p.stateData)
		if p.stateData == nil {
			p.stateData = map[string]map[string]any{}
		}
		p.stateRaw = append(json.RawMessage(nil), saved...)
	}
	loaded := make(chan error, 1)
	go p.serve(func() { loaded <- p.load(path, string(src)) })
	if err := <-loaded; err != nil {
		p.stop()
		return nil, err
	}
	var every time.Duration
	for _, s := range p.segs {
		if s.every > 0 && (every == 0 || s.every < every) {
			every = s.every
		}
	}
	if every > 0 {
		p.tick = time.NewTicker(every)
		go p.ticks()
	}
	p.async(p.refresh)
	return p, nil
}

// serve runs the plugin's work in order until stopped.
func (p *Plugin) serve(first func()) {
	defer close(p.done)
	first()
	for {
		select {
		case f := <-p.reqs:
			f()
		case <-p.quit:
			if p.L != nil {
				p.L.Close()
			}
			return
		}
	}
}

func (p *Plugin) ticks() {
	for {
		select {
		case <-p.tick.C:
			p.async(p.refresh)
		case <-p.quit:
			return
		}
	}
}

func (p *Plugin) stop() {
	if p.tick != nil {
		p.tick.Stop()
	}
	select {
	case <-p.quit:
	default:
		close(p.quit)
	}
	<-p.done
}

// async queues f on the plugin's goroutine; when the queue is full, f is
// dropped (the plugin is too busy for it).
func (p *Plugin) async(f func()) {
	select {
	case p.reqs <- f:
	case <-p.quit:
	default:
	}
}

// sync runs f on the plugin's goroutine and waits for it.
func (p *Plugin) sync(ctx context.Context, f func() error) error {
	res := make(chan error, 1)
	select {
	case p.reqs <- func() { res <- f() }:
	case <-p.quit:
		return errors.New("plugin " + p.Name + " has stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-res:
		return err
	case <-p.quit:
		return errors.New("plugin " + p.Name + " has stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// off reports why the plugin is off, or "".
func (p *Plugin) off() string {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	return p.err
}

// note counts a call's outcome; failing FailureLimit times in a row
// turns the plugin off.
func (p *Plugin) note(err error) {
	if err == nil {
		p.m.mu.Lock()
		p.failures = 0
		p.m.mu.Unlock()
		return
	}
	p.m.mu.Lock()
	p.failures++
	turnOff := p.failures >= FailureLimit && p.err == ""
	if turnOff {
		p.err = fmt.Sprintf("it failed %d times in a row, the last time with: %v", p.failures, err)
		kept := p.m.overlays[:0]
		for _, o := range p.m.overlays {
			if o.p != p {
				kept = append(kept, o)
			}
		}
		p.m.overlays = kept
		for _, s := range p.segs {
			s.value = nil
		}
		p.decorations = map[string]string{}
		for i := range p.m.states {
			if p.m.states[i].Name == p.Name {
				p.m.states[i].Err = p.err
			}
		}
	}
	msg := p.err
	p.m.mu.Unlock()
	if turnOff {
		p.m.host.Notify(fmt.Sprintf("plugin %s is off: %s", p.Name, msg))
		p.m.host.Changed()
	}
}

// call runs fn(args...) in the plugin's state, bounded by CallLimit, on
// its goroutine; it returns fn's first result.
func (p *Plugin) call(fn *lua.LFunction, args ...lua.LValue) (lua.LValue, error) {
	ctx := p.L.Context()
	if ctx == nil {
		// The outermost call: bounded. A call from within one (an
		// overlay drawn by an action) runs under the outer bound.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), CallLimit)
		defer cancel()
		p.L.SetContext(ctx)
		defer p.L.RemoveContext()
	}
	err := p.L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}, args...)
	if err != nil {
		if ctx.Err() != nil {
			return lua.LNil, fmt.Errorf("it ran longer than %v", CallLimit)
		}
		return lua.LNil, errors.New(strings.ReplaceAll(luaMessage(err), p.Dir+"/", ""))
	}
	v := p.L.Get(-1)
	p.L.Pop(1)
	return v, nil
}

func luaMessage(err error) string {
	if ae, ok := err.(*lua.ApiError); ok {
		if s, ok := ae.Object.(lua.LString); ok {
			return string(s)
		}
		return ae.Object.String()
	}
	return err.Error()
}

// ctxTable is ctx as Lua sees it.
func (p *Plugin) ctxTable() *lua.LTable {
	return toLua(p.L, p.m.host.Context()).(*lua.LTable)
}

// refresh computes the segments again, then the decorations.
func (p *Plugin) refresh() {
	if p.off() != "" {
		return
	}
	changed := false
	for _, s := range p.segs {
		// Only failures count here: a segment that works says nothing of
		// whether the action before it did.
		v, err := p.call(s.fn, p.ctxTable())
		if err != nil {
			p.note(err)
			continue
		}
		segs, err := segmentsOf(p.Name+" segment "+s.name, v)
		if err != nil {
			p.note(err)
			continue
		}
		p.m.mu.Lock()
		if !equalSegments(s.value, segs) {
			s.value, changed = segs, true
		}
		p.m.mu.Unlock()
	}
	if changed {
		p.m.host.Changed()
	}
}

func equalSegments(a, b []Segment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Text != b[i].Text || !a[i].Style.Equal(&b[i].Style) {
			return false
		}
	}
	return true
}

// segmentsOf reads what a segment function returned: a string, a table
// {text=, style=}, or a list of either.
func segmentsOf(what string, v lua.LValue) ([]Segment, error) {
	g := toGo(v)
	var out []Segment
	var one func(x any) error
	one = func(x any) error {
		switch x := x.(type) {
		case nil:
		case string:
			if x != "" {
				out = append(out, Segment{Text: x})
			}
		case float64:
			out = append(out, Segment{Text: fmt.Sprint(x)})
		case map[string]any:
			t, _ := x["text"].(string)
			var st uv.Style
			if sm, ok := x["style"].(map[string]any); ok {
				var err error
				if st, err = config.ParseStyle(what, sm); err != nil {
					return err
				}
			}
			if t != "" {
				out = append(out, Segment{Text: t, Style: st})
			}
		case []any:
			for _, e := range x {
				if err := one(e); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%s: a segment is a string or {text=, style=}", what)
		}
		return nil
	}
	return out, one(g)
}

// ---- what the UI asks -------------------------------------------------------

// States are the plugins found, running or not.
func (m *Manager) States() []State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]State(nil), m.states...)
}

// Actions are the actions of the running plugins.
func (m *Manager) Actions() []Action {
	var out []Action
	for _, p := range m.plugins {
		out = append(out, p.decls...)
	}
	return out
}

// Bindings are the running plugins' key bindings.
func (m *Manager) Bindings() []keymatch.Binding {
	var out []keymatch.Binding
	for _, p := range m.plugins {
		out = append(out, p.binds...)
	}
	return out
}

// Finders are the running plugins' finder sources.
func (m *Manager) Finders() []Finder {
	var out []Finder
	for _, p := range m.plugins {
		if p.off() == "" {
			out = append(out, p.fdecls...)
		}
	}
	return out
}

func (m *Manager) owner(name string) *Plugin {
	i := strings.IndexByte(name, '.')
	if i < 0 {
		return nil
	}
	for _, p := range m.plugins {
		if p.Name == name[:i] {
			return p
		}
	}
	return nil
}

// HasAction reports whether a running plugin declares name.
func (m *Manager) HasAction(name string) bool {
	p := m.owner(name)
	return p != nil && p.actions[name] != nil
}

// RunAction runs a plugin's action.
func (m *Manager) RunAction(ctx context.Context, name string, args json.RawMessage) error {
	p := m.owner(name)
	if p == nil || p.actions[name] == nil {
		return fmt.Errorf("no plugin action %q", name)
	}
	if msg := p.off(); msg != "" {
		return fmt.Errorf("plugin %s is off: %s", p.Name, msg)
	}
	var a any = map[string]any{}
	if len(args) > 0 && string(args) != "null" {
		_ = json.Unmarshal(args, &a)
	}
	return p.sync(ctx, func() error {
		_, err := p.call(p.actions[name], p.ctxTable(), toLua(p.L, a))
		p.note(err)
		p.refresh()
		return err
	})
}

// FinderItems asks a plugin's finder source for its entries.
func (m *Manager) FinderItems(ctx context.Context, name, query string) ([]Item, error) {
	p := m.owner(name)
	if p == nil || p.finders[name] == nil {
		return nil, fmt.Errorf("no plugin finder %q", name)
	}
	if msg := p.off(); msg != "" {
		return nil, fmt.Errorf("plugin %s is off: %s", p.Name, msg)
	}
	var items []Item
	err := p.sync(ctx, func() error {
		v, err := p.call(p.finders[name], p.ctxTable(), lua.LString(query))
		if err == nil {
			items, err = p.items(name, v)
		}
		p.note(err)
		return err
	})
	return items, err
}

// items reads a finder source's entries.
func (p *Plugin) items(name string, v lua.LValue) ([]Item, error) {
	list, ok := toGo(v).([]any)
	if m, isMap := toGo(v).(map[string]any); isMap && len(m) == 0 {
		list, ok = nil, true
	}
	if !ok {
		return nil, fmt.Errorf("finder %s must return a list of entries", name)
	}
	out := []Item{}
	for i, e := range list {
		var it Item
		switch x := e.(type) {
		case string:
			it.Text = x
		case map[string]any:
			it.Text, _ = x["text"].(string)
			it.Detail, _ = x["detail"].(string)
			it.Action, _ = x["action"].(string)
			if a, ok := x["args"]; ok {
				it.Args, _ = json.Marshal(a)
			}
		}
		if it.Text == "" {
			return nil, fmt.Errorf("finder %s: entry %d needs text", name, i+1)
		}
		if it.Action != "" && !strings.Contains(it.Action, ".") {
			it.Action = p.Name + "." + it.Action
		}
		out = append(out, it)
	}
	return out, nil
}

// Segments are the status bar's plugin segments, left and right, as the
// plugins last gave them.
func (m *Manager) Segments() (left, right []Segment) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.plugins {
		for _, s := range p.segs {
			if s.right {
				right = append(right, s.value...)
			} else {
				left = append(left, s.value...)
			}
		}
	}
	return left, right
}

// Decoration is what the plugins add to a tab's label.
func (m *Manager) Decoration(windowID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	for _, p := range m.plugins {
		b.WriteString(p.decorations[windowID])
	}
	return b.String()
}

// SetTabs hands the tabs to the plugins that decorate them.
func (m *Manager) SetTabs(tabs []Tab) {
	for _, p := range m.plugins {
		if p.decorate == nil {
			continue
		}
		p := p
		p.async(func() {
			if p.off() != "" {
				return
			}
			dec := map[string]string{}
			for _, t := range tabs {
				v, err := p.call(p.decorate, p.ctxTable(), toLua(p.L, t))
				if err != nil {
					p.note(err)
					return
				}
				if s, ok := v.(lua.LString); ok && s != "" {
					dec[t.WindowID] = string(s)
				}
			}
			p.m.mu.Lock()
			same := len(dec) == len(p.decorations)
			for k, v := range dec {
				if p.decorations[k] != v {
					same = false
				}
			}
			p.decorations = dec
			p.m.mu.Unlock()
			if !same {
				p.m.host.Changed()
			}
		})
	}
}

// Event hands an event to the plugins' handlers: name is a UI event
// (focus, tab, session, resize) or a server event's type. The segments
// are computed again after it.
func (m *Manager) Event(name string, ev map[string]any) {
	for _, p := range m.plugins {
		var fns []*lua.LFunction
		for _, h := range p.handlers {
			if h.name == name || h.name == "*" {
				fns = append(fns, h.fn)
			}
		}
		if len(fns) == 0 && len(p.segs) == 0 {
			continue
		}
		p := p
		p.async(func() {
			if p.off() != "" {
				return
			}
			for _, fn := range fns {
				e := map[string]any{"type": name}
				for k, v := range ev {
					e[k] = v
				}
				_, err := p.call(fn, p.ctxTable(), toLua(p.L, e))
				p.note(err)
			}
			p.refresh()
		})
	}
}

// Overlays are the open overlays, bottom first.
func (m *Manager) Overlays() []Overlay {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Overlay, 0, len(m.overlays))
	for _, o := range m.overlays {
		out = append(out, o.Overlay)
	}
	return out
}

// Focused is the overlay that has the keys, if any.
func (m *Manager) Focused() (Overlay, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.overlays) == 0 {
		return Overlay{}, false
	}
	return m.overlays[len(m.overlays)-1].Overlay, true
}

func (m *Manager) overlayByID(id int) *overlay {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.overlays {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// Close closes an overlay.
func (m *Manager) CloseOverlay(id int) {
	m.mu.Lock()
	kept := m.overlays[:0]
	for _, o := range m.overlays {
		if o.ID != id {
			kept = append(kept, o)
		}
	}
	m.overlays = kept
	m.mu.Unlock()
	m.host.Changed()
}

// OverlayKey hands a key to the focused overlay. Its key function
// returning "close" closes it; returning nothing (not true) for escape
// closes it too.
func (m *Manager) OverlayKey(id int, key map[string]any) {
	o := m.overlayByID(id)
	if o == nil {
		return
	}
	o.p.async(func() {
		res := lua.LValue(lua.LNil)
		if o.key != nil {
			v, err := o.p.call(o.key, o.p.ctxTable(), toLua(o.p.L, key))
			o.p.note(err)
			res = v
		}
		if res == lua.LString("close") || (res != lua.LTrue && key["key"] == "escape") {
			m.CloseOverlay(id)
			return
		}
		o.p.redraw(o)
	})
}

// OverlayMouse hands a mouse event, at x, y inside the overlay, to it.
func (m *Manager) OverlayMouse(id int, ev map[string]any) {
	o := m.overlayByID(id)
	if o == nil || o.mouse == nil {
		return
	}
	o.p.async(func() {
		v, err := o.p.call(o.mouse, o.p.ctxTable(), toLua(o.p.L, ev))
		o.p.note(err)
		if v == lua.LString("close") {
			m.CloseOverlay(id)
			return
		}
		o.p.redraw(o)
	})
}

// redraw asks an overlay's draw function for its lines.
func (p *Plugin) redraw(o *overlay) {
	if o.draw == nil {
		return
	}
	v, err := p.call(o.draw, p.ctxTable(), toLua(p.L, map[string]any{"width": o.Width, "height": o.Height}))
	if err != nil {
		p.note(err)
		return
	}
	var lines [][]Segment
	switch x := v.(type) {
	case *lua.LTable:
		for i := 1; i <= x.Len(); i++ {
			segs, err := segmentsOf(p.Name+" overlay", x.RawGetInt(i))
			if err != nil {
				p.note(err)
				return
			}
			lines = append(lines, segs)
		}
	case lua.LString:
		for _, l := range strings.Split(string(x), "\n") {
			lines = append(lines, []Segment{{Text: l}})
		}
	}
	p.m.mu.Lock()
	o.Lines = lines
	p.m.mu.Unlock()
	p.m.host.Changed()
}

// Saved is what the plugins keep, by plugin, for state.File.Plugins.
func (m *Manager) Saved() map[string]json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out map[string]json.RawMessage
	for _, p := range m.plugins {
		if len(p.stateRaw) > 0 {
			if out == nil {
				out = map[string]json.RawMessage{}
			}
			out[p.Name] = p.stateRaw
		}
	}
	return out
}

// Close stops every plugin.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	ps := m.plugins
	m.mu.Unlock()
	for _, p := range ps {
		p.stop()
	}
}

// sortedKeys returns m's keys sorted.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
