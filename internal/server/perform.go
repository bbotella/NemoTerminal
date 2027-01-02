// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// ---- client.perform and client.reply (CFG-PERFORM-001 .. 004) --------------

const (
	performDefaultTimeout = 10 * time.Second
	performMaxTimeout     = 30 * time.Second
	performMaxWaiting     = 16
	replyMaxMessage       = 4096
)

// performCall is one client.perform request on its way to its target.
type performCall struct {
	id        string
	target    *conn
	requester *conn
	action    string
	event     obj // client_perform_requested's payload
	timeout   time.Duration
	timer     *time.Timer
	done      chan performResult // buffered; written once
}

type performResult struct {
	out any
	err *proto.Error
}

// clientName names a client in messages: its label in quotes, else its
// name and version.
func clientName(cl *conn) string {
	if cl.info.Label != "" {
		return strconv.Quote(cl.info.Label)
	}
	return strings.TrimSpace(cl.info.Name + " " + cl.info.Version)
}

// requesterJSON is the requester as perform events give it.
func requesterJSON(cl *conn) obj {
	return o("client_id", cl.id, "info", cl.info)
}

func (s *Server) mClientPerform(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var req struct {
		ClientID  string          `json:"client_id"`
		Action    string          `json:"action"`
		Args      json.RawMessage `json:"args"`
		Origin    string          `json:"origin"`
		SessionID string          `json:"session_id"`
		BlockID   string          `json:"block_id"`
		TimeoutMS *int64          `json:"timeout_ms"`
	}
	if err := decode(payload, &req); err != nil {
		return nil, err
	}
	const netapi = `netapi: decoding args for "client.perform": `
	if req.ClientID == "" {
		return nil, proto.Errorf("bad_request", "client_id is required")
	}
	if !proto.IsID(req.ClientID, "client") {
		return nil, proto.Errorf("bad_request", "%sinvalid client ID %q", netapi, req.ClientID)
	}
	if req.Action == "" {
		return nil, proto.Errorf("bad_request", "action is required")
	}
	timeout := performDefaultTimeout
	if req.TimeoutMS != nil {
		if *req.TimeoutMS < 0 {
			return nil, proto.Errorf("bad_request", "timeout_ms must not be negative")
		}
		if *req.TimeoutMS > 0 {
			timeout = min(time.Duration(*req.TimeoutMS)*time.Millisecond, performMaxTimeout)
		}
	}
	if req.SessionID != "" && !strings.HasPrefix(req.SessionID, "session:") {
		return nil, proto.Errorf("bad_request", `%ssession ID must start with "session:": %q`, netapi, req.SessionID)
	}
	if req.BlockID != "" && !strings.HasPrefix(req.BlockID, "block:") {
		return nil, proto.Errorf("bad_request", `%sblock ID must start with "block:": %q`, netapi, req.BlockID)
	}
	if string(req.Args) == "null" {
		req.Args = nil
	}

	s.mu.Lock()
	var target *conn
	for cl := range s.conns {
		if cl.id == req.ClientID {
			target = cl
		}
	}
	if target == nil {
		s.mu.Unlock()
		return nil, proto.Errorf("not_found", "client %s not found", req.ClientID)
	}
	if !target.lostAt.IsZero() {
		// A lost client cannot act until it is back (SRV-CLIENT-004).
		s.mu.Unlock()
		return nil, &proto.Error{Code: "client_unavailable", Message: clientName(target) + " is waiting to reconnect", Status: 409}
	}
	// A client that declared its actions is held to them (CFG-PERFORM-001).
	if target.declared != nil {
		var perr *proto.Error
		schema, ok := target.declaredArgs[req.Action]
		if !ok {
			perr = &proto.Error{Code: "not_supported", Message: fmt.Sprintf("%s does not offer %q", clientName(target), req.Action), Status: 400}
		} else if msg := performArgsProblem(schema, req.Args); msg != "" {
			perr = proto.Errorf("bad_request", "arguments for %q: %s", req.Action, msg)
		}
		if perr != nil {
			s.reportPerform(target, c, req.Action, perr) // CFG-PERFORM-004
			s.mu.Unlock()
			return nil, perr
		}
	}
	waiting := 0
	for _, x := range target.performQ {
		if x.timer == nil {
			waiting++
		}
	}
	if waiting >= performMaxWaiting {
		s.mu.Unlock()
		return nil, &proto.Error{Code: "client_unavailable", Message: fmt.Sprintf("%s is busy: %d requests are already waiting", clientName(target), waiting), Status: 409}
	}
	target.callSeq++
	call := &performCall{id: strconv.Itoa(target.callSeq), target: target, requester: c, action: req.Action,
		timeout: timeout, done: make(chan performResult, 1)}
	ev := o("call_id", call.id, "action", req.Action)
	if req.Args != nil {
		ev = append(ev, kv{"args", req.Args})
	}
	if req.Origin != "" {
		ev = append(ev, kv{"origin", req.Origin})
	}
	if req.SessionID != "" {
		ev = append(ev, kv{"session_id", req.SessionID})
	}
	if req.BlockID != "" {
		ev = append(ev, kv{"block_id", req.BlockID})
	}
	call.event = append(ev, kv{"requester", requesterJSON(c)})
	target.performQ = append(target.performQ, call)
	if len(target.performQ) == 1 {
		s.startCall(call)
	}
	s.mu.Unlock()
	// The answer comes later; the connection goes on with its next
	// requests meanwhile (CFG-PERFORM-002).
	return deferred(func() (any, *proto.Error) {
		r := <-call.done
		return r.out, r.err
	}), nil
}

// startCall sends the call at the front of its target's line, and starts
// its clock: the timeout counts from there (CFG-PERFORM-002). Called with
// s.mu held.
func (s *Server) startCall(call *performCall) {
	call.target.sendEvent(o("type", "client_perform_requested", "payload", call.event))
	call.timer = time.AfterFunc(call.timeout, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(call.target.performQ) == 0 || call.target.performQ[0] != call {
			return
		}
		s.finishCall(call, nil, proto.Errorf("timeout", "%s did not answer within %s", clientName(call.target), call.timeout))
	})
}

// finishCall answers a call's requester, reports it to followers of every
// client (client_performed) and starts the next call in line. Called with
// s.mu held.
func (s *Server) finishCall(call *performCall, out any, perr *proto.Error) {
	if call.timer != nil {
		call.timer.Stop()
	}
	q := call.target.performQ
	if i := slices.Index(q, call); i >= 0 {
		call.target.performQ = slices.Delete(q, i, i+1)
	}
	call.done <- performResult{out, perr}
	s.reportPerform(call.target, call.requester, call.action, perr)
	if len(call.target.performQ) > 0 && call.target.performQ[0].timer == nil {
		s.startCall(call.target.performQ[0])
	}
}

// reportPerform tells the connections that follow every client how a call
// ended (CFG-PERFORM-004). Called with s.mu held.
func (s *Server) reportPerform(target, requester *conn, action string, perr *proto.Error) {
	ev := o("client_id", target.id, "action", action, "requester", requesterJSON(requester))
	if perr == nil {
		ev = append(ev, kv{"outcome", "performed"})
	} else {
		outcome := "failed"
		switch perr.Code {
		case "refused", "not_supported", "bad_request":
			outcome = "refused"
		case "timeout":
			outcome = "timeout"
		}
		ev = append(ev, kv{"outcome", outcome}, kv{"error", o("code", perr.Code, "message", perr.Message)})
	}
	s.watchers(o("type", "client_performed", "payload", ev), true, nil)
}

// failCalls fails every call waiting on c, which lost its connection
// (CFG-PERFORM-003). Called with s.mu held.
func (s *Server) failCalls(c *conn) {
	q := c.performQ
	c.performQ = nil // no next call is started on a client that is gone
	for _, call := range q {
		s.finishCall(call, nil, &proto.Error{Code: "client_unavailable",
			Message: clientName(c) + " lost its connection before it answered", Status: 409})
	}
}

// ClientReplyInput is client.reply's payload. The type is named so that a
// decoding error names it as Rex's does.
type ClientReplyInput struct {
	CallID string          `json:"call_id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// replyStatus is the status a reply's error code is reported with.
var replyStatus = map[string]int{"refused": 403, "not_supported": 400}

func (s *Server) mClientReply(c *conn, payload json.RawMessage) (any, *proto.Error) {
	const prefix = "client reply request: "
	var req ClientReplyInput
	if err := decodeInput(payload, &req, prefix+"decoding client.reply input: "); err != nil {
		return nil, err
	}
	if req.CallID == "" {
		return nil, proto.Errorf("bad_request", "%scall_id is required", prefix)
	}
	f := readFields(payload)
	_, hasResult := f["result"]
	s.mu.Lock()
	defer s.mu.Unlock()
	if q := c.prompts[req.CallID]; q != nil {
		if hasResult == (req.Error != nil) {
			return nil, proto.Errorf("bad_request", "expected exactly one of result and error")
		}
		reply, e := q.parse(req)
		if e != nil {
			return nil, proto.Errorf("bad_request", "%s", e)
		}
		delete(c.prompts, req.CallID)
		q.answers <- reply
		return o(), nil
	}
	var call *performCall
	if len(c.performQ) > 0 && c.performQ[0].id == req.CallID && c.performQ[0].timer != nil {
		call = c.performQ[0]
	}
	if call == nil {
		return nil, proto.Errorf("not_found", "no call %q is waiting for a reply: it was never made, was already answered, or timed out", req.CallID)
	}
	if hasResult == (req.Error != nil) {
		return nil, proto.Errorf("bad_request", "the reply to call %q must set exactly one of result and error", req.CallID)
	}
	if req.Error != nil {
		code, msg := req.Error.Code, req.Error.Message
		if code == "" {
			code = "internal"
		}
		if len(msg) > replyMaxMessage {
			cut := replyMaxMessage
			for cut > 0 && !utf8.RuneStart(msg[cut]) {
				cut--
			}
			msg = msg[:cut] + "…"
		}
		status, ok := replyStatus[code]
		if !ok {
			status = proto.StatusOf(code)
		}
		s.finishCall(call, nil, &proto.Error{Code: code, Message: msg, Status: status})
		return o(), nil
	}
	out := o()
	if string(req.Result) != "null" {
		out = append(out, kv{"result", req.Result})
	}
	s.finishCall(call, append(out, kv{"performed_by", c.id}), nil)
	return o(), nil
}

// performArgsProblem checks a perform's arguments against the schema the
// target declared for the action: the types of the properties sent
// (CFG-PERFORM-001).
func performArgsProblem(schema any, raw json.RawMessage) string {
	sm, _ := schema.(map[string]any)
	if sm == nil || raw == nil {
		return ""
	}
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return "must be an object"
	}
	props, _ := sm["properties"].(map[string]any)
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if req, ok := sm["required"].([]any); ok {
		for _, r := range req {
			if name, _ := r.(string); name != "" {
				if _, ok := args[name]; !ok {
					return fmt.Sprintf("%q is required", name)
				}
			}
		}
	}
	for _, k := range keys {
		p, ok := props[k].(map[string]any)
		if !ok {
			if ap, ok := sm["additionalProperties"].(bool); ok && !ap {
				return fmt.Sprintf("%q is not accepted", k)
			}
			continue
		}
		if t, ok := p["type"].(string); ok && !jsonKind(t, args[k]) {
			return fmt.Sprintf("%q must be %s, not %s", k, t, jsonTypeName(args[k]))
		}
	}
	return ""
}

func jsonKind(t string, v any) bool {
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	}
	return true
}

func jsonTypeName(v any) string {
	switch x := v.(type) {
	case string:
		return "string"
	case float64:
		if x == float64(int64(x)) {
			return "integer"
		}
		return "number"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	}
	return "null"
}
