// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// The panel owns only presentation state. Plugin code runs with its
// own coroutine and is allowed to wait for input without holding p.mu.
type luaPanel struct {
	p              *panel
	def            *nlua.BlockType
	block          *nlua.CustomBlock
	status         map[string]nlua.BlockStatus
	session        atomic.Pointer[string]
	actionSession  *string
	options, state json.RawMessage
	changes        chan struct{}
	watching       bool
	busy           bool
	caller         *conn
	action         string
	release        chan struct{}
	cancel         context.CancelFunc
}

type savedPlugin struct {
	Options json.RawMessage `json:"options,omitempty"`
	State   json.RawMessage `json:"state,omitempty"`
}

func (p *panel) isLua() bool { _, ok := p.model.(*luaPanel); return ok }

func (s *Server) newLuaPanel(b *Block, sid string, d *nlua.BlockType, options, state json.RawMessage) {
	m := &luaPanel{def: d, options: options, state: state, changes: make(chan struct{}, 1)}
	m.session.Store(&sid)
	b.Creator = d.Creator
	s.newPanel(b, m)
	m.p = b.term.ui
	m.p.headless.Store(!d.Screen())
}

// Run create hooks only once the containing layout has committed. This
// starts timers even on an unopened block, without allocating a screen.
// A racing first display synchronizes through the same panel lock.
func (b *Block) startLua() {
	if b.term == nil || b.term.ui == nil {
		return
	}
	if m, ok := b.term.ui.model.(*luaPanel); ok {
		go func() {
			p := m.p
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.closed.Load() && !m.watching {
				m.initialize()
			}
		}()
	}
}

func (m *luaPanel) initialize() {
	m.syncType()
	if !m.watching {
		m.watching = true
		go m.watch()
	}
}

func (p *panel) refreshConfig() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
		return
	}
	p.setKeys()
	if m, ok := p.model.(*luaPanel); ok && m.watching {
		if m.busy {
			m.signal()
			return
		}
		m.syncType()
	}
	p.drawLocked()
}

func (p *panel) setKeys() {
	b := p.t.block
	keys := catalog()[b.Creator].keys
	if m, ok := p.model.(*luaPanel); ok {
		keys = moduleKeys(m.def)
	}
	p.defaults = keys
	p.lastKeys = p.ownerKeys.Load()
	p.keys = p.bindings(p.lastKeys)
}

// nil means terminal bytes or a pane without an owner. An interactive
// client with no overrides still gets the server configuration.
func (p *panel) bindings(layers *ownerKeys) []actionKey {
	if layers == nil {
		return p.defaults
	}
	cfg := p.t.srv.configuration.current.Load()
	return buildBindings(cfg, layers, false).effective(p.t.block.Creator, p.defaults)
}

func (m *luaPanel) syncType() {
	p := m.p
	s := p.t.srv
	d := s.findType(p.t.block.Flavor)
	if d == m.def && m.block != nil {
		return
	}
	if m.block != nil {
		m.block.Close()
		m.block = nil
	}
	if d == nil {
		p.status = "Plugin unavailable"
		return
	}
	m.def = d
	p.headless.Store(!d.Screen())
	p.setKeys()
	hook := nlua.BlockHooks{SessionID: m.sessionID, Caller: s.pluginCaller(d.Plugin), Changed: m.signal, Prompt: m.prompt}
	m.block = d.NewBlock(p.t.block.ID, m.options, m.state, hook)
	if err := m.block.Create(context.Background()); err != nil {
		p.status = err.Error()
	} else {
		p.status = ""
		p.remember()
	}
}

func (m *luaPanel) signal() {
	select {
	case m.changes <- struct{}{}:
	default:
	}
}

func (m *luaPanel) watch() {
	p := m.p
	var last time.Time
	for {
		select {
		case <-p.t.procDone:
			return
		case <-m.changes:
		}
		// Coalesce timer callbacks. Off-screen panels keep receiving
		// changes but drawing at the display rate would waste CPU.
		interval := time.Second / 60
		p.t.outMu.Lock()
		if len(p.t.subs) == 0 {
			interval = time.Second
		}
		p.t.outMu.Unlock()
		select {
		case <-p.t.procDone:
			return
		case <-time.After(max(0, interval-time.Since(last))):
		}
		p.mu.Lock()
		if p.closed.Load() {
			p.mu.Unlock()
			return
		}
		last = time.Now()
		if m.busy {
			p.mu.Unlock()
			m.signal()
			continue
		}
		m.syncType()
		if m.block == nil {
			p.mu.Unlock()
			continue
		}
		effects := m.block.Effects()
		old := p.saved.Load()
		p.remember()
		if next := p.saved.Load(); next != nil && (old == nil || !bytes.Equal(*old, *next)) {
			p.t.srv.requestSave()
		}
		p.drawLocked()
		p.mu.Unlock()
		m.apply(effects)
	}
}

func (m *luaPanel) apply(effects []nlua.BlockEffect) {
	p := m.p
	t := p.t
	s := t.srv
	for _, fx := range effects {
		switch fx.Kind {
		case "copy":
			t.onClipboard([]byte("c;" + base64.StdEncoding.EncodeToString([]byte(fx.Text))))
		case "set_title":
			t.onTitle(fx.Text, nil)
		case "emit":
			s.blockEvent(t.block, fx.Text, fx.Data)
		case "close":
			s.mu.Lock()
			var sid string
			for _, sess := range s.sessions {
				if b, _ := findAnyBlock(sess, t.block.ID); b == t.block {
					sid = sess.ID
					break
				}
			}
			owner := t.block.owner
			s.mu.Unlock()
			if sid != "" {
				if owner == nil {
					owner = s.pluginConn("block")
				}
				_, _ = s.mBlockClose(owner, rawJSON(o("block_id", t.block.ID, "session_id", sid)))
			}
		}
	}
}

func (m *luaPanel) Enabled(name string) bool {
	st, ok := m.status[name]
	return ok && st.Visible && !st.Disabled
}

func (m *luaPanel) Method(string, blockui.Args) (any, blockui.Effect, *proto.Error) {
	// Dynamic methods use their declared arguments rather than file arguments.
	return nil, blockui.Effect{}, proto.Errorf("method_not_found", "no such block method")
}

func (m *luaPanel) Draw(w, h int) []string {
	if m.block == nil {
		return []string{"Plugin unavailable"}
	}
	statuses, err := m.block.Statuses(context.Background())
	if err != nil {
		return []string{err.Error()}
	}
	m.status = statuses
	hints := []nlua.BlockHint{}
	keys := m.visibleKeys()
	for _, d := range m.def.Methods {
		if d.Hint == "" || !m.status[d.Name].Visible {
			continue
		}
		key := ""
		for _, k := range keys {
			if k.Action != d.Name {
				continue
			}
			if !k.bound {
				key = k.Key
				break
			}
			if key == "" && k.args == "" {
				key = k.Key
			}
		}
		if key == "" && len(d.Keys) > 0 {
			key = d.Keys[0]
		}
		if key != "" {
			hints = append(hints, nlua.BlockHint{Key: key, Label: d.Hint, Priority: d.Priority})
		}
	}
	lines, err := m.block.Draw(context.Background(), w, h, hints)
	if err != nil {
		return []string{err.Error()}
	}
	return lines
}

// A hidden action does not reserve a shared key. A disabled action
// with an explanation does, and pressing the key shows that reason.
func (m *luaPanel) visibleKeys() []actionKey {
	used := map[string]bool{}
	var keys []actionKey
	for _, k := range m.p.keys {
		if !used[k.Key] && m.status[k.Action].Visible {
			keys = append(keys, k)
			used[k.Key] = true
		}
	}
	return keys
}

func (m *luaPanel) shortcuts() []panelShortcut {
	list := []panelShortcut{}
	keys := m.visibleKeys()
	for _, a := range m.def.Methods {
		status := m.status[a.Name]
		if a.Title == "" || !status.Visible {
			continue
		}
		v := panelShortcut{
			Action:         a.Name,
			Method:         a.Name,
			Title:          a.Title,
			Category:       a.Category,
			Description:    a.Description,
			Checked:        status.Checked,
			DisabledReason: status.Reason,
		}
		var entries []panelShortcut
		for _, k := range keys {
			if k.Action != a.Name {
				continue
			}
			if k.args == "" {
				v.Keys = append(v.Keys, k.Key)
				continue
			}
			entry := v
			entry.Keys = []string{k.Key}
			entry.Args = json.RawMessage(k.args)
			entry.Title = shortcutTitle(v.Title, entry.Args)
			entries = append(entries, entry)
		}
		if len(v.Keys) > 0 || len(entries) == 0 {
			list = append(list, v)
		}
		list = append(list, entries...)
	}
	slices.SortStableFunc(list, func(a, b panelShortcut) int {
		return strings.Compare(a.Category, b.Category)
	})
	return list
}

// invoke consumes p.mu. An action can wait for a prompt. Key events,
// redraws and close must remain able to reach the panel meanwhile.
func (m *luaPanel) invoke(c *conn, name string, raw json.RawMessage) (any, *proto.Error) {
	p := m.p
	if m.busy || m.block == nil {
		p.mu.Unlock()
		return nil, proto.Errorf("conflict", "plugin is busy or unavailable")
	}
	if m.def.Lookup(name) == nil {
		p.mu.Unlock()
		return nil, proto.Errorf("not_found", "the block has no method %q", name)
	}
	b := m.block
	return m.run(c, p.t.block.Creator+"."+name, func(ctx context.Context) (any, error) { return b.Call(ctx, name, raw) })
}

func (m *luaPanel) key(c *conn, key, text string, repeat bool) bool {
	if m.busy || m.block == nil {
		return true
	}
	if !m.def.HasKeyHandler() {
		return false
	}
	b := m.block
	v, e := m.run(c, "", func(ctx context.Context) (any, error) { return b.Key(ctx, key, text, repeat) })
	m.p.mu.Lock()
	return e != nil || m.p.closed.Load() || v != false
}

// Synchronous for ordinary methods. As soon as a plugin asks a question,
// let the invoking connection read the reply or the next keystroke.
func (m *luaPanel) run(c *conn, action string, fn func(context.Context) (any, error)) (any, *proto.Error) {
	p := m.p
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	m.actionSession = m.session.Load()
	m.busy, m.caller, m.action, m.release, m.cancel = true, c, action, release, cancel
	b := m.block
	p.mu.Unlock()
	done := make(chan performResult, 1)
	go func() {
		defer cancel()
		v, err := fn(ctx)
		p.mu.Lock()
		m.actionSession = nil
		m.busy, m.caller, m.action, m.release, m.cancel = false, nil, "", nil, nil
		var perr *proto.Error
		if err != nil {
			if !errors.As(err, &perr) {
				perr = proto.Errorf("internal", "%s", err)
			}
			p.status = err.Error()
		} else {
			p.status = ""
		}
		effects := b.Effects()
		if !p.closed.Load() {
			p.remember()
			p.drawLocked()
		}
		p.mu.Unlock()
		p.t.srv.requestSave()
		m.apply(effects)
		if v == nil {
			v = json.RawMessage("null")
		}
		done <- performResult{v, perr}
	}()
	select {
	case res := <-done:
		return res.out, res.err
	case <-release:
		return o(), nil
	case <-p.t.procDone:
		return nil, proto.Errorf("block_unavailable", "block has closed")
	}
}

// move runs under the session tree lock. Publish the new session
// immediately. Any old action is cancelled outside the lock. A rapid
// round trip still creates a new generation (a distinct pointer).
func (m *luaPanel) move(sid string) {
	m.session.Store(&sid)
	go func() {
		m.p.mu.Lock()
		defer m.p.mu.Unlock()
		if m.cancel != nil && m.actionSession != m.session.Load() {
			m.cancel()
		}
	}()
}

func (m *luaPanel) sessionID() string {
	if id := m.session.Load(); id != nil {
		return *id
	}
	return ""
}
