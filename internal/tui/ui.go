// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/internal/tui/config"

	"github.com/charmbracelet/colorprofile"

	"github.com/bbotella/NemoTerminal/internal/keymatch"
	"github.com/bbotella/NemoTerminal/internal/tui/draw"
	"github.com/bbotella/NemoTerminal/internal/tui/input"
	"github.com/bbotella/NemoTerminal/internal/tui/layout"
	"github.com/bbotella/NemoTerminal/internal/tui/pane"
	"github.com/bbotella/NemoTerminal/internal/tui/plugin"
	"github.com/bbotella/NemoTerminal/internal/tui/state"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// Options start the UI.
type Options struct {
	// Conn is a connection to the server; the UI owns it from here and
	// closes it when it ends.
	Conn      *clientcore.Conn
	SessionID string
	// In is the outer terminal's input, already in raw mode; Out its
	// output.
	In            io.Reader
	Out           io.Writer
	Width, Height int
	// Resize brings the outer terminal's new size; Stop asks the UI to
	// detach (SIGHUP, SIGTERM).
	Resize <-chan [2]int
	Stop   <-chan struct{}
	// Env is the environment, for the outer terminal's type and colours.
	Env     []string
	Engine  string               // the panes' VT engine; "" is the default
	Profile colorprofile.Profile // Unknown (zero): detected
	Timeout time.Duration        // per request; default 10 s
	// Sidebar shows the session sidebar (when the terminal is wide
	// enough), unless the client configuration turns it off.
	Sidebar bool
	// ConfigPath is the client configuration, client.lua (TUI-CFG-001);
	// "" for none, the defaults.
	ConfigPath string
	// StatePath is the state file (TUI-STATE-002), "" for none; State what it
	// held when the UI opened, which the UI goes on from.
	StatePath string
	State     *state.File

	keymapLoaded chan<- struct{} // tests: told each time a keymap arrives
	initLua      string          // tests: the test server's init.lua
	// tests: input.PasteDelay and input.PasteGiveUp, when set
	pasteDelay, pasteGiveUp time.Duration
	paneProtocol            string // tests: the panes' stream, instead of asking the server
}

// ErrSessionEnded is returned when the session shown is destroyed.
var ErrSessionEnded = errors.New("the session ended")

// Messages to the event loop.
type (
	inputMsg  []byte
	inputDone struct{ err error }
	paneMsg   struct {
		id string
		ch pane.Change
	}
	followMsg clientcore.SessionState
	eventMsg  clientcore.Event
	keymapMsg struct {
		km  Keymap
		m   *keymatch.Matcher
		seq int // the request's; an older one than the last applied is dropped
	}
	paneInput struct {
		id string
		b  []byte
	}
	localMsg struct {
		name string
		args json.RawMessage
	}
	promptMsg struct {
		title, initial string
		done           func(string)
	}
	noticeMsg   string
	actionDone  struct{} // an action that holds the keys returned
	sessionsMsg []sessionItem
	// timerMsg: a timer went off. One whose gen is not the timer's
	// latest was replaced or stopped after it fired, and is ignored.
	timerMsg struct{ kind, gen int }
)

const (
	timerFrame = iota
	timerEsc
	timerPaste
	timerHold
	nTimers
	timerClock
)

type sessionItem struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// UI is the running terminal UI. All its fields belong to the event loop
// but snap, which actions read from their own goroutines.
type UI struct {
	o      Options
	msgs   chan any
	f      *clientcore.Follower
	drawer *draw.Drawer
	router *input.Router
	acts   []Action

	st    clientcore.SessionState
	panes map[string]*pane.Pane
	// others are the panes whose blocks are not terminals: they show what
	// they are instead of a screen (TUI-RENDER-005).
	others    map[string]*otherPane
	lay       layout.Layout
	w, h      int
	sidebar   bool
	sessions  []sessionItem
	activity  map[string]bool // window ID: output while not shown
	bell      map[string]bool
	kitty     bool
	notice    string
	noticeAt  time.Time
	question  *serverQuestion
	prompt    *prompt
	drag      drag
	lastClick struct {
		x, y, n int
		at      time.Time
	}
	sideTargets []sideTarget
	requests    chan func(context.Context, Env) error
	quit        bool
	err         error

	pacer      draw.Pacer
	timers     [nTimers]*time.Timer
	timerGen   [nTimers]int
	pasteStage int // 0: the paste timer passes on what came; 1: it gives up

	finder       *openFinder
	keymap       Keymap
	recent       []string       // actions run from the palette, latest first
	sideFocus    bool           // the keys are in the sidebar
	sideSel      int            // its selected row; -1: the current window
	holding      int            // actions running that the keys wait for (hold)
	cfg          *config.Config // the client configuration
	cfgStamp     fileStamp      // the file as it was last loaded
	cfgSeq       int            // counts reloads, so an overtaken one is dropped
	mouseOn      bool           // the outer terminal sends mouse reports
	scroll       *scrollState   // scroll mode, when on
	clip         string         // what was copied last (ui.paste)
	pendingSel   drag           // a selection drag that ended before the history came
	resumeScroll *state.Scroll  // scroll mode to take back once the keymap is in
	saved        state.File     // the state last handed to the saver
	saves        chan state.File
	exiting      bool // the loop ended: the state saved last says so
	held         []input.Event
	plugins      *plugin.Manager // the client plugins (TUI-PLUG-003)
	protocol     string          // the panes' stream: pane.ProtocolNemo, or ProtocolRex on a Rex server
	pluginSeq    int             // counts plugin loads, so an overtaken one is dropped
	kmSeq        int             // counts keymap requests
	kmApplied    int             // the request whose keymap is in
	tabSig       string          // the tabs the plugins were last given
	seen         struct {        // where the plugins were last told the UI is
		session, window, block string
		w, h                   int
	}

	snapMu sync.Mutex
	snap   struct {
		conn      *clientcore.Conn
		view      *clientcore.View
		focused   string
		sid       string
		templates []clientcore.Template // the client file's
		w, h      int
	}
}

// paneProtocolOf picks the panes' stream: nemo's own, unless the server
// is Rex, which serves only rex.data.terminal.v1 (TUI-RENDER-004). A
// nemo server says nemo_version in server.version. When it cannot be told
// it says why, for the message of panes that then fail to open.
func paneProtocolOf(ctx context.Context, c *clientcore.Conn, timeout time.Duration) (string, error) {
	if c == nil {
		return pane.ProtocolNemo, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var v struct {
		Nemo *string `json:"nemo_version"`
	}
	err := c.Call(ctx, "server.version", nil, &v)
	if err != nil {
		return pane.ProtocolNemo, fmt.Errorf("could not tell nemo from Rex (server.version: %v); panes use nemo's stream", err)
	}
	if v.Nemo == nil {
		return pane.ProtocolRex, nil
	}
	return pane.ProtocolNemo, nil
}

// Run shows the UI until it detaches, the session ends or ctx ends.
func Run(ctx context.Context, o Options) error {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.pasteDelay <= 0 {
		o.pasteDelay = input.PasteDelay
	}
	if o.pasteGiveUp <= o.pasteDelay {
		o.pasteGiveUp = max(input.PasteGiveUp, o.pasteDelay*2)
	}
	u := &UI{o: o, msgs: make(chan any, 1024), acts: Actions(), panes: map[string]*pane.Pane{}, others: map[string]*otherPane{},
		activity: map[string]bool{}, bell: map[string]bool{}, sidebar: o.Sidebar, w: o.Width, h: o.Height}
	u.router = input.New(nil)
	u.plugins = plugin.Load("", nil, uiHost{u})
	u.protocol = o.paneProtocol
	var protoErr error
	if u.protocol == "" {
		u.protocol, protoErr = paneProtocolOf(ctx, o.Conn, o.Timeout)
	}
	u.requests = make(chan func(context.Context, Env) error, 1)
	go u.runRequests()
	defer close(u.requests)
	f, err := clientcore.Follow(ctx, o.Conn, o.SessionID, clientcore.FollowOptions{
		Timeout: o.Timeout,
		OnEvent: func(ev clientcore.Event) { u.post(eventMsg(ev)) },
	})
	if err != nil {
		return err
	}
	u.f = f
	u.st = f.State()
	u.setSnap()
	u.loadConfig()
	u.setSnap()
	u.sidebar = o.Sidebar && u.cfg.Settings.Sidebar
	if u.o.State == nil {
		u.o.State = &state.File{}
	}
	u.saved = *u.o.State
	u.restoreState()
	u.reloadPlugins()
	defer func() { u.plugins.Close() }()
	if u.o.StatePath != "" {
		u.saves = make(chan state.File, 1)
		saved := make(chan struct{})
		go u.runSaves(u.saves, saved)
		defer func() {
			close(u.saves)
			<-saved
		}()
	}
	u.pacer.Interval = time.Duration(u.cfg.Settings.RefreshInterval) * time.Millisecond
	u.drawer = draw.New(o.Out, o.Width, o.Height, draw.Options{Env: o.Env, Profile: o.Profile, Theme: u.theme()})
	if err := u.drawer.Start(); err != nil {
		f.Close()
		return err
	}
	// The kitty keyboard protocol reports cmd and ctrl+shift keys
	// (TUI-KEY-003); the query tells whether it took, and the device
	// attributes query, which every terminal answers, ends the wait.
	io.WriteString(o.Out, input.KittyPush+input.KittyQuery+input.SyncQuery+input.PasteOn+"\x1b[c")
	u.setMouse(u.cfg.Settings.Mouse)
	defer func() {
		u.setMouse(false)
		io.WriteString(o.Out, input.PasteOff+input.KittyPop)
		u.drawer.Stop()
	}()
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go u.watchConfig(watchCtx)
	go u.readInput()
	go u.followUpdates()
	u.afterConnect(u.st)
	if protoErr != nil {
		u.say(protoErr.Error())
	}
	u.reconcile()
	u.frame()
	clock := time.NewTicker(time.Minute)
	defer clock.Stop()
	for !u.quit {
		select {
		case <-ctx.Done():
			u.quit = true
		case <-o.Stop:
			u.quit = true
		case sz := <-o.Resize:
			u.w, u.h = sz[0], sz[1]
			u.drawer.Resize(u.w, u.h)
			u.reconcile()
			u.dirty()
		case <-clock.C:
			u.dirty()
		case m := <-u.msgs:
			u.handle(m)
		}
		u.pluginWhere()
		u.noteState()
	}
	u.exiting = true
	u.endQuestion(u.question)
	u.noteState()
	u.leaveScroll()
	for _, p := range u.panes {
		p.Close()
	}
	f.Close()
	return u.err
}

// post sends m to the loop without ever blocking the sender for long.
func (u *UI) post(m any) {
	select {
	case u.msgs <- m:
	default:
		go func() { u.msgs <- m }()
	}
}

func (u *UI) readInput() {
	buf := make([]byte, 4096)
	for {
		n, err := u.o.In.Read(buf)
		if n > 0 {
			u.post(inputMsg(append([]byte(nil), buf[:n]...)))
		}
		if err != nil {
			u.post(inputDone{err})
			return
		}
	}
}

func (u *UI) followUpdates() {
	for st := range u.f.Updates() {
		u.post(followMsg(st))
	}
}

func (u *UI) handle(m any) {
	switch m := m.(type) {
	case inputMsg:
		u.input(u.router.Feed(m))
		u.armEsc()
	case inputDone:
		// The outer terminal went away: detach.
		u.quit = true
	case timerMsg:
		if m.gen != u.timerGen[m.kind] {
			return
		}
		u.timers[m.kind] = nil
		switch m.kind {
		case timerFrame:
			u.frame()
		case timerEsc:
			u.input(u.router.Flush())
		case timerHold:
			u.release(true)
		case timerPaste:
			if u.pasteStage == 0 {
				// Stalled: pass on what came, keep the paste open.
				u.input(u.router.FlushPaste())
				u.pasteStage = 1
				u.arm(timerPaste, u.o.pasteGiveUp-u.o.pasteDelay)
			} else {
				u.input(u.router.EndPaste())
			}
		}
	case paneMsg:
		u.paneChanged(m)
	case func():
		m() // work handed back to the loop
	case actionDone:
		u.release(false)
	case followMsg:
		old := u.st
		u.st = clientcore.SessionState(m)
		if q := u.question; q != nil && (q.conn != u.st.Conn || u.st.Status != clientcore.Following || u.st.SessionID != "" && u.st.SessionID != u.o.SessionID) {
			u.endQuestion(q)
		}
		if u.st.SessionID != "" && u.st.SessionID != u.o.SessionID {
			u.sessionChanged()
		}
		u.setSnap()
		switch u.st.Status {
		case clientcore.Ended:
			u.quit = true
			if errors.Is(u.st.Err, clientcore.ErrSessionGone) {
				u.err = ErrSessionEnded
			}
			return
		case clientcore.Following:
			if u.st.Epoch != old.Epoch {
				u.afterConnect(u.st)
				for _, p := range u.panes {
					p.Reopen(u.st.Conn)
				}
			}
		}
		u.reconcile()
		u.dirty()
	case eventMsg:
		u.event(clientcore.Event(m))
	case keymapMsg:
		if m.seq < u.kmApplied {
			return // a later request's keymap is already in
		}
		u.kmApplied = m.seq
		u.keymap = m.km
		if old := u.router.Matcher(); old != nil {
			m.m.KeepModes(old) // a reload keeps scroll mode on
		}
		m.m.SetBlockType(u.focusedCreator())
		u.router.SetMatcher(m.m)
		if u.resumeScroll != nil {
			u.resumeScrollMode()
		}
		if u.finder != nil || u.prompt != nil || u.sideFocus {
			u.router.SetMatching(false)
		}
		if u.o.keymapLoaded != nil {
			select {
			case u.o.keymapLoaded <- struct{}{}:
			default:
			}
		}
	case paneInput:
		if p := u.panes[m.id]; p != nil {
			p.Input(m.b)
		}
	case localMsg:
		u.local(m.name, m.args)
	case promptMsg:
		if u.question != nil {
			u.cancelQuestion(u.question)
		}
		u.prompt = u.newPrompt(m.title, m.initial)
		u.prompt.done = m.done
		u.router.SetMatching(false)
		u.dirty()
	case noticeMsg:
		u.say(string(m))
	case pluginsChanged:
		u.syncMatching()
		u.dirty()
	case sessionsMsg:
		u.sessions = m
		u.dirty()
	}
}

// afterConnect declares the UI to a new connection: its actions and keys,
// and that it follows every session, for the sidebar.
func (u *UI) afterConnect(st clientcore.SessionState) {
	c := st.Conn
	if c == nil {
		return
	}
	overrides, acts := u.overrides(), u.acts
	u.kmSeq++
	seq := u.kmSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if km, m, err := FetchKeymap(ctx, c, acts, overrides); err == nil {
			u.post(keymapMsg{km, m, seq})
		} else {
			u.post(noticeMsg("could not read the keymap: " + err.Error()))
		}
		var all struct {
			Sessions []sessionItem `json:"sessions"`
		}
		if err := c.Call(ctx, "session.attach_all", map[string]any{"event_scope": "session"}, &all); err == nil {
			u.post(sessionsMsg(all.Sessions))
		}
	}()
}

func (u *UI) refreshSessions() {
	c := u.st.Conn
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		var out struct {
			Sessions []sessionItem `json:"sessions"`
		}
		if err := c.Call(ctx, "session.list", nil, &out); err == nil {
			u.post(sessionsMsg(out.Sessions))
		}
	}()
}

// event acts on an event the follower passed on.
func (u *UI) event(ev clientcore.Event) {
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			CallID string          `json:"call_id"`
			Action string          `json:"action"`
			Args   json.RawMessage `json:"args"`
			Event  struct {
				Type string `json:"type"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Payload, &e) != nil {
		return
	}
	u.pluginEventOf(ev.Payload)
	switch e.Type {
	case "client_prompt_requested":
		u.requestQuestion(ev.Payload)
	case "client_prompt_ended":
		if q := u.question; q != nil && q.ID == e.Payload.CallID && q.conn == u.st.Conn {
			u.endQuestion(q)
		}
	case "client_perform_requested":
		u.performRequested(e.Payload.CallID, e.Payload.Action, e.Payload.Args)
	case "keymap_changed":
		u.afterConnect(u.st)
	case "session_created", "session_destroyed":
		u.refreshSessions()
	case "session_event":
		if e.Payload.Event.Type == "session_label_changed" {
			u.refreshSessions()
		}
	}
}

// performRequested runs an action another client asked for, and answers
// (CFG-PERFORM-002, -003).
func (u *UI) performRequested(callID, name string, args json.RawMessage) {
	c := u.st.Conn
	a, ok := Find(u.acts, name)
	if ok && a.Local {
		u.local(name, args) // on the loop, in order with the keys
		a.Run = func(context.Context, Env, json.RawMessage) error { return nil }
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		var err error
		if !ok {
			err = fmt.Errorf("unknown action %q", name)
		} else {
			err = a.Run(ctx, u.env(), args)
		}
		reply := map[string]any{"call_id": callID, "result": nil}
		if err != nil {
			delete(reply, "result")
			code := "failed"
			if !ok {
				code = "not_supported"
			}
			reply["error"] = map[string]any{"code": code, "message": err.Error()}
		}
		if c != nil {
			_ = c.Call(ctx, "client.reply", reply, nil)
		}
	}()
}

// input acts on decoded input.
func (u *UI) input(evs []input.Event) {
	for _, e := range evs {
		if u.holding > 0 {
			// An action is about to ask for text: these keys are for it.
			u.held = append(u.held, e)
			continue
		}
		switch {
		case u.prompt != nil:
			u.promptInput(e)
			continue
		case u.finder != nil:
			if !u.questionKey(e) {
				u.finderInput(e)
			}
			continue
		case u.sideFocus && e.Kind != input.Mouse:
			u.sidebarInput(e)
			continue
		}
		if o, ok := u.plugins.Focused(); ok {
			switch e.Kind {
			case input.Key, input.Perform:
				k := e.Key
				u.overlayInput(o, keyEvent{key: &k})
			case input.Mouse:
				m := e.Mouse
				u.overlayInput(o, keyEvent{mouse: &m})
			}
			continue
		}
		switch e.Kind {
		case input.Key:
			if u.scroll != nil {
				break // the mode's keys are bindings; others do nothing
			}
			if p := u.panes[u.focused()]; p != nil {
				p.Input(e.PaneBytes())
			}
		case input.Paste:
			u.leaveScroll()
			if p := u.panes[u.focused()]; p != nil {
				p.Input(input.PasteBytes(e.Text, p.Modes().BracketedPaste))
			}
		case input.Perform:
			if !e.Used() {
				u.perform(e)
			}
		case input.Report:
			u.report(e.Raw)
		case input.Mouse:
			u.mouse(e.Mouse)
		}
		u.checkScroll()
	}
	u.dirty()
}

// report reads the outer terminal's answers to the start-up queries.
func (u *UI) report(raw []byte) {
	if input.KittyReply(raw) {
		u.kitty = true
		return
	}
	if ok, sup := input.SyncReply(raw); ok {
		u.drawer.SetSync(sup)
		return
	}
	if len(raw) > 3 && raw[0] == 0x1b && raw[1] == '[' && raw[2] == '?' && raw[len(raw)-1] == 'c' && !u.kitty {
		// Device attributes came first: no kitty keyboard protocol.
		u.say(u.text("message.no_kitty"))
	}
}

// perform runs a matched binding.
func (u *UI) perform(e input.Event) {
	b := e.Result.Binding
	if a, ok := Find(u.acts, b.Action); ok {
		u.runAction(a, b.Args)
		return
	}
	c, sid, id := u.st.Conn, u.o.SessionID, u.focused()
	if c == nil {
		return
	}
	u.hold()
	go func() {
		defer u.post(actionDone{})
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if in := keymatch.PerformServer(ctx, c, sid, id, e.Key, e.Result); len(in) > 0 {
			u.post(paneInput{id, in})
		}
	}()
}

// runAction runs a ui.* action off the loop, reporting a failure in the
// status bar.
func (u *UI) runAction(a Action, args json.RawMessage) {
	if a.Local {
		u.local(a.Name, args)
		return
	}
	u.hold()
	go func() {
		defer u.post(actionDone{})
		ctx, cancel := context.WithTimeout(context.Background(), u.o.Timeout)
		defer cancel()
		if err := a.Run(ctx, u.env(), args); err != nil {
			u.post(noticeMsg(a.Title + ": " + err.Error()))
		}
	}()
}

// holdMax is the longest keys wait for an action.
const holdMax = time.Second

// hold makes the keys that follow wait until the action started now has
// returned (actionDone), for at most holdMax: a key typed after an action
// acts on what the action made (the new tab, the question it asks), not
// on what was there before.
func (u *UI) hold() {
	u.holding++
	if u.holding == 1 {
		u.arm(timerHold, holdMax)
	}
}

// release lets the keys held go, once no action holds them.
func (u *UI) release(all bool) {
	if all {
		u.holding = 0
	} else if u.holding > 0 {
		u.holding--
	}
	if u.holding > 0 {
		return
	}
	u.disarm(timerHold)
	if len(u.held) > 0 {
		evs := u.held
		u.held = nil
		u.input(evs)
	}
}

// local runs the actions that only the UI's own state is part of.
func (u *UI) local(name string, args json.RawMessage) {
	if u.scrollAction(name, args) {
		u.dirty()
		return
	}
	switch name {
	case "ui.reload_config":
		u.reloadConfig()
		u.dirty()
		return
	case "ui.send_prefix":
		u.sendPrefix()
		return
	}
	switch name {
	case "ui.detach":
		u.quit = true
	case "ui.toggle_sidebar":
		u.sidebar = !u.sidebar
		if !u.sidebar {
			u.leaveSidebar()
		}
		u.reconcile()
	case "ui.focus_sidebar":
		if !u.sidebar {
			u.sidebar = true
			u.reconcile()
		}
		u.prompt, u.finder = nil, nil
		u.sideFocus, u.sideSel = true, -1
		u.router.SetMatching(false)
	case "ui.redraw":
		u.drawer.Redraw()
	case "ui.palette":
		u.palette()
	case "ui.find_session":
		u.findSession()
	case "ui.find_window":
		u.findWindow()
	case "ui.find_pane":
		u.findPane()
	case "ui.switch_session":
		u.switchSessionNamed(args)
	case "ui.new_tab_from", "ui.new_session_from", "ui.apply_template":
		u.templateAction(name, args)
	case "ui.find":
		u.findSource(args)
	default:
		u.say(u.text("message.not_available", "action", name))
	}
	u.dirty()
}

func (u *UI) say(s string) {
	u.notice, u.noticeAt = s, time.Now()
	u.dirty()
}

func (u *UI) focused() string {
	if u.lay.Zoomed != "" {
		return u.lay.Zoomed
	}
	v := u.st.View
	if v == nil {
		return ""
	}
	w, _ := v.Window(v.ActiveWindowID)
	return w.Focused
}

func (u *UI) setSnap() {
	u.snapMu.Lock()
	defer u.snapMu.Unlock()
	u.snap.conn, u.snap.view, u.snap.sid = u.st.Conn, u.st.View, u.o.SessionID
	u.snap.w, u.snap.h = u.w, u.h
	if u.cfg != nil {
		u.snap.templates = u.cfg.Templates
	}
	u.snap.focused = ""
	if v := u.st.View; v != nil {
		w, _ := v.Window(v.ActiveWindowID)
		u.snap.focused = w.Focused
	}
}

func (u *UI) layoutOptions() layout.Options {
	s := &u.cfg.Settings
	return layout.Options{Width: u.w, Height: u.h, Sidebar: u.sidebar, SidebarWidth: s.SidebarWidth,
		SidebarMinWidth: s.SidebarMinWidth, SidebarRight: s.SidebarSide == "right", NoTabBar: !s.TabBar,
		NoStatusBar: !s.StatusBar, MinWidth: s.MinWidth, MinHeight: s.MinHeight}
}

// reconcile lays the session out again and keeps one pane per block of
// the session, each sized to its place in its own window.
func (u *UI) reconcile() {
	v := u.st.View
	u.lay = layout.Compute(v, u.layoutOptions())
	if u.router != nil && u.router.Matcher() != nil {
		u.router.Matcher().SetBlockType(u.focusedCreator())
	}
	if v == nil {
		return
	}
	seen := map[string]bool{}
	for _, w := range v.Windows {
		var lay layout.Layout
		if w.WindowID == v.ActiveWindowID {
			lay = u.lay
		} else {
			other := *v
			other.ActiveWindowID = w.WindowID
			lay = layout.Compute(&other, u.layoutOptions())
		}
		for _, l := range w.Layers {
			for _, id := range l.Layout.Leaves(nil) {
				seen[id] = true
				if b := viewBlock(l, id); b != nil && !b.TerminalUI() {
					if p := u.panes[id]; p != nil {
						p.Close()
						delete(u.panes, id)
					}
					label := b.Label
					if label == "" {
						label = shortID(id)
					}
					u.others[id] = &otherPane{text: u.text("message.not_terminal", "label", label, "flavor", b.Flavor)}
					continue
				}
				delete(u.others, id)
				r, shown := lay.Pane(id)
				p := u.panes[id]
				if p == nil && u.st.Conn != nil {
					// A block with no place on screen (squeezed out of a
					// split, the terminal too small) keeps its size.
					cols, rows, unsized := 80, 24, true
					if shown && !r.Rect.Empty() {
						cols, rows, unsized = r.Rect.W, r.Rect.H, false
					}
					id := id
					p = pane.New(u.st.Conn, pane.Options{SessionID: u.o.SessionID, BlockID: id, Cols: cols, Rows: rows, Unsized: unsized,
						Engine: u.o.Engine, Timeout: u.o.Timeout, Protocol: u.protocol,
						Notify: func(ch pane.Change) { u.post(paneMsg{id, ch}) }})
					u.panes[id] = p
				} else if p != nil && shown && !r.Rect.Empty() {
					p.Resize(r.Rect.W, r.Rect.H)
				}
			}
		}
	}
	for id, p := range u.panes {
		if !seen[id] {
			p.Close()
			delete(u.panes, id)
		}
	}
	for id := range u.others {
		if !seen[id] {
			delete(u.others, id)
		}
	}
	for id := range u.activity {
		if _, ok := v.Window(id); !ok {
			delete(u.activity, id)
		}
	}
	delete(u.activity, v.ActiveWindowID)
	delete(u.bell, v.ActiveWindowID)
	u.checkScroll()
}

// windowOf returns the window holding block id.
func (u *UI) windowOf(id string) string {
	if v := u.st.View; v != nil {
		for _, w := range v.Windows {
			for _, l := range w.Layers {
				if l.Layout.Has(id) {
					return w.WindowID
				}
			}
		}
	}
	return ""
}

func (u *UI) paneChanged(m paneMsg) {
	if r := u.resumeScroll; r != nil && r.Pane == m.id && m.ch == pane.StateChanged {
		u.resumeScrollMode()
	}
	w := u.windowOf(m.id)
	shown := u.st.View != nil && w == u.st.View.ActiveWindowID
	switch m.ch {
	case pane.Screen:
		if !shown && w != "" {
			u.activity[w] = true
		}
		if s := u.scroll; s != nil && s.pane == m.id && s.eng != nil && !s.newOutput {
			s.newOutput, s.dirty = true, true
		}
	case pane.Bell:
		if !shown && w != "" {
			u.bell[w] = true
		}
	}
	u.dirty()
}

// dirty asks for a frame, drawn at once or when the pacer allows.
func (u *UI) dirty() {
	if u.drawer == nil {
		return // not started yet; the first frame comes once it is
	}
	if u.timers[timerFrame] != nil {
		return
	}
	ok, wait := u.pacer.Request(time.Now())
	if ok {
		u.frame()
		return
	}
	u.arm(timerFrame, wait)
}

// armEsc starts the timers that end what the input left open: a lone
// ESC, and a paste whose end marker may never come (restarted by each
// read while it lasts).
func (u *UI) armEsc() {
	if u.router.Pending() && !u.router.Pasting() {
		if u.timers[timerEsc] == nil {
			u.arm(timerEsc, input.EscDelay)
		}
	} else {
		u.disarm(timerEsc)
	}
	if u.router.Pasting() {
		u.pasteStage = 0
		u.arm(timerPaste, u.o.pasteDelay)
	} else {
		u.disarm(timerPaste)
	}
}

// arm starts timer kind anew, to go off after d.
func (u *UI) arm(kind int, d time.Duration) {
	u.disarm(kind)
	g := u.timerGen[kind]
	u.timers[kind] = time.AfterFunc(d, func() { u.post(timerMsg{kind, g}) })
}

// disarm stops timer kind; if it already went off, its message is ignored.
func (u *UI) disarm(kind int) {
	if u.timers[kind] != nil {
		u.timers[kind].Stop()
		u.timers[kind] = nil
	}
	u.timerGen[kind]++
}

// frame draws the scene now.
func (u *UI) frame() {
	u.pacer.Drew(time.Now())
	s := u.scene()
	if err := u.drawer.Frame(s); err != nil {
		u.quit, u.err = true, err
	}
}

// scene gathers what one frame shows.
func (u *UI) scene() *draw.Scene {
	s := &draw.Scene{Layout: u.lay, Panes: map[string]draw.Source{}, Focused: u.focused(), LayerLabels: map[string]string{}}
	for id, p := range u.panes {
		s.Panes[id] = p
	}
	for id, p := range u.others {
		s.Panes[id] = p
	}
	if sc := u.scroll; sc != nil && sc.eng != nil {
		s.Panes[sc.pane] = sc
	}
	v := u.st.View
	if v == nil {
		s.Message = u.text("message.connecting")
		return s
	}
	for i, w := range v.Windows {
		label := w.Label
		if label == "" {
			label = fmt.Sprint(i + 1)
		}
		label = u.text("tab", "label", label, "index", fmt.Sprint(i+1)) + u.plugins.Decoration(w.WindowID)
		s.Tabs = append(s.Tabs, draw.Tab{Label: label, Active: w.WindowID == v.ActiveWindowID,
			Activity: u.activity[w.WindowID], Bell: u.bell[w.WindowID], Zoomed: w.ZoomedBlockID != ""})
		if w.WindowID == v.ActiveWindowID {
			for _, l := range w.Layers {
				if l.Kind == "floating" {
					s.LayerLabels[l.LayerID] = u.text("layer", "label", u.blockLabel(l, l.Layout.FirstLeaf()))
				}
			}
		}
	}
	if u.lay.TooSmall {
		s.Message = u.text("message.too_small")
	} else if len(u.lay.Panes) == 0 {
		s.Message = u.text("message.no_pane")
	}
	// Status bar: the session and the focused pane on the left; a notice,
	// the connection and the time on the right.
	label := v.Label
	if label == "" {
		label = shortID(v.SessionID)
	}
	s.StatusLeft = []draw.Segment{{Text: u.text("status.session", "session", label), Style: u.cfg.Theme["status_session"]}}
	if id := u.focused(); id != "" {
		t := ""
		if p := u.panes[id]; p != nil {
			t = p.Title()
		}
		if t == "" {
			t = u.blockLabelByID(id)
		}
		if p := u.panes[id]; p != nil {
			if st, code, _ := p.State(); st == pane.Exited {
				t = u.text("status.exited", "title", t, "code", fmt.Sprint(code))
			}
		}
		s.StatusLeft = append(s.StatusLeft, draw.Segment{Text: u.text("status.pane", "title", t)})
	}
	pl, pr := u.plugins.Segments()
	for _, seg := range pl {
		s.StatusLeft = append(s.StatusLeft, draw.Segment{Text: seg.Text, Style: seg.Style})
	}
	var right string
	switch {
	case u.st.Status == clientcore.Reconnecting:
		right = u.text("status.reconnecting")
	case u.notice != "" && time.Since(u.noticeAt) < 10*time.Second:
		right = u.text("status.notice", "notice", u.notice)
	}
	s.StatusRight = []draw.Segment{{Text: right}}
	for _, seg := range pr {
		s.StatusRight = append(s.StatusRight, draw.Segment{Text: seg.Text, Style: seg.Style}, draw.Segment{Text: " "})
	}
	s.StatusRight = append(s.StatusRight, draw.Segment{Text: u.text("status.time")})
	s.Sidebar = u.sidebarItems()
	s.SidebarFocus = u.sideFocus
	s.Overlays = append(s.Overlays, u.pluginOverlays()...)
	if u.finder != nil {
		s.Overlays = append(s.Overlays, u.finder.f)
	}
	if u.prompt != nil {
		s.Overlays = append(s.Overlays, u.prompt)
	}
	return s
}

func (u *UI) sidebarItems() []draw.SidebarItem {
	v := u.st.View
	items := []draw.SidebarItem{}
	list := append([]sessionItem(nil), u.sessions...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Label < list[j].Label })
	if len(list) == 0 && v != nil {
		list = []sessionItem{{SessionID: v.SessionID, Label: v.Label}}
	}
	u.sideTargets = u.sideTargets[:0]
	for _, s := range list {
		label := s.Label
		if label == "" {
			label = shortID(s.SessionID)
		}
		cur := v != nil && s.SessionID == v.SessionID
		items = append(items, draw.SidebarItem{Text: u.text("sidebar.session", "label", label), Current: cur})
		u.sideTargets = append(u.sideTargets, sideTarget{session: s.SessionID})
		if !cur {
			continue
		}
		for i, w := range v.Windows {
			wl := w.Label
			if wl == "" {
				wl = fmt.Sprint(i + 1)
			}
			mark := ""
			if u.bell[w.WindowID] {
				mark = "!"
			} else if u.activity[w.WindowID] {
				mark = "•"
			}
			items = append(items, draw.SidebarItem{Text: u.text("sidebar.window", "label", wl, "index", fmt.Sprint(i+1)), Indent: 1, Current: w.WindowID == v.ActiveWindowID, Mark: mark})
			u.sideTargets = append(u.sideTargets, sideTarget{session: v.SessionID, window: w.WindowID})
		}
	}
	if u.sideFocus {
		if r := u.sideRow(); r < len(items) {
			items[r].Selected = true
		}
	}
	return items
}

func (u *UI) blockLabel(l clientcore.ViewLayer, id string) string {
	for _, b := range l.Blocks {
		if b.BlockID == id {
			return b.Label
		}
	}
	return ""
}

func (u *UI) blockLabelByID(id string) string {
	for _, b := range u.st.Blocks {
		if b.BlockID == id {
			return b.Label
		}
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

// env is the Env actions see.
func (u *UI) env() Env { return uiEnv{u} }

type uiEnv struct{ u *UI }

// Call makes a request. When the reply names the session revision the
// request made, Call returns once the UI's view has caught up with it
// (or after a second), so that the next action sees what this one did.
func (e uiEnv) Call(ctx context.Context, method string, payload, out any) error {
	e.u.snapMu.Lock()
	c, sid := e.u.snap.conn, e.u.snap.sid
	e.u.snapMu.Unlock()
	if c == nil {
		return errors.New("not connected: reconnecting")
	}
	raw, err := c.CallRaw(ctx, method, payload)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return err
		}
	}
	var r struct {
		Revision int64 `json:"revision"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Revision == 0 {
		return nil
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		e.u.snapMu.Lock()
		v, now := e.u.snap.view, e.u.snap.sid
		e.u.snapMu.Unlock()
		if now != sid || (v != nil && v.Revision >= r.Revision) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func (e uiEnv) SessionID() string {
	e.u.snapMu.Lock()
	defer e.u.snapMu.Unlock()
	return e.u.snap.sid
}

func (e uiEnv) View() *clientcore.View {
	e.u.snapMu.Lock()
	defer e.u.snapMu.Unlock()
	return e.u.snap.view
}

func (e uiEnv) Focused() string {
	e.u.snapMu.Lock()
	defer e.u.snapMu.Unlock()
	return e.u.snap.focused
}

func (e uiEnv) Prompt(title, initial string, done func(string)) {
	e.u.post(promptMsg{title, initial, done})
}

func (e uiEnv) Text(name string, vals ...string) string { return e.u.text(name, vals...) }

func (e uiEnv) Templates() []clientcore.Template {
	e.u.snapMu.Lock()
	defer e.u.snapMu.Unlock()
	return e.u.snap.templates
}

func (e uiEnv) Local(name string, args json.RawMessage) error {
	e.u.post(localMsg{name, args})
	return nil
}
