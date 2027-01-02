// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/internal/blockui"
	"github.com/bbotella/NemoTerminal/internal/keyenc"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A panel has a terminal screen but no subprocess. It speaks the same
// terminal data protocols, sizing and capture as a normal shell. The
// server lock never waits for a directory listing, decode or redraw.
type panel struct {
	reading       *folderRead
	headless      atomic.Bool
	ownerKeys     atomic.Pointer[ownerKeys]
	lastKeys      *ownerKeys
	clicked       string
	clickTime     time.Time
	screenStarted bool
	t             *termBlock
	mu            sync.Mutex
	model         panelModel
	active        bool
	closed        atomic.Bool
	help          bool
	helpIndex     int
	popup         shortcutPopup
	mouseEnabled  bool
	prompt        *blockui.Effect
	question      *panelQuestion
	cursor        int
	status        string
	saved         atomic.Pointer[json.RawMessage]
	keys          []actionKey
	defaults      []actionKey
}

type panelModel interface {
	Draw(int, int) []string
	Method(string, blockui.Args) (any, blockui.Effect, *proto.Error)
	Enabled(string) bool
}

// A screenless Lua block keeps the same lifecycle and save logic as
// a visible block. Its deferred terminal is never opened or advertised.
func (b *Block) hasTerminalUI() bool {
	return b.term != nil && (b.term.ui == nil || !b.term.ui.headless.Load())
}

func (s *Server) newPanel(b *Block, model panelModel) {
	t := &termBlock{srv: s, block: b, procDone: make(chan struct{}), readerDone: make(chan struct{})}
	t.vt = vt.NewPanel(vt.Options{Cols: 80, Rows: 24, Engine: s.engine()})
	t.reqCols.Store(80)
	t.reqRows.Store(24)
	p := &panel{t: t, model: model, keys: catalog()[b.Creator].keys}
	t.ui = p
	b.term = t
	p.setKeys()
	p.remember()
}

func (p *panel) remember() {
	var v any
	switch m := p.model.(type) {
	case *blockui.Browser:
		v = o("working_dir", m.Dir, "hidden", m.Hidden)
	case *blockui.Viewer:
		v = o("items", m.Items, "index", m.Index)
	case *luaPanel:
		if m.block != nil {
			if state, err := m.block.State(); err == nil {
				m.state = state
			}
		}
		v = savedPlugin{Options: m.options, State: m.state}
	default:
		return
	}
	b := json.RawMessage(rawJSON(v))
	p.saved.Store(&b)
}

func (p *panel) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startLocked()
}

func (p *panel) startLocked() {
	p.syncKeysLocked()
	if p.active || p.closed.Load() {
		return
	}
	p.active = true
	var err error
	switch m := p.model.(type) {
	case *blockui.Browser:
		p.readFolderLocked((blockui.Folder{Dir: m.Dir, Hidden: m.Hidden}).Read)
	case *blockui.Viewer:
		if len(m.Items) > 0 {
			err = m.Load(m.Items, m.Index)
		}
	case *luaPanel:
		m.initialize()
	case *externalBlock:
		go m.ensureTerminal()
	case *tunnelPanel:
		go p.refresh()
	}
	if err != nil {
		p.status = err.Error()
	}
	p.drawLocked()
}

func (p *panel) refresh() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.t.procDone:
			return
		case <-tick.C:
			p.t.outMu.Lock()
			active := len(p.t.subs) != 0
			p.t.outMu.Unlock()
			if active {
				p.redraw()
			}
		}
	}
}

func (p *panel) redraw() { p.mu.Lock(); defer p.mu.Unlock(); p.drawLocked() }

func (p *panel) stop() {
	if !p.closed.CompareAndSwap(false, true) {
		return
	}
	t := p.t
	t.endRexStreams(closeBlockClosed, reasonBlockClosed)
	t.outMu.Lock()
	t.outDone = true
	for sub := range t.subs {
		if !sub.rex {
			sub.close()
		}
	}
	t.outMu.Unlock()
	close(t.procDone)
	close(t.readerDone)
	go func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.cancelReadLocked()
		if m, ok := p.model.(*luaPanel); ok && m.block != nil {
			if m.cancel != nil {
				m.cancel()
			}
			m.block.Close()
		}
		t.vt.Close()
	}()
}

type panelShortcut struct {
	Args           json.RawMessage `json:"args,omitempty"`
	Checked        bool            `json:"checked,omitempty"`
	DisabledReason string          `json:"disabled_reason,omitempty"`
	Category       string          `json:"category,omitempty"`
	Action         string          `json:"action"`
	Method         string          `json:"method"`
	Title          string          `json:"title"`
	Description    string          `json:"description,omitempty"`
	Keys           []string        `json:"keys,omitempty"`
}

func (p *panel) shortcuts() []panelShortcut {
	p.syncKeysLocked()
	if m, ok := p.model.(*luaPanel); ok {
		return m.shortcuts()
	}
	var out []panelShortcut
	for _, k := range p.keys {
		if !p.model.Enabled(k.Action) {
			continue
		}
		i := slices.IndexFunc(out, func(a panelShortcut) bool { return a.Action == k.Action })
		if i < 0 {
			i = len(out)
			out = append(out, panelShortcut{
				Action:      k.Action,
				Method:      k.Action,
				Title:       actionTitle(k.Action),
				Description: methodDescription(p.t.block.Creator, k.Action),
			})
		}
		out[i].Keys = append(out[i].Keys, k.Key)
	}
	// These commands are present even without a default binding.
	var action, after string
	switch p.model.(type) {
	case *blockui.Viewer:
		action, after = "show_view", "previous_view"
	case *blockui.Browser:
		action, after = "go_to", "go_home"
	}
	if action != "" && p.model.Enabled(action) && !slices.ContainsFunc(out, func(a panelShortcut) bool { return a.Action == action }) {
		pos := slices.IndexFunc(out, func(a panelShortcut) bool { return a.Action == after }) + 1
		item := panelShortcut{Action: action, Method: action, Title: actionTitle(action),
			Description: methodDescription(p.t.block.Creator, action)}
		out = slices.Insert(out, pos, item)
	}
	return out
}

func (p *panel) drawLocked() {
	p.syncKeysLocked()
	if !p.active || p.closed.Load() || p.headless.Load() || p.t.block.external != nil {
		return
	}
	w, h := p.t.vt.Size()
	w, h = max(1, min(1024, w)), max(1, min(512, h))
	var lines []string
	footer := "↑ ↓ move · / filter · R reload · q close · ? help"
	lines = p.model.Draw(w, h)
	switch p.model.(type) {
	case *blockui.Browser:
		footer = "enter open · h up · r rename · / filter · . hidden · q close · ? help"
	case *blockui.Viewer:
		footer = "tab view · x hex · i details · w wrap · R reload · q close · ? help"
	case *luaPanel:
		footer = ""
	case *tunnelPanel:
		footer = "? help"
	}
	if p.status != "" {
		footer = p.status
	}
	if p.reading != nil {
		footer = "Reading folder · Esc cancel"
	}
	if p.prompt != nil {
		text := []rune(p.prompt.Initial)
		p.cursor = max(0, min(p.cursor, len(text)))
		footer = actionTitle(p.prompt.Prompt) + "  " + string(text[:p.cursor]) + "▏" + string(text[p.cursor:])
		if p.question != nil {
			q := p.question
			footer = q.title + "  " + string(text[:p.cursor]) + "▏" + string(text[p.cursor:])
			if len(q.items) > 0 {
				q.search(p.prompt.Initial)
				rows := q.rows(w, min(h-1, 12))
				if len(rows) > 0 {
					start := h - 1 - len(rows)
					if len(lines) > start {
						lines = lines[:start]
					}
					for len(lines) < start {
						lines = append(lines, "")
					}
					lines = append(lines, rows...)
				}
			}
		}
	}
	var buf strings.Builder
	if !p.screenStarted {
		// Ask for unambiguous keys, repeats, release and text on the
		// alternate screen. Keep the final column from wrapping into a new row.
		buf.WriteString("\x1b[?1049h\x1b[?7l\x1b[?2004h\x1b[?2031h\x1b[=31;1u")
		p.screenStarted = true
	}
	_, browser := p.model.(*blockui.Browser)
	_, viewer := p.model.(*blockui.Viewer)
	if mouse := browser || viewer || p.help; mouse != p.mouseEnabled {
		p.mouseEnabled = mouse
		if mouse {
			buf.WriteString("\x1b[?1000h\x1b[?1006h")
		} else {
			buf.WriteString("\x1b[?1000l\x1b[?1006l")
		}
	}
	buf.WriteString("\x1b[?25l\x1b[H\x1b[2J")
	for i, line := range lines {
		if i >= h || i == h-1 && footer != "" {
			break
		}
		if i > 0 {
			buf.WriteString("\r\n")
		}
		_, isLua := p.model.(*luaPanel)
		_, isViewer := p.model.(*blockui.Viewer)
		if i == 0 && !isLua {
			buf.WriteString("\x1b[1;36m")
		} else if strings.HasPrefix(line, "❯ ") {
			buf.WriteString("\x1b[7m")
		}
		if isLua || isViewer {
			buf.WriteString(blockui.FitStyled(line, w))
		} else {
			buf.WriteString(blockui.Fit(line, w))
		}
		buf.WriteString("\x1b[0m")
	}
	if footer != "" {
		buf.WriteString("\x1b[" + strconv.Itoa(h) + ";1H\x1b[2m" + blockui.Fit(footer, w) + "\x1b[0m")
	}
	if p.help {
		p.drawHelp(&buf, w, h)
	} else {
		p.popup = shortcutPopup{}
	}
	p.t.inject(func() []byte { return []byte(buf.String()) })
}

func (p *panel) method(c *conn, name string, raw json.RawMessage) (any, *proto.Error) {
	if m, custom := p.model.(*luaPanel); custom {
		p.mu.Lock()
		if p.closed.Load() {
			p.mu.Unlock()
			return nil, proto.Errorf("block_unavailable", "block has closed")
		}
		p.startLocked()
		if m.def.Lookup(name).AutomaticHelp() {
			defer p.mu.Unlock()
			return o("actions", p.shortcuts()), nil
		}
		return m.invoke(c, name, raw)
	}
	var a blockui.Args
	if err := decode(raw, &a); err != nil {
		return nil, err
	}
	// Missing method arguments trigger prompts on a key press. A
	// structured API call must instead provide the documented fields.
	switch {
	case name == "filter" && a.Text == nil:
		return nil, proto.Errorf("bad_request", "text is required")
	case name == "go_to" && a.Path == "":
		return nil, proto.Errorf("bad_request", "path is required")
	case name == "rename" && a.Name == nil:
		return nil, proto.Errorf("bad_request", "name is required")
	}
	p.mu.Lock()
	if !p.active {
		switch name {
		case "selected", "drag":
			p.mu.Unlock()
			return o(), nil
		case "open":
			p.startLocked()
		default:
			p.mu.Unlock()
			return nil, proto.Errorf("conflict", "the block's user interface is not running")
		}
	}
	if name == "shortcuts" {
		defer p.mu.Unlock()
		return o("actions", p.shortcuts()), nil
	}
	return p.execute(c, name, a)
}

// execute consumes p.mu. Run effects outside the lock, including opening
// other blocks and notifications that may close or move this one.
func (p *panel) execute(c *conn, name string, a blockui.Args) (any, *proto.Error) {
	if p.closed.Load() {
		p.mu.Unlock()
		return nil, proto.Errorf("block_unavailable", "block is closed")
	}
	p.status = ""
	var result any
	var fx blockui.Effect
	var err *proto.Error
	if m, ok := p.model.(*luaPanel); ok && !m.def.Lookup(name).AutomaticHelp() {
		return m.invoke(c, name, nil)
	}
	if name == "shortcuts" {
		p.help = !p.help
		p.helpIndex = 0
		p.clicked = ""
		result = o()
	} else {
		result, fx, err = p.model.Method(name, a)
	}
	if fx.CancelRead {
		p.cancelReadLocked()
	}
	if fx.Folder != nil {
		p.readFolderLocked(fx.Folder.Read)
	}
	if fx.Prompt != "" {
		p.prompt = &fx
		p.cursor = utf8.RuneCountInString(fx.Initial)
	}
	if err != nil {
		p.status = err.Message
	}
	p.remember()
	p.drawLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s, b := p.t.srv, p.t.block
	if name == "go_to" || name == "go_home" || name == "go_parent" || name == "open_entry" || name == "enter_folder" || name == "open" || name == "toggle_hidden" {
		s.requestSave()
	}
	if fx.Copy != "" {
		p.t.onClipboard([]byte("c;" + base64.StdEncoding.EncodeToString([]byte(fx.Copy))))
	}
	if len(fx.Open) > 0 || fx.Close || len(fx.Drag) > 0 {
		s.mu.Lock()
		sid := ""
		for _, sess := range s.sessions {
			if found, _ := findAnyBlock(sess, b.ID); found == b {
				sid = sess.ID
				break
			}
		}
		if c == nil {
			c = b.owner
		}
		s.mu.Unlock()
		if sid == "" {
			return nil, proto.Errorf("not_found", "block has closed")
		}
		if fx.Close {
			return s.mBlockClose(c, rawJSON(o("block_id", b.ID, "session_id", sid)))
		}
		if len(fx.Drag) > 0 {
			return s.dragItems(c, sid, b, fx.Drag)
		}
		_, err = s.mOpenItems(c, rawJSON(o("session_id", sid, "opener", b.ID, "items", fx.Open, "index", fx.Index)))
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (p *panel) key(c *conn, k keyenc.Key) bool {
	if x := p.t.block.external; x != nil {
		if x.key(c, k) {
			return true
		}
		if data := p.t.keyBytes(k); len(data) > 0 {
			_, _ = x.write(c, data)
		}
		return false
	}
	if k.Action == "release" {
		return true
	}
	key := clientcore.BlockEventKey(clientcore.KeyEvent(k))
	var layers *ownerKeys
	if c != nil {
		p.t.srv.mu.Lock()
		layers = c.keyLayers()
		p.t.srv.mu.Unlock()
	}
	return p.strokeWith(c, key, k.Text, k.Action == "repeat", layers)
}

func (p *panel) stroke(c *conn, key, text string, repeat bool) bool {
	return p.strokeWith(c, key, text, repeat, nil)
}

func (p *panel) strokeWith(c *conn, key, text string, repeat bool, layers *ownerKeys) bool {
	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		return false
	}
	p.startLocked()
	eventKey := key
	key, fallback := panelKey(key)
	// An auto-repeat must not confirm or cancel a newly opened prompt.
	// Outside an overlay the method itself decides whether repeats count.
	if repeat && (p.prompt != nil || p.help) && (key == "esc" || key == "enter") {
		p.mu.Unlock()
		return true
	}
	if p.prompt != nil {
		e := p.prompt
		if p.question != nil && p.question.stroke(key, e.Initial) {
			p.drawLocked()
			p.mu.Unlock()
			return true
		}
		chars := []rune(e.Initial)
		switch key {
		case "esc":
			p.prompt = nil
		case "enter":
			p.prompt = nil
			a := blockui.Args{Path: e.Path}
			switch e.Prompt {
			case "rename":
				a.Name = &e.Initial
			case "filter":
				a.Text = &e.Initial
			case "go_to":
				a.Path = e.Initial
			}
			p.execute(c, e.Prompt, a)
			return true
		case "left":
			p.cursor = max(0, p.cursor-1)
		case "right":
			p.cursor = min(len(chars), p.cursor+1)
		case "home", "ctrl+a":
			p.cursor = 0
		case "end", "ctrl+e":
			p.cursor = len(chars)
		case "ctrl+u":
			e.Initial = string(chars[p.cursor:])
			p.cursor = 0
		case "backspace":
			if p.cursor > 0 {
				p.cursor--
				e.Initial = string(slices.Delete(chars, p.cursor, p.cursor+1))
			}
		case "delete":
			if p.cursor < len(chars) {
				e.Initial = string(slices.Delete(chars, p.cursor, p.cursor+1))
			}
		default:
			if text != "" && len(e.Initial)+len(text) <= 65536 {
				e.Initial = string(slices.Insert(chars, p.cursor, []rune(text)...))
				p.cursor += utf8.RuneCountInString(text)
			}
		}
		p.drawLocked()
		p.mu.Unlock()
		return true
	}
	if p.help {
		switch key {
		case "esc", "?", "q":
			p.help = false
		case "up", "k":
			p.helpIndex--
		case "down", "j":
			p.helpIndex++
		case "enter":
			actions := p.shortcuts()
			if p.helpIndex >= 0 && p.helpIndex < len(actions) {
				p.runShortcut(c, actions[p.helpIndex])
				return true
			}
		}
		p.drawLocked()
		p.mu.Unlock()
		return true
	}
	m, custom := p.model.(*luaPanel)
	if custom && m.key(c, eventKey, text, repeat) {
		p.mu.Unlock()
		return true
	}
	keys := p.keys
	if layers != p.lastKeys {
		keys = p.bindings(layers)
	}
	why := ""
	for _, candidate := range []string{key, fallback} {
		if candidate == "" {
			continue
		}
		for _, k := range keys {
			if custom && k.Key == candidate && m.status[k.Action].Disabled {
				why = m.status[k.Action].Reason
				break
			}
			if k.Key != candidate || !p.model.Enabled(k.Action) {
				continue
			}
			repeats := actionRepeats(p.t.block.Creator, k.Action)
			if custom {
				if a := m.def.Lookup(k.Action); a != nil {
					repeats = a.Repeats
				}
			}
			if repeat && !repeats {
				p.mu.Unlock()
				return true
			}
			p.executeBinding(c, k.Action, json.RawMessage(k.args))
			return true
		}
		if why != "" {
			break
		}
	}
	if why != "" {
		p.status = why
		p.drawLocked()
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	return false
}

func actionRepeats(creator, name string) bool {
	for _, m := range creatorMethods(creator) {
		for _, a := range m.Actions {
			if a.Name == name {
				return a.Repeats
			}
		}
	}
	return false
}

func (p *panel) input(data []byte) (int, error) { return p.inputFrom(nil, data) }

func (p *tunnelPanel) Enabled(m string) bool { return m == "shortcuts" }

func (p *tunnelPanel) Method(m string, _ blockui.Args) (any, blockui.Effect, *proto.Error) {
	return nil, blockui.Effect{}, proto.Errorf("method_not_found", "unknown tunnel method %q", m)
}

func (s *Server) filePanel(b *Block, raw json.RawMessage) error {
	var opts struct {
		Dir    string `json:"working_dir"`
		Hidden bool
		Path   string
		Items  []blockui.Item
		Index  int
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return err
		}
	}
	switch b.Flavor {
	case BrowserFlavor:
		f, err := newFSBlock(raw)
		if err != nil {
			return err
		}
		b.Creator, b.fs = FSCreator, f
		s.newPanel(b, &blockui.Browser{Dir: f.dir, Hidden: opts.Hidden})
	case ViewerFlavor:
		if opts.Path != "" {
			opts.Items = []blockui.Item{{Kind: "file", Path: blockui.Expand(opts.Path, blockui.Home())}}
		}
		for _, it := range opts.Items {
			if !filepath.IsAbs(it.Path) {
				return fmt.Errorf("expected an absolute path")
			}
		}
		b.Creator = ViewerCreator
		s.newPanel(b, &blockui.Viewer{Items: opts.Items, Index: opts.Index})
	}
	return nil
}
