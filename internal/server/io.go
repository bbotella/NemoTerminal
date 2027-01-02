// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func (s *Server) mBlockMethod(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.BlockID == "" {
		return nil, proto.Errorf("bad_request", "block_id is required")
	}
	s.mu.Lock()
	sess, b, _, perr := s.lookupBlock(req.blockReq)
	s.mu.Unlock()
	if perr != nil {
		return nil, perr
	}
	if x := b.external; x != nil {
		if _, defined := s.pluginMethod(b.Creator, req.Method); defined || b.term == nil || !slices.Contains(panelMethods, req.Method) {
			return x.call(c, req.Method, req.Args)
		}
	}
	if b.audio != nil {
		return s.audioMethod(b, req.Method, req.Args)
	}
	if b.remote != nil {
		return b.remote.method(c, sess.ID, b, req.Method, payload)
	}
	if b.term != nil && b.term.ui != nil {
		if _, custom := b.term.ui.model.(*luaPanel); custom {
			if _, defined := s.pluginMethod(b.Creator, req.Method); defined {
				return b.term.ui.method(c, req.Method, req.Args)
			}
		}
	}
	if b.term != nil && b.term.ui != nil && creatorDefines(b.Creator, req.Method) && req.Method != "info" && req.Method != "upload_begin" && req.Method != "download_begin" && req.Method != "drop" {
		return b.term.ui.method(c, req.Method, req.Args)
	}
	if b.fs != nil && (b.term == nil || req.Method == "upload_begin" || req.Method == "download_begin") {
		return s.fsMethod(c, sess.ID, b, req.Method, req.Args)
	}
	if b.tun != nil && (b.term == nil || req.Method == "info") {
		return b.tun.method(req.Method)
	}
	if b.ob != nil {
		return s.onboardingMethod(sess, b, req.Method, req.Args)
	}
	t := b.term
	if !b.hasTerminalUI() {
		return nil, proto.Errorf("method_not_found", "method not found: %q", req.Method)
	}
	if t.ui != nil && !slices.Contains(panelMethods, req.Method) && req.Method != "drop" {
		return nil, proto.Errorf("method_not_found", "method not found: %q", req.Method)
	}
	if out, perr, ok := t.termMethod(req.Method, req.Args); ok {
		return out, perr
	}
	switch req.Method {
	case "list_dir", "upload_begin", "download_begin":
		return s.terminalFiles(c, sess.ID, b, req.Method, req.Args)
	case "drop":
		return s.drop(c, sess.ID, b, req.Args)
	case "input":
		return t.input(c, req.Args)
	case "write": // TERM-WRITE-001
		if _, ok := readFields(req.Args)["data"]; !ok {
			return nil, proto.Errorf("bad_request", "validating input: validating root: required: missing properties: [\"data\"]")
		}
		var a struct {
			Data string `json:"data"`
		}
		if err := decode(req.Args, &a); err != nil {
			return nil, err
		}
		n, err := t.writeFrom(c, []byte(a.Data))
		if err != nil {
			return nil, proto.Errorf("block_unavailable", "%v", err)
		}
		return o("bytes_written", n), nil
	case "program_resume_records": // RESUME-SRV-003
		return o("records", t.resumeRecords(true)), nil
	case "program_status": // STATUS-METHOD-001
		return t.statusRecords(), nil
	case "process": // TERM-PROCESS-001
		return t.processInfo(), nil
	case "resize": // TERM-RESIZE-001, TERM-RESIZE-002
		var a struct {
			Columns      *int `json:"columns"`
			Rows         *int `json:"rows"`
			CellWidthPx  *int `json:"cell_width_px"`
			CellHeightPx *int `json:"cell_height_px"`
		}
		if err := decode(req.Args, &a); err != nil {
			return nil, err
		}
		if a.Columns == nil || a.Rows == nil {
			return nil, proto.Errorf("bad_request", "resize needs columns and rows")
		}
		for _, v := range []struct {
			name string
			n    int
		}{{"columns", *a.Columns}, {"rows", *a.Rows}} {
			if v.n < 1 || v.n > 65535 {
				return nil, proto.Errorf("bad_request", "%s must be between 1 and 65535", v.name)
			}
		}
		// The cell size comes as a pair, or not at all (TERM-RESIZE-001).
		if (a.CellWidthPx == nil) != (a.CellHeightPx == nil) {
			return nil, proto.Errorf("bad_request", "give both cell_width_px and cell_height_px, or neither")
		}
		if a.CellWidthPx != nil {
			if *a.CellWidthPx < 1 || *a.CellHeightPx < 1 || *a.CellWidthPx > math.MaxUint32 || *a.CellHeightPx > math.MaxUint32 {
				return nil, proto.Errorf("bad_request", "cell_width_px and cell_height_px must be between 1 and 4294967295")
			}
		}
		s.requestSize(c, b, desiredSize{cols: *a.Columns, rows: *a.Rows, cellW: a.CellWidthPx, cellH: a.CellHeightPx})
		return o(), nil
	case "size": // TERM-RESIZE-001
		cols, rows := t.size()
		cw, ch := t.cellSize()
		s.mu.Lock()
		var owner any
		if b.owner != nil {
			owner = b.owner.id
		}
		desired := b.desiredJSON()
		s.mu.Unlock()
		return o("columns", cols, "rows", rows, "cell_width_px", cw, "cell_height_px", ch,
			"owner", owner, "desired", desired), nil
	}
	if !creatorDefines(b.Creator, req.Method) {
		return nil, proto.Errorf("method_not_found", "method not found: %q", req.Method)
	}
	return nil, proto.Errorf("not_supported", "block method %q is not supported yet", req.Method)
}

func (s *Server) mClientKey(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Key    *keyenc.Key `json:"key"`
		Prefix []string    `json:"prefix"`
	}
	if err := decodeInput(payload, &req, "client key request: decoding client.key input: "); err != nil {
		return nil, err
	}
	// TREE-ID-002: the request is complete before the session is looked up.
	if req.SessionID = absentSession(req.SessionID); req.SessionID == "" {
		return nil, proto.Errorf("bad_request", "client key request: session_id is required")
	}
	if req.Key == nil {
		return nil, proto.Errorf("bad_request", "client key request: key is required")
	}
	// KEY-FN-004: the caller must be attached; the focused block is read
	// once, before any function runs.
	s.mu.Lock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if perr := attachedErr(c, sess); perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if req.BlockID == "" {
		if w := sess.activeWindow(); w != nil {
			req.BlockID = w.Focused
		}
	}
	s.mu.Unlock()
	prefix := make([]string, 0, len(req.Prefix))
	for i, p := range req.Prefix {
		k, err := nlua.NormalizeKey(p)
		if err != nil {
			return nil, proto.Errorf("bad_request", "client key request: prefix[%d] %q: %v", i, p, err)
		}
		prefix = append(prefix, k)
	}
	// KEY-FN-001: functions bound to the key have the first chance at it.
	good, _, _ := s.configState().snapshot()
	handled, err := good.RunKeyFunctions(context.Background(), nlua.KeyRequest{Key: clientcore.KeyEvent(*req.Key), Prefix: prefix,
		Ctx: nlua.ActionContext{SessionID: req.SessionID, BlockID: req.BlockID}, Caller: inprocCaller{s: s, c: c, configCall: true}})
	if err != nil {
		return nil, proto.Errorf("internal", "dispatching client key to the configuration file: %v", err)
	}
	if handled {
		return o("handled", true), nil
	}
	if req.BlockID == "" {
		return o("handled", false), nil
	}
	s.mu.Lock()
	_, b, _, perr := s.lookupBlock(req.blockReq)
	s.mu.Unlock()
	if perr != nil {
		return nil, perr
	}
	if b.remote != nil {
		return b.remote.forward("client.key", payload)
	}
	// TERM-KEY-001: only the last key of a sequence reaches the program.
	if !b.hasTerminalUI() {
		return o("handled", false), nil
	}
	if b.term.ui != nil {
		delivered := b.term.ui.key(c, *req.Key)
		// A key reaching a Lua screen was passed through by the client
		// dispatcher. Its own method is separate from global key handlers.
		return o("handled", delivered && !b.term.ui.isLua()), nil
	}
	if bs := b.term.keyBytes(*req.Key); len(bs) > 0 {
		if _, err := b.term.writeFrom(c, bs); err != nil {
			return nil, proto.Errorf("block_unavailable", "%v", err)
		}
	}
	return o("handled", false), nil
}

// processInfo implements TERM-PROCESS-001.
func (t *termBlock) processInfo() obj {
	t.mu.Lock()
	var last any
	if t.lastExit != nil {
		last = t.lastExit
	}
	exited := t.exited
	t.mu.Unlock()
	home, _ := os.UserHomeDir()
	var child, fgInfo any
	if !exited && t.cmd != nil && t.cmd.Process != nil {
		c := procInfo(t.cmd.Process.Pid, t.cmd.Args[0])
		child = c
		if fg := t.foreground(); fg > 0 {
			if fg == t.cmd.Process.Pid {
				fgInfo = c
			} else {
				fgInfo = procInfo(fg, "")
			}
		}
	}
	return o("last_exit", last, "child", child, "foreground", fgInfo, "home", home)
}

// ---- target.resolve (TREE-M-RESOLVE-001) --------------------------------

type resolveReq struct {
	preview bool
	Kinds   []string `json:"kinds"`
	Queries []string `json:"queries"`
	Scope   *struct {
		Session string `json:"session"`
		Window  string `json:"window"`
	} `json:"scope"`
	// Context names the pane the caller runs in (TREE-M-RESOLVE-006).
	Context *struct {
		BlockID   *string `json:"block_id"`
		SessionID *string `json:"session_id"`
		ClientID  string  `json:"client_id"`
	} `json:"context"`
}

// checkContext refuses context IDs of the wrong kind, as a decoding error
// of the method's input (TREE-M-RESOLVE-006).
func checkContext(method string, req resolveReq) *proto.Error {
	if req.Context == nil {
		return nil
	}
	if b := req.Context.BlockID; b != nil && !strings.HasPrefix(*b, "block:") {
		return proto.Errorf("bad_request", "netapi: decoding args for %q: block ID must start with \"block:\": %q", method, *b)
	}
	if sid := req.Context.SessionID; sid != nil && !strings.HasPrefix(*sid, "session:") {
		return proto.Errorf("bad_request", "netapi: decoding args for %q: session ID must start with \"session:\": %q", method, *sid)
	}
	return nil
}

// checkTargetReq checks what target.resolve and target.complete share:
// the context, then the kinds, then the scope (TREE-M-RESOLVE-007).
func checkTargetReq(method string, req resolveReq) *proto.Error {
	if perr := checkContext(method, req); perr != nil {
		return perr
	}
	if len(req.Kinds) == 0 {
		return proto.Errorf("bad_request", "target requests require at least one kind")
	}
	// Each kind in turn: mixed with clients, unknown, or repeated.
	for i, k := range req.Kinds {
		before := req.Kinds[:i]
		isClient := func(x string) bool { return x == "client" }
		if (k == "client" && slices.ContainsFunc(before, func(x string) bool { return !isClient(x) })) ||
			(k != "client" && slices.ContainsFunc(before, isClient)) {
			return proto.Errorf("bad_request", "client targets cannot be resolved together with sessions, windows, or blocks")
		}
		switch k {
		case "session", "window", "block", "client":
		default:
			return proto.Errorf("bad_request", "target requests support sessions, windows, blocks, and clients only")
		}
		if slices.Contains(before, k) {
			return proto.Errorf("bad_request", "kinds[%d] duplicates %q", i, k)
		}
	}
	return checkWindowScope(req)
}

// contextOf finds the live session (and block) a request's context names:
// the context block's session, else the context session (TREE-M-RESOLVE-006).
func (s *Server) contextOf(req resolveReq) (*Session, *Block) {
	if req.Context == nil {
		return nil, nil
	}
	if b := req.Context.BlockID; b != nil {
		for _, sess := range s.sessions {
			if blk, _ := findAnyBlock(sess, *b); blk != nil {
				return sess, blk
			}
		}
	}
	if sid := req.Context.SessionID; sid != nil {
		for _, sess := range s.sessions {
			if sess.ID == *sid {
				return sess, nil
			}
		}
	}
	return nil, nil
}

type resolveResult struct {
	Query  string `json:"query"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Target obj    `json:"target,omitempty"`
	// Candidates lists what an ambiguous query matched (TREE-M-RESOLVE-005).
	Candidates []obj `json:"candidates,omitempty"`
}

func (s *Server) mResolve(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req resolveReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkTargetReq("target.resolve", req); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	req.preview = c != nil && c.revision > 31
	results := []resolveResult{}
	for _, q := range req.Queries {
		results = append(results, s.resolveOne(req, q))
	}
	return o("results", results), nil
}

// sessionTarget, windowTarget and blockTarget are target.resolve targets.
// Without a session scope on a server with several sessions, "where" also
// names the session (TREE-M-RESOLVE-005).
func sessionTarget(sess *Session) obj {
	return o("kind", "session", "session_id", sess.ID, "label", sess.Label)
}

func windowTarget(sess *Session, w *Window, ord int, named bool) obj {
	t := o("kind", "window", "session_id", sess.ID, "window_id", w.ID, "label", w.Label, "ordinal", ord)
	if named {
		t = append(t, kv{"where", "in " + sess.Label})
	}
	return t
}

func blockTarget(sess *Session, w *Window, ord int, b *Block, named, preview bool) obj {
	if w == nil { // a detached block (TREE-DETACHED-001)
		where := "detached"
		if named {
			where += " in " + sess.Label
		}
		return o("kind", "block", "session_id", sess.ID, "block_id", b.ID, "label", b.Label, "where", where)
	}
	where := fmt.Sprintf("window %d", ord)
	if named {
		where += " of " + sess.Label
	}
	t := o("kind", "block", "session_id", sess.ID, "window_id", w.ID)
	if preview {
		t = append(t, kv{"layer_id", w.layerIDOf(b.ID)})
	}
	return append(t, o("block_id", b.ID, "label", b.Label, "where", where)...)
}

func (s *Server) resolveOne(req resolveReq, query string) resolveResult {
	if onlyClientKind(req.Kinds) {
		v := s.resolveClient(query) // TREE-M-RESOLVE-004
		if req.preview && v.Status == "not_found" && strings.TrimSpace(query) == "" {
			v.Reason = "no app client is connected"
		}
		return v
	}
	// Space around a query is ignored; the result echoes it as sent.
	q := strings.TrimSpace(query)
	res := resolveResult{Query: query, Status: "not_found"}
	sessionScoped := req.Scope != nil && req.Scope.Session != ""
	ctxSess, ctxBlock := s.contextOf(req)
	named := !sessionScoped && ctxSess == nil && len(s.sessions) > 1
	sessions := s.sessions
	// Session queries match every session, even when the pane context
	// scopes block and window queries (TREE-M-RESOLVE-006).
	sessionPool := s.sessions
	if !sessionScoped && ctxSess != nil {
		sessions = []*Session{ctxSess}
	}
	if sessionScoped {
		sess, st, cands := s.matchSession(strings.TrimSpace(req.Scope.Session))
		if sess == nil {
			res.Status, res.Reason = st, fmt.Sprintf("session scope: session %q %s", req.Scope.Session, scopeStatusText(st))
			for _, x := range cands {
				res.Candidates = append(res.Candidates, sessionTarget(x))
			}
			return res
		}
		sessions = []*Session{sess}
	}
	var inWindow *Window // TREE-M-RESOLVE-003
	if req.Scope != nil && req.Scope.Window != "" {
		w, st, cands := scopeWindow(sessions, strings.TrimSpace(req.Scope.Window))
		if w == nil {
			res.Status, res.Reason = st, fmt.Sprintf("window scope: window %q %s", req.Scope.Window, scopeStatusText(st))
			for _, x := range cands {
				res.Candidates = append(res.Candidates, windowTarget(x.sess, x, windowOrdinal(x.sess, x), named))
			}
			return res
		}
		inWindow, sessions = w, []*Session{w.sess}
	}
	wants := func(k string) bool {
		for _, x := range req.Kinds {
			if x == k {
				return true
			}
		}
		return len(req.Kinds) == 0
	}
	// An empty query is the default target in scope.
	if q == "" {
		if len(sessions) != 1 && !sessionScoped && inWindow == nil {
			if len(sessions) == 0 {
				res.Reason = "there are no sessions"
				return res
			}
			res.Status = "ambiguous"
			res.Reason = "more than one session exists"
			if wants("block") || wants("window") {
				res.Reason += "; choose one with -s"
			}
			for _, x := range sessions {
				res.Candidates = append(res.Candidates, sessionTarget(x))
			}
			return res
		}
		sess := sessions[0]
		w := sess.activeWindow()
		if inWindow != nil {
			w = inWindow
		}
		// The context block is the default when the scope holds it.
		if ctxBlock != nil && ctxSess == sess && (inWindow == nil || ctxBlock.win == inWindow) {
			switch {
			case wants("block"):
				res.Status, res.Target = "resolved", blockTarget(sess, ctxBlock.win, windowOrdinal(sess, ctxBlock.win), ctxBlock, named, req.preview)
				return res
			case wants("window") && ctxBlock.win != nil:
				w = ctxBlock.win
			}
		}
		switch {
		case wants("block") && w != nil:
			if b, _ := findBlock(sess, w.Focused); b != nil {
				res.Status, res.Target = "resolved", blockTarget(sess, w, windowOrdinal(sess, w), b, named, req.preview)
			}
		case wants("window") && w != nil:
			res.Status, res.Target = "resolved", windowTarget(sess, w, windowOrdinal(sess, w), named)
		case wants("session"):
			res.Status, res.Target = "resolved", sessionTarget(sess)
		case w == nil:
			res.Reason = "session has no windows" // TREE-EMPTY-001
		}
		return res
	}
	// Stages: full ID, label, position, ID suffix (>= 4 chars).
	var found []obj
	for stage := 0; stage < 4 && len(found) == 0; stage++ {
		for _, sess := range sessionPool {
			if wants("session") && !sessionScoped && matchStage(stage, q, sess.ID, sess.Label, -1) {
				found = append(found, sessionTarget(sess))
			}
			if !slices.Contains(sessions, sess) {
				continue
			}
			for wi, w := range sess.Windows {
				if inWindow != nil && w != inWindow {
					continue
				}
				if wants("window") && matchStage(stage, q, w.ID, w.Label, wi+1) {
					found = append(found, windowTarget(sess, w, wi+1, named))
				}
				if wants("block") {
					for _, b := range w.blocks() {
						if matchStage(stage, q, b.ID, b.Label, -1) {
							found = append(found, blockTarget(sess, w, wi+1, b, named, req.preview))
						}
					}
				}
			}
			if wants("block") && inWindow == nil {
				for _, b := range sess.Detached {
					if matchStage(stage, q, b.ID, b.Label, -1) {
						found = append(found, blockTarget(sess, nil, 0, b, named, req.preview))
					}
				}
			}
		}
	}
	switch len(found) {
	case 0:
		res.Reason = notMatchedReason(req.Kinds)
	case 1:
		res.Status, res.Target = "resolved", found[0]
	default:
		// Grouped by kind in the order the request names the kinds, and
		// panes by session, then in the order they were made, which their
		// time-ordered IDs give, wherever a swap or a detach put them
		// since (observed).
		sessionRank := map[string]int{}
		for i, x := range s.sessions {
			sessionRank[x.ID] = i
		}
		field := func(t obj, k string) string {
			for _, f := range t {
				if f.k == k {
					if v, ok := f.v.(string); ok {
						return v
					}
				}
			}
			return ""
		}
		rank := func(t obj) int {
			if i := slices.Index(req.Kinds, field(t, "kind")); i >= 0 {
				return i
			}
			return len(req.Kinds)
		}
		slices.SortStableFunc(found, func(a, b obj) int {
			if d := rank(a) - rank(b); d != 0 {
				return d
			}
			if field(a, "kind") == "block" && field(b, "kind") == "block" {
				if d := sessionRank[field(a, "session_id")] - sessionRank[field(b, "session_id")]; d != 0 {
					return d
				}
				return strings.Compare(field(a, "block_id"), field(b, "block_id"))
			}
			return 0
		})
		res.Status, res.Candidates = "ambiguous", found
	}
	return res
}

func windowOrdinal(sess *Session, w *Window) int {
	for i, x := range sess.Windows {
		if x == w {
			return i + 1
		}
	}
	return 0
}

// matchSession resolves a session query, returning (nil, status, candidates)
// on failure; the candidates are the sessions an ambiguous query matched.
func (s *Server) matchSession(q string) (*Session, string, []*Session) {
	for stage := 0; stage < 4; stage++ {
		var m []*Session
		for _, sess := range s.sessions {
			if matchStage(stage, q, sess.ID, sess.Label, -1) {
				m = append(m, sess)
			}
		}
		// A block ID names the session holding it.
		if stage == 0 && len(m) == 0 && proto.IDKind(q) == "block" {
			for _, sess := range s.sessions {
				if b, _ := findAnyBlock(sess, q); b != nil {
					m = append(m, sess)
				}
			}
		}
		if len(m) == 1 {
			return m[0], "resolved", nil
		}
		if len(m) > 1 {
			return nil, "ambiguous", m
		}
	}
	return nil, "not_found", nil
}

// matchStage implements one stage of the resolution order.
func matchStage(stage int, q, id, label string, ordinal int) bool {
	switch stage {
	case 0:
		return q == id
	case 1:
		return strings.EqualFold(q, label)
	case 2:
		n, err := strconv.Atoi(q)
		return err == nil && ordinal > 0 && n == ordinal
	case 3:
		if len(q) < 4 {
			return false
		}
		return strings.HasSuffix(strings.ReplaceAll(id, "-", ""), strings.ReplaceAll(strings.ToLower(q), "-", "")) ||
			strings.HasSuffix(id, strings.ToLower(q))
	}
	return false
}
