// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

// Clients, block creators and introspection extras (spec/features/005,
// SRV-CLIENT-*, SRV-CREATOR-001, SRV-API-002). This file sorts after
// methods.go, so its init adds to the dispatch table methods.go creates.

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

func init() {
	methods["client.list"] = (*Server).mClientList
	methods["client.inspect"] = (*Server).mClientInspect
	methods["client.set_label"] = (*Server).mClientSetLabel
	methods["block_creator.list"] = (*Server).mBlockCreatorList
}

const maxClientLabel = 64

// ---- clients ----------------------------------------------------------------

// clientObj is a client as client.list reports it. Called with s.mu held.
func (s *Server) clientObj(c *conn) obj {
	m := clientJSON(c)
	var ids []string
	for _, sess := range s.sessions {
		if sess.clients[c] {
			ids = append(ids, sess.ID)
		}
	}
	if len(ids) > 0 {
		m = append(m, kv{"session_ids", ids})
	}
	return m
}

// connsInOrder returns the open connections in the order they connected.
// Client IDs are UUIDv7, so they sort by creation time. Called with s.mu held.
func (s *Server) connsInOrder() []*conn {
	out := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].connected.Equal(out[j].connected) {
			return out[i].connected.Before(out[j].connected)
		}
		return out[i].id < out[j].id
	})
	return out
}

func (s *Server) mClientList(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Kinds     []string `json:"kinds"`
		SessionID string   `json:"session_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var sess *Session
	if id := absentSession(req.SessionID); id != "" {
		// A session that does not exist has no clients (TREE-ID-002).
		if sess, _ = s.session(id); sess == nil {
			return o("clients", []any{}), nil
		}
	}
	list := []any{}
	for _, cl := range s.connsInOrder() {
		if sess != nil && !sess.clients[cl] {
			continue
		}
		if len(req.Kinds) > 0 && !contains(req.Kinds, cl.info.Kind) {
			continue
		}
		list = append(list, s.clientObj(cl))
	}
	return o("clients", list), nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) mClientInspect(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		ClientID *string `json:"client_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.ClientID == nil || *req.ClientID == "" {
		return nil, proto.Errorf("bad_request", "decoding client.inspect input: client_id is required")
	}
	if !strings.HasPrefix(*req.ClientID, "client:") {
		return nil, proto.Errorf("bad_request", "client_id %q is not a client ID", *req.ClientID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for cl := range s.conns {
		if cl.id == *req.ClientID {
			out := o("client", s.clientObj(cl))
			if cl.declared != nil {
				out = append(out, kv{"actions", cl.declared})
			}
			return out, nil
		}
	}
	return nil, proto.Errorf("not_found", "client %s not found", *req.ClientID)
}

func (s *Server) mClientSetLabel(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		Label    string          `json:"label"`
		ClientID json.RawMessage `json:"client_id"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	if req.ClientID != nil {
		return nil, proto.Errorf("bad_request", "client_id is refused: a connection can only label itself")
	}
	label := strings.TrimSpace(req.Label)
	if msg := checkClientLabel(label); msg != "" {
		return nil, proto.Errorf("bad_request", "%s", msg)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.info.Label == label {
		return o(), nil
	}
	c.info.Label = label
	s.watchers(o("type", "client_changed", "payload", o("client", s.clientObj(c))), true, map[*conn]bool{c: true})
	return o(), nil
}

// The client kinds and platforms a hello keeps; any other non-empty value
// is reported as "other" (SRV-CLIENT-003, observed).
var (
	helloKinds     = []string{"cli", "app", "agent", "other"}
	helloPlatforms = []string{"macos", "linux", "windows", "freebsd", "ios", "web", "other"}
)

// knownOrOther returns v when it is empty or one of known, else "other".
func knownOrOther(v string, known []string) string {
	if v == "" || slices.Contains(known, v) {
		return v
	}
	return "other"
}

// checkClientLabel returns why a label is refused, or "".
func checkClientLabel(label string) string {
	switch {
	case len(label) > maxClientLabel:
		return "the label is longer than 64 bytes"
	case !utf8.ValidString(label):
		return "the label is not valid UTF-8"
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return "the label holds a control character"
		}
	}
	return ""
}

// repairHelloInfo applies the label rules to a hello's client info, fixing
// what set_label would refuse (SRV-CLIENT-003).
func repairHelloInfo(info proto.ClientInfo) proto.ClientInfo {
	info.Name = cutBytes(info.Name, 256)
	info.Version = cutBytes(info.Version, 256)
	info.Kind = knownOrOther(info.Kind, helloKinds)
	info.Platform = knownOrOther(info.Platform, helloPlatforms)
	label := strings.TrimSpace(info.Label)
	label = cutBytes(label, maxClientLabel)
	if checkClientLabel(label) != "" {
		label = ""
	}
	info.Label = label
	return info
}

// cutBytes shortens s to at most n bytes without splitting a character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// resolveClient resolves a client query for target.resolve
// (TREE-M-RESOLVE-004). Called with s.mu held.
// clientTarget is a client as target.resolve and target.complete give it.
func clientTarget(cl *conn) obj {
	return o("kind", "client", "client_id", cl.id, "label", cl.info.Label, "where", strings.TrimSpace(cl.info.Name+" "+cl.info.Version))
}

func (s *Server) resolveClient(query string) resolveResult {
	res := resolveResult{Query: query, Status: "not_found"}
	q := strings.TrimSpace(query)
	target := clientTarget
	conns := s.connsInOrder()
	if q == "" {
		var apps []*conn
		for _, cl := range conns {
			if cl.info.Kind == "app" {
				apps = append(apps, cl)
			}
		}
		switch len(apps) {
		case 1:
			res.Status, res.Target = "resolved", target(apps[0])
		case 0:
			res.Reason = "no client of kind app is connected"
		default:
			res.Status = "ambiguous"
			for _, cl := range apps {
				res.Candidates = append(res.Candidates, target(cl))
			}
		}
		return res
	}
	for stage := 0; stage < 3; stage++ {
		var m []*conn
		for _, cl := range conns {
			var ok bool
			switch stage {
			case 0:
				ok = cl.id == q
			case 1:
				ok = cl.info.Label != "" && strings.EqualFold(cl.info.Label, q)
			case 2:
				ok = matchStage(3, q, cl.id, "", -1)
			}
			if ok {
				m = append(m, cl)
			}
		}
		if len(m) == 1 {
			res.Status, res.Target = "resolved", target(m[0])
			return res
		}
		if len(m) > 1 {
			res.Status = "ambiguous"
			for _, cl := range m {
				res.Candidates = append(res.Candidates, target(cl))
			}
			return res
		}
	}
	return res
}

// onlyClientKind reports whether a target.resolve request asks for clients.
func onlyClientKind(kinds []string) bool {
	return len(kinds) == 1 && kinds[0] == "client"
}

// scopeWindow narrows a resolution to the window that scope.window names
// (TREE-M-RESOLVE-003). It returns the window, or a failed status. Called
// with s.mu held.
func scopeWindow(sessions []*Session, q string) (*Window, string, []*Window) {
	for stage := 0; stage < 4; stage++ {
		var m []*Window
		for _, sess := range sessions {
			for i, w := range sess.Windows {
				if matchStage(stage, q, w.ID, w.Label, i+1) {
					m = append(m, w)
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

// checkWindowScope refuses a window scope on requests for windows or
// sessions, which cannot be inside a window (observed).
func checkWindowScope(req resolveReq) *proto.Error {
	// The kinds are checked in the order given (TREE-M-RESOLVE-007).
	if slices.Contains(req.Kinds, "client") && slices.ContainsFunc(req.Kinds, func(k string) bool { return k != "client" }) {
		return proto.Errorf("bad_request", "client targets cannot be resolved together with sessions, windows, or blocks")
	}
	for _, k := range req.Kinds {
		switch {
		case k == "session" && req.Scope != nil:
			return proto.Errorf("bad_request", "session target requests do not accept a scope")
		case k == "window" && req.Scope != nil && req.Scope.Window != "":
			return proto.Errorf("bad_request", "window target requests do not accept a window scope")
		}
	}
	return nil
}

// notMatchedReason is the reason of a query that matched nothing when the
// request named several kinds: "no block, window, or session matched"
// (TREE-M-RESOLVE-007).
func notMatchedReason(kinds []string) string {
	switch len(kinds) {
	case 0, 1:
		return ""
	case 2:
		return "no " + kinds[0] + " or " + kinds[1] + " matched"
	}
	return "no " + strings.Join(kinds[:len(kinds)-1], ", ") + ", or " + kinds[len(kinds)-1] + " matched"
}

func scopeStatusText(st string) string {
	if st == "ambiguous" {
		return "is ambiguous"
	}
	return "not found"
}

// ---- block creators ---------------------------------------------------------

// terminalOptionsSchema lists the terminal options nemo acts on (a subset of
// the reference's; see TERM-SPAWN-001, TERM-ENV-001 and TERM-EXIT-001).
const terminalOptionsSchema = `{"type":"object","properties":{` +
	`"command":{"type":["null","array"],"items":{"type":"string"}},` +
	`"cwd":{"type":"string"},` +
	`"env":{"type":"object","additionalProperties":{"type":"string"}},` +
	`"exit":{"type":["null","object"],"properties":{"on_completion":{"type":["null","boolean"],"default":true}}}` +
	`}}`

func (s *Server) mBlockCreatorList(c *conn, payload json.RawMessage) (any, *proto.Error) {
	if err := decode(payload, &struct{}{}); err != nil {
		return nil, err
	}
	flavor := o("name", "shell", "flavor", TerminalCreator+".shell", "title", "Shell",
		"description", "Runs your login shell, or a program you name, in a terminal.",
		"options_schema", json.RawMessage(terminalOptionsSchema))
	return o("creators", []any{o(
		"name", TerminalCreator,
		"title", "Terminal",
		"description", "Terminals that run programs on the server's machine.",
		"host_id", s.hostID,
		"flavors", []any{flavor},
		"api", terminalAPI(),
	)}), nil
}

// blockTypesHelp is help.all's block_types list (SRV-API-002).
func blockTypesHelp() []any {
	ms := []any{}
	for _, m := range terminalMethods() {
		entry := o("name", m.Name, "description", blockMethodDescriptions[m.Name], "invoke", m.Invoke)
		if m.Args != nil {
			entry = append(entry, kv{"args_schema", m.Args})
		}
		if m.Output != nil {
			entry = append(entry, kv{"output_schema", m.Output})
		}
		if len(m.Actions) > 0 {
			entry = append(entry, kv{"actions", m.actionsJSON()})
		}
		ms = append(ms, entry)
	}
	return []any{o("creator", TerminalCreator, "flavors", []string{TerminalCreator + ".shell"}, "methods", ms)}
}
