// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A request's session_id is read twice (TREE-ID-002):
//   - leniently, before the method is looked up: an ID that parses names a
//     session that must exist and that the caller must be attached to
//     (routeSession);
//   - strictly, by the methods that take a session_id, once the method is
//     known: an ID that does not parse is bad_request, with the wording of
//     the method's rule (checkSessionArg).

// ownSessionArg are the methods that read session_id themselves, so the
// router does not check it for them (TREE-ID-002).
var ownSessionArg = map[string]bool{
	"session.attach": true, "session.detach": true, "session.attach_all": true, "session.bootstrap": true,
	"client.action": true, "client.key": true, "client.keymap": true, "client.list": true,
	"client.perform": true, "client.reply": true, "client.set_label": true, "client.set_script": true,
	"client.undo_close": true,
}

// sessionArgRule is how a method reports a session_id it cannot read.
type sessionArgRule struct {
	prefix  string // before every message
	field   bool   // name the field before a malformed ID's message
	missing string // the message for an absent, null or zero ID; "" leaves it to the method
}

var sessionArgRules = func() map[string]sessionArgRule {
	netapi := func(m string) string { return fmt.Sprintf("netapi: decoding args for %q: ", m) }
	r := map[string]sessionArgRule{}
	// The methods scoped to one session that they cannot do without.
	for _, m := range []string{
		"session.view", "session.list_clients", "session.list_blocks", "session.describe_block",
		"session.help", "session.open_items", "session.new_window", "session.new_split", "session.new_block", "session.new_layer",
		"session.focus_window", "session.focus_block", "session.focus_direction", "session.focus_next_pane",
		"session.focus_previous_pane", "session.focus_next_window", "session.focus_previous_window",
		"session.zoom_block", "session.set_label", "session.set_window_label", "session.set_block_label",
		"session.set_layer_state", "session.close_window", "session.close_layer", "session.raise_layer",
		"session.lower_layer", "session.resize_layer", "session.float_block", "session.detach_block",
		"session.own_block", "session.disown_block", "session.move_block", "session.swap_blocks",
		"session.resize_pane", "session.move_window",
	} {
		r[m] = sessionArgRule{prefix: netapi(m), field: true, missing: netapi(m) + "session_id is required"}
	}
	// The methods whose session_id is optional, or whose absence they
	// report in their own way.
	for _, m := range []string{
		"session.attach", "session.destroy", "session.move", "block.close", "block.method", "block.event",
		"server.pairing.admit", "data.connect", "client.list", "client.perform", "focus_history.reverse", "server.focus_history.reverse",
	} {
		r[m] = sessionArgRule{prefix: netapi(m)}
	}
	r["session.detach"] = sessionArgRule{prefix: netapi("session.detach"), missing: "decoding session.detach input: session_id is required"}
	r["session.transfer_window"] = sessionArgRule{prefix: netapi("session.transfer_window"), missing: "session_id is required"}
	r["client.action"] = sessionArgRule{prefix: "client action request: decoding client.action input: "}
	r["client.key"] = sessionArgRule{prefix: "client key request: decoding client.key input: "}
	return r
}()

// zeroSessionID is the ID an absent session_id stands for.
const zeroSessionID = "session:00000000-0000-0000-0000-000000000000"

// parseSessionID reads a session_id value. It returns the ID in its
// canonical form, whether the value is absent (JSON null or the zero
// UUID), whether the value is not a string at all, and, for a value that is
// not a session ID, the reason.
func parseSessionID(raw json.RawMessage) (id string, absent, typeErr bool, err error) {
	v := strings.TrimSpace(string(raw))
	if v == "" || v == "null" {
		return "", true, false, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		kind := "number"
		switch v[0] {
		case 't', 'f':
			kind = "bool"
		case '{':
			kind = "object"
		case '[':
			kind = "array"
		}
		return "", false, true, fmt.Errorf("json: cannot unmarshal %s into Go value of type string", kind)
	}
	rest, ok := strings.CutPrefix(s, "session:")
	if !ok {
		return "", false, false, fmt.Errorf("session ID must start with %q: %q", "session:", s)
	}
	u, perr := uuid.Parse(rest)
	if perr != nil {
		return "", false, false, fmt.Errorf("invalid session ID UUID: invalid uuid")
	}
	if u == uuid.Nil {
		return "", true, false, nil
	}
	return "session:" + u.String(), false, false, nil
}

// reqFields is a request's payload as top-level fields, read once per
// request; nil when the payload is not a JSON object.
type reqFields map[string]json.RawMessage

func readFields(payload json.RawMessage) reqFields {
	var m reqFields
	if len(payload) == 0 || json.Unmarshal(payload, &m) != nil {
		return nil
	}
	return m
}

// sessionField returns the payload's session_id, if the payload is an
// object that has one.
func sessionField(payload json.RawMessage) (json.RawMessage, bool) {
	raw, ok := readFields(payload)["session_id"]
	return raw, ok
}

// otherSessionFields are the session-ID fields besides session_id that a
// method reads the same way (TREE-ID-002).
var otherSessionFields = map[string]string{
	"session.move":            "before_session_id",
	"session.transfer_window": "to_session_id",
}

// canonicalSession rewrites the session IDs of a request (session_id, and
// the method's other session-ID field) that are spelled in another form
// the reference accepts (upper case, no dashes, braces, a urn:uuid:
// prefix) to the canonical one, so that the methods can compare IDs as
// strings. It returns the payload, and its fields, as the method will see
// them.
func canonicalSession(method string, payload json.RawMessage, f reqFields) (json.RawMessage, reqFields) {
	changed := false
	for _, name := range []string{"session_id", otherSessionFields[method]} {
		raw, ok := f[name]
		if name == "" || !ok {
			continue
		}
		id, absent, _, err := parseSessionID(raw)
		if err != nil || absent {
			continue
		}
		if q, _ := json.Marshal(id); string(q) != strings.TrimSpace(string(raw)) {
			f[name], changed = q, true
		}
	}
	if !changed {
		return payload, f
	}
	out, err := json.Marshal(f)
	if err != nil {
		return payload, f
	}
	return out, f
}

// routeSession is the router's look at session_id (TREE-ID-002): a
// session_id that parses must name a session, and the caller must be
// attached to it (TREE-ATTACH-001). Anything else is left to the method.
// A request without a connection (the configuration's Lua) is not checked.
func (s *Server) routeSession(c *conn, f reqFields) *proto.Error {
	raw, ok := f["session_id"]
	if c == nil || !ok {
		return nil
	}
	id, absent, _, err := parseSessionID(raw)
	if err != nil || absent {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, perr := s.session(id)
	if perr != nil {
		return perr
	}
	return attachedErr(c, sess)
}

// checkSessionArg is a method's strict reading of session_id, and of its
// other session-ID field, which is read like an optional one (TREE-ID-002).
func checkSessionArg(method string, f reqFields) *proto.Error {
	r, ok := sessionArgRules[method]
	if !ok {
		return nil
	}
	raw, present := f["session_id"]
	_, absent, typeErr, err := parseSessionID(raw)
	switch {
	case err != nil:
		msg := err.Error()
		if r.field && !typeErr {
			msg = "session_id: " + msg
		}
		return proto.Errorf("bad_request", "%s%s", r.prefix, msg)
	case (!present || absent) && r.missing != "":
		return proto.Errorf("bad_request", "%s", r.missing)
	}
	if name := otherSessionFields[method]; name != "" {
		if _, _, _, err := parseSessionID(f[name]); err != nil {
			return proto.Errorf("bad_request", "%s%v", r.prefix, err)
		}
	}
	return nil
}
