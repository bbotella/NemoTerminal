// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	lua "github.com/yuin/gopher-lua"
)

// maxTimers is how many timers one script may have alive (LUA-TIMER-001).
const maxTimers = 1024

// ScriptOptions configure a script run (LUA-SCRIPT-001).
type ScriptOptions struct {
	Caller Caller
	// Events are the connection's events.
	Events <-chan clientcore.Event
	// SessionID, BlockID and ClientID are the script's own context.
	SessionID, BlockID, ClientID string
	// SessionLabel names the session in the status line.
	SessionLabel string
	// Args becomes rex.args (a JSON object).
	Args map[string]any
	// All listens to every session (--all).
	All bool
	// For stops listening after this long (--for); 0 is no limit.
	For time.Duration
	// FailFast ends the script at the first failing handler or timer.
	FailFast bool
	// Stdout receives print output; Stderr status lines and handler errors.
	Stdout, Stderr io.Writer
	// Dir is where require looks for modules ("" for none).
	Dir string
}

// ScriptResult is the outcome of a script.
type ScriptResult struct {
	Value    any
	HasValue bool
	// Code is the exit status: rex.stop's argument, 1 after an uncaught
	// error (then Err is set), 130 when interrupted.
	Code int
	Err  error
}

type handler struct {
	name string
	fn   *lua.LFunction
}

type timer struct {
	fn       *lua.LFunction
	interval time.Duration
	due      time.Time
	repeat   bool
	active   bool
}

// Script is a running "nemo do" script (spec/features/015-lua-scripts).
type Script struct {
	opts   ScriptOptions
	L      *lua.LState
	rt     *runtime
	caller Caller

	ctx    context.Context
	cancel context.CancelFunc

	started  bool // the top level has finished
	stopCode *int
	fatal    string // an uncatchable error, such as too many timers

	handlers []handler
	timers   []*timer
	pending  []json.RawMessage // events waiting for handlers
	attached bool

	evCtx *ActionContext // the ctx of the running handler

	mu     sync.Mutex
	posted []func()
	wake   chan struct{}
	frames [][]*proc
}

// NewScript prepares a script environment.
func NewScript(opts ScriptOptions) *Script {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	s := &Script{opts: opts, caller: opts.Caller, wake: make(chan struct{}, 1)}
	s.L = newState(opts.Dir, opts.Stdout, false)
	s.rt = &runtime{L: s.L, kind: kindScript, dir: opts.Dir, stdout: opts.Stdout, script: s,
		cfg: &Config{opts: LoadOptions{Stdout: opts.Stdout}}}
	s.rt.install()
	return s
}

// Close releases the Lua state and stops programs the script started.
func (s *Script) Close() {
	for len(s.frames) > 0 {
		s.endFrame()
	}
	s.rt.releaseResources()
	s.L.Close()
}

// Run runs chunk as the script's top level, then handles events and
// timers until nothing is left to wait for (LUA-SCRIPT-001, LUA-EVT-001).
func (s *Script) Run(ctx context.Context, chunk, src string) ScriptResult {
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.cancel()
	s.L.SetContext(s.ctx)
	fn, err := s.L.Load(strings.NewReader(src), chunk)
	if err != nil {
		return ScriptResult{Code: 1, Err: errors.New(luaErrorMessage(err))}
	}
	s.beginFrame()
	s.L.Push(fn)
	err = s.L.PCall(0, 1, nil)
	s.endFrame()
	if res, done := s.finished(ctx, err); done {
		return res
	}
	ret := s.L.Get(-1)
	s.L.Pop(1)
	s.started = true
	var res ScriptResult
	if ret != lua.LNil {
		v, err := ToGo(ret)
		if err != nil {
			return ScriptResult{Code: 1, Err: fmt.Errorf("the script's result cannot be printed: %v", err)}
		}
		res.Value, res.HasValue = v, true
	}
	if r, done := s.loop(ctx); done {
		if r.Err == nil && r.Code == 0 {
			r.Value, r.HasValue = res.Value, res.HasValue
		}
		return r
	}
	return res
}

// RunAction runs an action the script defined (nemo do FILE --action).
func (s *Script) RunAction(ctx context.Context, name string, args any) ScriptResult {
	a := s.rt.cfg.Action(name)
	if a == nil {
		return ScriptResult{Code: 1, Err: fmt.Errorf("the script defines no action %q", name)}
	}
	// Run's context ended with Run; the action gets its own.
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.cancel()
	s.L.SetContext(s.ctx)
	s.rt.actx = ActionContext{SessionID: s.opts.SessionID, BlockID: s.opts.BlockID, ClientID: s.opts.ClientID, Origin: "api"}
	s.beginFrame()
	v, err := s.rt.callAction(s.L, a, args)
	s.endFrame()
	if res, done := s.finished(ctx, err); done {
		return res
	}
	var res ScriptResult
	if v != lua.LNil && v != lua.LTrue {
		g, err := ToGo(v)
		if err != nil {
			return ScriptResult{Code: 1, Err: err}
		}
		res.Value, res.HasValue = g, true
	}
	return res
}

// finished turns a Lua error or a stop into a final result.
func (s *Script) finished(ctx context.Context, err error) (ScriptResult, bool) {
	switch {
	case s.stopCode != nil:
		return ScriptResult{Code: *s.stopCode}, true
	case s.fatal != "":
		return ScriptResult{Code: 1, Err: errors.New(s.fatal)}, true
	case ctx.Err() != nil:
		return ScriptResult{Code: 130}, true
	case err != nil:
		var ae *ActionError
		if errors.As(err, &ae) {
			return ScriptResult{Code: 1, Err: errors.New(ae.Msg)}, true
		}
		return ScriptResult{Code: 1, Err: errors.New(luaErrorMessage(err))}, true
	}
	return ScriptResult{}, false
}

// installScript adds the script-only members of rex.
func (s *Script) installScript(rex *lua.LTable) {
	L := s.L
	fn := func(name string, f lua.LGFunction) { rex.RawSetString(name, L.NewFunction(f)) }
	args := ToLua(L, s.opts.Args)
	if _, ok := args.(*lua.LTable); !ok {
		args = L.NewTable()
	}
	rex.RawSetString("args", args)
	if s.opts.SessionID != "" {
		rex.RawSetString("session_id", lua.LString(s.opts.SessionID))
	}
	if s.opts.BlockID != "" {
		rex.RawSetString("block_id", lua.LString(s.opts.BlockID))
	}
	if s.opts.ClientID != "" {
		rex.RawSetString("client_id", lua.LString(s.opts.ClientID))
	}
	fn("sleep", s.sleep)
	fn("wait", s.waitFn)
	fn("stop", s.stop)
	fn("after", func(L *lua.LState) int { return s.newTimer(L, false) })
	fn("every", func(L *lua.LState) int { return s.newTimer(L, true) })
}

func (s *Script) currentSession() string {
	if s.evCtx != nil && s.evCtx.SessionID != "" {
		return s.evCtx.SessionID
	}
	return s.opts.SessionID
}

func (s *Script) currentBlock() string {
	if s.evCtx != nil && s.evCtx.BlockID != "" {
		return s.evCtx.BlockID
	}
	return s.opts.BlockID
}

func (s *Script) logf(level, msg string) {
	if level == "info" {
		fmt.Fprintln(s.opts.Stderr, msg)
		return
	}
	fmt.Fprintf(s.opts.Stderr, "%s: %s\n", level, msg)
}

// stopWith ends the script with code; the Lua VM unwinds at its next
// instruction, which pcall cannot catch.
func (s *Script) stopWith(code int) {
	if s.stopCode == nil {
		s.stopCode = &code
	}
	s.cancel()
}

func (s *Script) stop(L *lua.LState) int {
	s.stopWith(L.OptInt(1, 0))
	L.RaiseError("rex.stop")
	return 0
}

// ---- process lifetimes ----------------------------------------------------

func (s *Script) beginFrame() { s.frames = append(s.frames, nil) }

// endFrame stops the programs the finished part of the script started,
// except detached ones (LUA-EXEC-002).
func (s *Script) endFrame() {
	if len(s.frames) == 0 {
		return
	}
	f := s.frames[len(s.frames)-1]
	s.frames = s.frames[:len(s.frames)-1]
	for _, p := range f {
		if p.running() {
			p.kill(syscall.SIGTERM)
		}
	}
}

func (s *Script) track(p *proc) {
	if len(s.frames) == 0 {
		s.beginFrame()
	}
	s.frames[len(s.frames)-1] = append(s.frames[len(s.frames)-1], p)
}

// post queues fn to run on the Lua goroutine.
func (s *Script) post(fn func()) {
	s.mu.Lock()
	s.posted = append(s.posted, fn)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Script) runCallbacks() {
	for {
		s.mu.Lock()
		fns := s.posted
		s.posted = nil
		s.mu.Unlock()
		if len(fns) == 0 {
			return
		}
		for _, f := range fns {
			f()
		}
	}
}

func (s *Script) reportHandlerError(err error) {
	if s.stopCode != nil || s.fatal != "" {
		return
	}
	fmt.Fprintln(s.opts.Stderr, "Error: "+luaErrorMessage(err))
	if s.opts.FailFast {
		s.stopWith(1)
	}
}

// ---- events ---------------------------------------------------------------

// ensureAttached subscribes to the events the script listens to, as the
// reference does: session.attach_all with scope "all", then session.attach
// to every session (or, with a session and without --all, to that one
// again). Which events handlers hear is decided by inScope (LUA-EVT-003).
func (s *Script) ensureAttached() {
	if s.attached || s.caller == nil {
		return
	}
	s.attached = true
	ctx := s.ctx
	scoped := s.opts.SessionID != "" && !s.opts.All
	raw, err := s.caller.Call(ctx, "session.attach_all", map[string]any{"event_scope": "all"})
	if scoped {
		_, _ = s.caller.Call(ctx, "session.attach", map[string]any{"session_id": s.opts.SessionID})
		return
	}
	if err != nil {
		// Servers without session.attach_all: attach to each listed session.
		if raw, err = s.caller.Call(ctx, "session.list", nil); err != nil {
			return
		}
	}
	var out struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	_ = json.Unmarshal(raw, &out)
	for _, sess := range out.Sessions {
		s.attachNew(sess.SessionID)
	}
}

// attachNew attaches to a session the script hears about, when it listens
// to every session (LUA-EVT-003).
func (s *Script) attachNew(sessionID string) {
	if s.caller == nil || sessionID == "" || s.opts.SessionID != "" && !s.opts.All {
		return
	}
	_, _ = s.caller.Call(s.ctx, "session.attach", map[string]any{"session_id": sessionID})
}

// scriptEvent is an event as handlers see it.
type scriptEvent struct {
	names     []string // the names it answers to
	sessionID string
	ev        map[string]any
	ctx       ActionContext
	server    bool
	typ       string
}

// decodeEvent turns an event frame payload into its Lua form
// (LUA-EVT-002).
func decodeEvent(raw json.RawMessage) (scriptEvent, bool) {
	var frame struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(raw, &frame) != nil || frame.Type == "" {
		return scriptEvent{}, false
	}
	obj := func(b json.RawMessage) map[string]any {
		m := map[string]any{}
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.UseNumber()
		_ = dec.Decode(&m)
		return m
	}
	if frame.Type != "session_event" {
		p := obj(frame.Payload)
		ev := map[string]any{}
		for k, v := range p {
			ev[k] = v
		}
		ev["payload"], ev["source"], ev["type"] = p, "server", frame.Type
		sid, _ := p["session_id"].(string)
		return scriptEvent{names: []string{frame.Type}, ev: ev, server: true, typ: frame.Type, sessionID: sid}, true
	}
	var se struct {
		SessionID string `json:"session_id"`
		Event     struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	if json.Unmarshal(frame.Payload, &se) != nil {
		return scriptEvent{}, false
	}
	p := obj(se.Event.Payload)
	e := scriptEvent{names: []string{se.Event.Type}, sessionID: se.SessionID, typ: se.Event.Type,
		ctx: ActionContext{SessionID: se.SessionID}}
	ev := map[string]any{}
	if se.Event.Type == "block_event" {
		inner, _ := p["payload"].(map[string]any)
		for k, v := range inner {
			ev[k] = v
		}
		creator, _ := p["creator_name"].(string)
		name, _ := p["name"].(string)
		e.names = append(e.names, creator+"."+name)
		if creator == "com.superlogical.terminal" {
			e.names = append(e.names, "terminal."+name)
		}
		for _, k := range []string{"block_id", "creator_name", "name"} {
			if v, ok := p[k]; ok {
				ev[k] = v
			}
		}
		if inner == nil {
			inner = map[string]any{}
		}
		ev["payload"] = inner
		e.ctx.BlockID, _ = p["block_id"].(string)
	} else {
		for k, v := range p {
			ev[k] = v
		}
		ev["payload"] = p
	}
	ev["session_id"], ev["source"], ev["type"] = se.SessionID, "session", se.Event.Type
	e.ev = ev
	return e, true
}

func (e scriptEvent) matches(name string) bool {
	for _, n := range e.names {
		if n == name {
			return true
		}
	}
	return false
}

// inScope reports whether the script hears this event.
func (s *Script) inScope(e scriptEvent) bool {
	if s.opts.All || s.opts.SessionID == "" {
		return true
	}
	if e.server {
		return false
	}
	return e.sessionID == s.opts.SessionID
}

func (s *Script) on(L *lua.LState) int {
	if s.started || s.evCtx != nil {
		L.RaiseError("rex.on: handlers can only be added while the script's top level runs")
	}
	name := L.CheckString(1)
	fn := L.CheckFunction(2)
	s.handlers = append(s.handlers, handler{name: name, fn: fn})
	s.ensureAttached()
	return 0
}

// queueEvent keeps an event for the handlers, if any listens to it.
func (s *Script) queueEvent(raw json.RawMessage) {
	if len(s.handlers) > 0 {
		s.pending = append(s.pending, raw)
	}
}

// dispatch calls the handlers of one event, one at a time.
func (s *Script) dispatch(raw json.RawMessage) {
	e, ok := decodeEvent(raw)
	if !ok || !s.inScope(e) {
		return
	}
	for _, h := range s.handlers {
		if !e.matches(h.name) || s.stopCode != nil {
			continue
		}
		ctx := e.ctx
		s.evCtx = &ctx
		s.beginFrame()
		s.L.Push(h.fn)
		s.L.Push(ctx.table(s.L))
		s.L.Push(ToLua(s.L, e.ev))
		err := s.L.PCall(2, 0, nil)
		s.endFrame()
		s.evCtx = nil
		if err != nil {
			s.reportHandlerError(err)
		}
	}
}

func (s *Script) waitFn(L *lua.LState) int {
	name := L.CheckString(1)
	var filterT *lua.LTable
	var filterF *lua.LFunction
	switch f := L.Get(2).(type) {
	case *lua.LTable:
		filterT = f
	case *lua.LFunction:
		filterF = f
	}
	var deadline <-chan time.Time
	if n, ok := L.Get(3).(lua.LNumber); ok {
		tm := time.NewTimer(time.Duration(float64(n) * float64(time.Second)))
		defer tm.Stop()
		deadline = tm.C
	}
	s.ensureAttached()
	for {
		select {
		case fr, ok := <-s.opts.Events:
			if !ok {
				L.RaiseError("rex.wait: the connection to the server closed")
			}
			e, ok := decodeEvent(fr.Payload)
			if !ok {
				continue
			}
			if s.inScope(e) && e.matches(name) {
				evT := ToLua(L, e.ev).(*lua.LTable)
				ctxT := e.ctx.table(L)
				if s.filterMatches(L, filterT, filterF, evT, ctxT) {
					L.Push(evT)
					L.Push(ctxT)
					return 2
				}
			}
			s.queueEvent(fr.Payload)
		case <-s.wake:
			s.runCallbacks()
		case <-deadline:
			L.Push(lua.LNil)
			L.Push(lua.LString("timeout"))
			return 2
		case <-s.ctx.Done():
			L.RaiseError("rex.wait: %v", s.ctx.Err())
		}
	}
}

func (s *Script) filterMatches(L *lua.LState, t *lua.LTable, f *lua.LFunction, ev, ctx *lua.LTable) bool {
	if f != nil {
		L.Push(f)
		L.Push(ev)
		L.Push(ctx)
		L.Call(2, 1)
		ok := lua.LVAsBool(L.Get(-1))
		L.Pop(1)
		return ok
	}
	if t == nil {
		return true
	}
	match := true
	t.ForEach(func(k, v lua.LValue) {
		got := ev.RawGet(k)
		if h := handleOf(v); h != nil {
			v = lua.LString(h.id) // a handle matches its block's ID (LUA-BLOCK-003)
		}
		if got.Type() != v.Type() || got.String() != v.String() {
			match = false
		}
	})
	return match
}

func (s *Script) sleep(L *lua.LState) int {
	d := time.Duration(float64(L.CheckNumber(1)) * float64(time.Second))
	tm := time.NewTimer(d)
	defer tm.Stop()
	for {
		select {
		case <-tm.C:
			return 0
		case fr, ok := <-s.opts.Events:
			if ok {
				s.queueEvent(fr.Payload)
			}
		case <-s.wake:
			s.runCallbacks()
		case <-s.ctx.Done():
			L.RaiseError("rex.sleep: %v", s.ctx.Err())
		}
	}
}

// ---- timers -------------------------------------------------------------------

func (s *Script) liveTimers() int {
	n := 0
	for _, t := range s.timers {
		if t.active {
			n++
		}
	}
	return n
}

func (s *Script) newTimer(L *lua.LState, repeat bool) int {
	secs := float64(L.CheckNumber(1))
	fn := L.CheckFunction(2)
	if repeat && secs <= 0 {
		L.ArgError(1, "the interval must be more than 0 seconds")
	}
	if s.liveTimers() >= maxTimers {
		s.fatal = fmt.Sprintf("the script has more than %d timers", maxTimers)
		s.cancel()
		L.RaiseError("%s", s.fatal)
	}
	d := time.Duration(secs * float64(time.Second))
	t := &timer{fn: fn, interval: d, due: time.Now().Add(d), repeat: repeat, active: true}
	s.timers = append(s.timers, t)
	ud := L.NewUserData()
	ud.Value = t
	mt := L.NewTable()
	methods := L.NewTable()
	methods.RawSetString("cancel", L.NewFunction(func(L *lua.LState) int {
		t.active = false
		return 0
	}))
	methods.RawSetString("active", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LBool(t.active))
		return 1
	}))
	mt.RawSetString("__index", methods)
	L.SetMetatable(ud, mt)
	L.Push(ud)
	return 1
}

// nextTimer returns the earliest active timer.
func (s *Script) nextTimer() *timer {
	var next *timer
	live := s.timers[:0]
	for _, t := range s.timers {
		if !t.active {
			continue
		}
		live = append(live, t)
		if next == nil || t.due.Before(next.due) {
			next = t
		}
	}
	s.timers = live
	return next
}

// fire runs a due timer. Missed ticks of rex.every are coalesced.
func (s *Script) fire(t *timer) {
	if t.repeat {
		now := time.Now()
		for !t.due.After(now) {
			t.due = t.due.Add(t.interval)
		}
	} else {
		t.active = false
	}
	ctx := ActionContext{SessionID: s.opts.SessionID, BlockID: s.opts.BlockID, Origin: "timer"}
	s.beginFrame()
	s.L.Push(t.fn)
	s.L.Push(ctx.table(s.L))
	err := s.L.PCall(1, 0, nil)
	s.endFrame()
	if err != nil {
		s.reportHandlerError(err)
	}
}

// ---- the event loop -----------------------------------------------------------

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// loop runs handlers and timers until the script has nothing left to do.
func (s *Script) loop(ctx context.Context) (ScriptResult, bool) {
	if len(s.handlers) == 0 && s.nextTimer() == nil {
		return ScriptResult{}, false
	}
	if len(s.handlers) > 0 {
		scope := "every session"
		if s.opts.SessionID != "" && !s.opts.All {
			label := s.opts.SessionLabel
			if label == "" {
				label = s.opts.SessionID
			}
			scope = "session " + label
		}
		fmt.Fprintf(s.opts.Stderr, "listening: %s, %s; Ctrl-C to stop\n", plural(len(s.handlers), "handler"), scope)
	} else {
		fmt.Fprintf(s.opts.Stderr, "running: %s; Ctrl-C to stop\n", plural(s.liveTimers(), "timer"))
	}
	var forC <-chan time.Time
	if s.opts.For > 0 {
		tm := time.NewTimer(s.opts.For)
		defer tm.Stop()
		forC = tm.C
	}
	for {
		if res, done := s.finished(ctx, nil); done {
			return res, true
		}
		for len(s.pending) > 0 && s.stopCode == nil {
			raw := s.pending[0]
			s.pending = s.pending[1:]
			s.dispatch(raw)
		}
		if res, done := s.finished(ctx, nil); done {
			return res, true
		}
		next := s.nextTimer()
		if len(s.handlers) == 0 && next == nil {
			return ScriptResult{}, true
		}
		var timerC <-chan time.Time
		var tm *time.Timer
		if next != nil {
			tm = time.NewTimer(time.Until(next.due))
			timerC = tm.C
		}
		var events <-chan clientcore.Event
		if len(s.handlers) > 0 {
			events = s.opts.Events
		}
		select {
		case fr, ok := <-events:
			if !ok {
				return ScriptResult{Code: 1, Err: errors.New("the connection to the server closed")}, true
			}
			if e, ok := decodeEvent(fr.Payload); ok && e.typ == "session_destroyed" && !s.opts.All &&
				s.opts.SessionID != "" && e.sessionID == s.opts.SessionID {
				// The session the script listens to is gone.
				s.dispatch(fr.Payload)
				return ScriptResult{}, true
			} else if ok && e.typ == "session_created" && s.attached {
				sess, _ := e.ev["session"].(map[string]any)
				id, _ := sess["session_id"].(string)
				s.attachNew(id)
			}
			s.dispatch(fr.Payload)
		case <-timerC:
			s.fire(next)
		case <-s.wake:
			s.runCallbacks()
		case <-forC:
			return ScriptResult{}, true
		case <-ctx.Done():
			return ScriptResult{Code: 130}, true
		case <-s.ctx.Done():
		}
		if tm != nil {
			tm.Stop()
		}
	}
}

// ---- calls that need a client -------------------------------------------------

// queue performs a client action at once on the client named by -C.
func (s *Script) queue(L *lua.LState, name string) int {
	if s.opts.ClientID == "" {
		L.RaiseError("rex.client.queue: no client is targeted. Use -C.")
	}
	payload := map[string]any{"client_id": s.opts.ClientID, "action": name}
	if L.GetTop() >= 2 && L.Get(2) != lua.LNil {
		g, err := ToGo(L.Get(2))
		if err != nil {
			L.RaiseError("rex.client.queue: %v", err)
		}
		payload["args"] = g
	}
	if _, err := s.caller.Call(s.ctx, "client.perform", payload); err != nil {
		L.RaiseError("rex.client.queue: %v", err)
	}
	return 0
}

// invokeServer runs an action the script does not define on the server.
func (s *Script) invokeServer(L *lua.LState, name string, args lua.LValue) int {
	payload := map[string]any{"action": name, "origin": "script"}
	if args != lua.LNil {
		g, err := ToGo(args)
		if err != nil {
			return pushResult(L, nil, err)
		}
		payload["args"] = g
	}
	if sid := s.currentSession(); sid != "" {
		payload["session_id"] = sid
	}
	if bid := s.currentBlock(); bid != "" {
		payload["block_id"] = bid
	}
	raw, err := s.caller.Call(s.ctx, "client.action", payload)
	if err != nil {
		return pushResult(L, nil, err)
	}
	var out struct {
		Result json.RawMessage `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	L.Push(JSONToLua(L, out.Result))
	return 1
}

// ScriptDir returns the directory require uses for a script file.
func ScriptDir(path string) string {
	if path == "" || path == "-" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	return filepath.Dir(abs)
}
