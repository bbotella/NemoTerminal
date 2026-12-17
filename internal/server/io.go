// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/internal/keyenc"
	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/internal/vt"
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
	s.mu.Lock()
	_, b, _, perr := s.lookupBlock(req.blockReq)
	s.mu.Unlock()
	if perr != nil {
		return nil, perr
	}
	t := b.term
	switch req.Method {
	case "write": // TERM-WRITE-001
		var a struct {
			Data string `json:"data"`
		}
		if err := decode(req.Args, &a); err != nil {
			return nil, err
		}
		if _, err := t.write([]byte(a.Data)); err != nil {
			return nil, proto.Errorf("block_unavailable", "%v", err)
		}
		return o(), nil
	case "format": // TERM-FORMAT-001
		var a struct {
			Format   string `json:"format"`
			Trim     bool   `json:"trim"`
			Unwrap   bool   `json:"unwrap"`
			Offset   int    `json:"offset"`
			MaxBytes int    `json:"max_bytes"`
		}
		if err := decode(req.Args, &a); err != nil {
			return nil, err
		}
		if a.Format != "" && a.Format != "text" {
			return nil, proto.Errorf("not_supported", "format %q is not supported yet", a.Format)
		}
		text := t.vt.Text(vt.TextOptions{Trim: a.Trim, Unwrap: a.Unwrap})
		return chunk(text, a.Offset, a.MaxBytes), nil
	case "program_resume_records": // RESUME-SRV-003
		return o("records", t.resumeRecords(true)), nil
	case "program_status": // STATUS-METHOD-001
		return t.statusRecords(), nil
	case "process": // TERM-PROCESS-001
		return t.processInfo(), nil
	case "resize": // TERM-RESIZE-001, TERM-RESIZE-002
		var a struct {
			Columns *int `json:"columns"`
			Rows    *int `json:"rows"`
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
		t.resize(*a.Columns, *a.Rows)
		return o(), nil
	case "size": // TERM-RESIZE-001
		cols, rows := t.size()
		return o("columns", cols, "rows", rows, "cell_width_px", 8, "cell_height_px", 16,
			"owner", nil, "desired", []any{}), nil
	}
	return nil, proto.Errorf("not_supported", "block method %q is not supported yet", req.Method)
}

// chunk returns part of text for paged reads, cutting on a UTF-8 boundary.
// maxChunk bounds one reply's content so that even fully escaped JSON (6
// bytes per byte) fits in a message; callers page with offset
// (TERM-FORMAT-002).
const maxChunk = proto.MaxMessageBytes / 8

func chunk(text string, offset, max int) obj {
	if max <= 0 || max > maxChunk {
		max = maxChunk
	}
	total := len(text)
	if offset < 0 || offset > total {
		offset = total
	}
	end := total
	if max > 0 && offset+max < total {
		end = offset + max
		for end > offset && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == offset {
			// The room is smaller than the next character: send that one
			// character anyway, so paging always moves forward.
			_, n := utf8.DecodeRuneInString(text[offset:])
			end = offset + n // n is at least 1 when offset < total
		}
	}
	return o("content", text[offset:end], "total", total, "eof", end == total)
}

func (s *Server) mClientKey(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		blockReq
		Key    keyenc.Key `json:"key"`
		Prefix []string   `json:"prefix"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	// KEY-FN-004: the caller must be attached; the focused block is read
	// once, before any function runs.
	s.mu.Lock()
	sess, perr := s.session(req.SessionID)
	if perr != nil {
		s.mu.Unlock()
		return nil, perr
	}
	if !sess.clients[c] {
		s.mu.Unlock()
		return nil, proto.Errorf("conflict", "stream is not attached to session %s", sess.ID)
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
	handled, err := good.RunKeyFunctions(context.Background(), nlua.KeyRequest{Key: clientcore.KeyEvent(req.Key), Prefix: prefix,
		Ctx: nlua.ActionContext{SessionID: req.SessionID, BlockID: req.BlockID}, Caller: inprocCaller{s, c}})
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
	// TERM-KEY-001: only the last key of a sequence reaches the program.
	if bs := keyenc.Encode(req.Key); len(bs) > 0 && b.term != nil {
		if _, err := b.term.write(bs); err != nil {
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
	Kinds   []string `json:"kinds"`
	Queries []string `json:"queries"`
	Scope   *struct {
		Session string `json:"session"`
		Window  string `json:"window"`
	} `json:"scope"`
}

type resolveResult struct {
	Query  string `json:"query"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Target obj    `json:"target,omitempty"`
}

func (s *Server) mResolve(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req resolveReq
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if perr := checkWindowScope(req); perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	results := []resolveResult{}
	for _, q := range req.Queries {
		results = append(results, s.resolveOne(req, q))
	}
	return o("results", results), nil
}

func (s *Server) resolveOne(req resolveReq, q string) resolveResult {
	if onlyClientKind(req.Kinds) {
		return s.resolveClient(q) // TREE-M-RESOLVE-004
	}
	res := resolveResult{Query: q, Status: "not_found"}
	sessions := s.sessions
	if req.Scope != nil && req.Scope.Session != "" {
		sess, st := s.matchSession(req.Scope.Session)
		if sess == nil {
			res.Status = st
			return res
		}
		sessions = []*Session{sess}
	}
	var inWindow *Window // TREE-M-RESOLVE-003
	if req.Scope != nil && req.Scope.Window != "" {
		w, st := scopeWindow(sessions, req.Scope.Window)
		if w == nil {
			res.Status, res.Reason = st, fmt.Sprintf("window scope: window %q %s", req.Scope.Window, scopeStatusText(st))
			return res
		}
		inWindow, sessions = w, []*Session{w.sess}
	}
	type cand struct {
		target obj
	}
	var found []cand
	add := func(stage []cand) bool {
		if len(stage) > 0 {
			found = stage
			return true
		}
		return false
	}
	wants := func(k string) bool {
		for _, x := range req.Kinds {
			if x == k {
				return true
			}
		}
		return len(req.Kinds) == 0
	}
	sessionTarget := func(sess *Session) obj {
		return o("kind", "session", "session_id", sess.ID, "label", sess.Label)
	}
	windowTarget := func(sess *Session, w *Window, ord int) obj {
		return o("kind", "window", "session_id", sess.ID, "window_id", w.ID, "label", w.Label, "ordinal", ord)
	}
	blockTarget := func(sess *Session, w *Window, ord int, b *Block) obj {
		return o("kind", "block", "session_id", sess.ID, "window_id", w.ID, "block_id", b.ID, "label", b.Label, "where", fmt.Sprintf("window %d", ord))
	}
	// An empty query is the default target in scope.
	if q == "" {
		if len(sessions) != 1 && !(req.Scope != nil && req.Scope.Session != "") && inWindow == nil {
			if len(sessions) == 0 {
				return res
			}
			res.Status = "ambiguous"
			return res
		}
		sess := sessions[0]
		w := sess.activeWindow()
		if inWindow != nil {
			w = inWindow
		}
		switch {
		case wants("block") && w != nil:
			if b, _ := findBlock(sess, w.Focused); b != nil {
				res.Status, res.Target = "resolved", blockTarget(sess, w, windowOrdinal(sess, w), b)
			}
		case wants("window") && w != nil:
			res.Status, res.Target = "resolved", windowTarget(sess, w, windowOrdinal(sess, w))
		case wants("session"):
			res.Status, res.Target = "resolved", sessionTarget(sess)
		}
		return res
	}
	// Stages: full ID, label, position, ID suffix (>= 4 chars).
	for stage := 0; stage < 4 && len(found) == 0; stage++ {
		var c []cand
		for _, sess := range sessions {
			if wants("session") && (req.Scope == nil || req.Scope.Session == "") && matchStage(stage, q, sess.ID, sess.Label, -1) {
				c = append(c, cand{sessionTarget(sess)})
			}
			for wi, w := range sess.Windows {
				if inWindow != nil && w != inWindow {
					continue
				}
				if wants("window") && matchStage(stage, q, w.ID, w.Label, wi+1) {
					c = append(c, cand{windowTarget(sess, w, wi+1)})
				}
				if wants("block") {
					for _, b := range w.blocks() {
						if matchStage(stage, q, b.ID, b.Label, -1) {
							c = append(c, cand{blockTarget(sess, w, wi+1, b)})
						}
					}
				}
			}
		}
		add(c)
	}
	switch len(found) {
	case 0:
	case 1:
		res.Status, res.Target = "resolved", found[0].target
	default:
		res.Status = "ambiguous"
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

// matchSession resolves a session query, returning (nil, status) on failure.
func (s *Server) matchSession(q string) (*Session, string) {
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
				if b, _ := findBlock(sess, q); b != nil {
					m = append(m, sess)
				}
			}
		}
		if len(m) == 1 {
			return m[0], "resolved"
		}
		if len(m) > 1 {
			return nil, "ambiguous"
		}
	}
	return nil, "not_found"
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
