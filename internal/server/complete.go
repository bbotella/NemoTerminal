// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ---- target.complete (TREE-M-COMPLETE-001) ---------------------------------

type completeReq struct {
	resolveReq
	Prefix string `json:"prefix"`
}

// completion is one suggestion. They are gathered in tree order, and the
// sorts are stable, so equal values keep that order. rank orders equal
// pane labels: by window position, detached panes last.
type completion struct {
	value, form string
	target      obj
	rank        int
}

func (s *Server) mComplete(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req completeReq
	if err := decodeInput(payload, &req, `netapi: decoding args for "target.complete": `); err != nil {
		return nil, err
	}
	if perr := checkTargetReq("target.complete", req.resolveReq); perr != nil {
		return nil, perr
	}
	prefix := strings.ToLower(strings.TrimSpace(req.Prefix))
	s.mu.Lock()
	defer s.mu.Unlock()
	req.preview = c != nil && c.revision > 31
	out := []obj{}
	for _, kind := range req.Kinds {
		out = append(out, s.completeKind(req.resolveReq, kind, prefix)...)
	}
	return o("completions", out), nil
}

// completeKind lists one kind's completions: labels (ordered without regard
// to case), then window positions, then short IDs. Called with s.mu held.
func (s *Server) completeKind(req resolveReq, kind, prefix string) []obj {
	var labels, ordinals, ids []completion
	add := func(target obj, id, label string, ordinal, rank int) {
		if label != "" && strings.HasPrefix(strings.ToLower(label), prefix) {
			labels = append(labels, completion{label, "label", target, rank})
		}
		if ordinal > 0 {
			if v := strconv.Itoa(ordinal); strings.HasPrefix(v, prefix) {
				ordinals = append(ordinals, completion{v, "ordinal", target, 0})
			}
		}
		if v := shortID(id); v != "" && strings.HasPrefix(v, prefix) {
			ids = append(ids, completion{v, "id", target, 0})
		}
	}
	switch kind {
	case "client":
		for _, cl := range s.connsInOrder() {
			add(clientTarget(cl), cl.id, cl.info.Label, 0, 0)
		}
	case "session":
		// Session completions ignore the context (TREE-M-RESOLVE-006).
		for _, sess := range s.sessions {
			add(sessionTarget(sess), sess.ID, sess.Label, 0, 0)
		}
	default:
		sessions, inWindow, named, ok := s.completeScope(req)
		if !ok {
			return nil
		}
		// Equal pane labels go in the order the panes were made, wherever
		// a swap or a detach put them since (observed). Block IDs give that
		// order: proto.NewID makes UUIDv7s, which google/uuid keeps
		// monotonic within the process, and an ID never changes after.
		// Equal window labels likewise go in the order the windows were
		// made (observed).
		var made []string
		for _, sess := range sessions {
			for _, w := range sess.Windows {
				made = append(made, w.ID)
				for _, b := range w.blocks() {
					made = append(made, b.ID)
				}
			}
			for _, b := range sess.Detached {
				made = append(made, b.ID)
			}
		}
		slices.Sort(made)
		madeRank := func(id string) int { r, _ := slices.BinarySearch(made, id); return r }
		for _, sess := range sessions {
			for wi, w := range sess.Windows {
				if inWindow != nil && w != inWindow {
					continue
				}
				if kind == "window" {
					add(windowTarget(sess, w, wi+1, named), w.ID, w.Label, wi+1, madeRank(w.ID))
					continue
				}
				for _, b := range w.blocks() {
					add(blockTarget(sess, w, wi+1, b, named, req.preview), b.ID, b.Label, 0, madeRank(b.ID))
				}
			}
			if kind == "block" && inWindow == nil {
				for _, b := range sess.Detached {
					add(blockTarget(sess, nil, 0, b, named, req.preview), b.ID, b.Label, 0, madeRank(b.ID))
				}
			}
		}
	}
	sort.SliceStable(labels, func(i, j int) bool {
		a, b := strings.ToLower(labels[i].value), strings.ToLower(labels[j].value)
		if a != b {
			return a < b
		}
		// Labels that differ only in case go in byte order (observed).
		if labels[i].value != labels[j].value {
			return labels[i].value < labels[j].value
		}
		return labels[i].rank < labels[j].rank
	})
	sort.SliceStable(ordinals, func(i, j int) bool {
		a, _ := strconv.Atoi(ordinals[i].value)
		b, _ := strconv.Atoi(ordinals[j].value)
		return a < b
	})
	sort.SliceStable(ids, func(i, j int) bool { return ids[i].value < ids[j].value })
	var out []obj
	for _, group := range [][]completion{labels, ordinals, ids} {
		for _, c := range group {
			out = append(out, o("value", c.value, "form", c.form, "target", c.target))
		}
	}
	return out
}

// completeScope is the part of the tree window and block completions come
// from, chosen as target.resolve chooses it. A scope that names no single
// session or window gives nothing to complete (ok is false). Called with
// s.mu held.
func (s *Server) completeScope(req resolveReq) (sessions []*Session, inWindow *Window, named, ok bool) {
	sessionScoped := req.Scope != nil && req.Scope.Session != ""
	ctxSess, _ := s.contextOf(req)
	named = !sessionScoped && ctxSess == nil && len(s.sessions) > 1
	sessions = s.sessions
	switch {
	case sessionScoped:
		sess, _, _ := s.matchSession(strings.TrimSpace(req.Scope.Session))
		if sess == nil {
			return nil, nil, false, false
		}
		sessions = []*Session{sess}
	case ctxSess != nil:
		sessions = []*Session{ctxSess}
	}
	if req.Scope != nil && req.Scope.Window != "" {
		w, _, _ := scopeWindow(sessions, strings.TrimSpace(req.Scope.Window))
		if w == nil {
			return nil, nil, false, false
		}
		inWindow, sessions = w, []*Session{w.sess}
	}
	return sessions, inWindow, named, true
}

// shortID is the last six hex digits of an ID, the form the reference
// offers for completion.
func shortID(id string) string {
	if len(id) < 6 {
		return ""
	}
	return strings.ToLower(id[len(id)-6:])
}
