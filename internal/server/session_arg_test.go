// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"
)

// covers: TREE-ID-002
func TestParseSessionID(t *testing.T) {
	const u = "01900000-0000-7000-8000-00000000abcd"
	for _, tc := range []struct {
		raw, id, err    string
		absent, typeErr bool
	}{
		{raw: `"session:` + u + `"`, id: "session:" + u},
		{raw: `"session:01900000-0000-7000-8000-00000000ABCD"`, id: "session:" + u},
		{raw: `"session:019000000000700080000000000abcd0"`, id: "session:01900000-0000-7000-8000-0000000abcd0"},
		{raw: `"session:{` + u + `}"`, id: "session:" + u},
		{raw: `"session:urn:uuid:` + u + `"`, id: "session:" + u},
		{raw: `null`, absent: true},
		{raw: ``, absent: true},
		{raw: `"session:00000000-0000-0000-0000-000000000000"`, absent: true},
		{raw: `"foo"`, err: `session ID must start with "session:": "foo"`},
		{raw: `""`, err: `session ID must start with "session:": ""`},
		{raw: `"SESSION:` + u + `"`, err: `session ID must start with "session:": "SESSION:` + u + `"`},
		{raw: `"session:zzz"`, err: "invalid session ID UUID: invalid UUID length: 3"},
		{raw: `"session:` + u + ` "`, err: "invalid session ID UUID: invalid UUID length: 37"},
		{raw: `"session:xx900000-0000-7000-8000-000000000000"`, err: "invalid session ID UUID: invalid UUID format"},
		{raw: `5`, err: "json: cannot unmarshal number into Go value of type string", typeErr: true},
		{raw: `true`, err: "json: cannot unmarshal bool into Go value of type string", typeErr: true},
		{raw: `{}`, err: "json: cannot unmarshal object into Go value of type string", typeErr: true},
		{raw: `[]`, err: "json: cannot unmarshal array into Go value of type string", typeErr: true},
	} {
		id, absent, typeErr, err := parseSessionID(json.RawMessage(tc.raw))
		got := ""
		if err != nil {
			got = err.Error()
		}
		if id != tc.id || absent != tc.absent || typeErr != tc.typeErr || got != tc.err {
			t.Errorf("parseSessionID(%s) = %q, %v, %v, %q; want %q, %v, %v, %q", tc.raw, id, absent, typeErr, got, tc.id, tc.absent, tc.typeErr, tc.err)
		}
	}
}

// covers: TREE-ID-002
func TestCheckSessionArg(t *testing.T) {
	for _, tc := range []struct{ method, payload, want string }{
		{"session.view", `{"session_id":"foo"}`, `netapi: decoding args for "session.view": session_id: session ID must start with "session:": "foo"`},
		{"session.view", `{"session_id":5}`, `netapi: decoding args for "session.view": json: cannot unmarshal number into Go value of type string`},
		{"session.view", `{}`, `netapi: decoding args for "session.view": session_id is required`},
		{"session.view", `{"session_id":"session:00000000-0000-0000-0000-000000000000"}`, `netapi: decoding args for "session.view": session_id is required`},
		{"session.view", `{"session_id":"session:01900000-0000-7000-8000-000000000000"}`, ``},
		{"session.attach", `{"session_id":"session:zzz"}`, `netapi: decoding args for "session.attach": invalid session ID UUID: invalid UUID length: 3`},
		{"session.attach", `{}`, ``},
		{"session.detach", `{}`, `decoding session.detach input: session_id is required`},
		{"session.transfer_window", `{"session_id":null}`, `session_id is required`},
		{"client.key", `{"session_id":"foo"}`, `client key request: decoding client.key input: session ID must start with "session:": "foo"`},
		{"client.key", `{}`, ``},
		{"session.list", `{"session_id":"foo"}`, ``},
		{"session.move", `{"session_id":"session:01900000-0000-7000-8000-000000000000","before_session_id":"session:zzz"}`, `netapi: decoding args for "session.move": invalid session ID UUID: invalid UUID length: 3`},
		{"session.move", `{"session_id":"session:01900000-0000-7000-8000-000000000000","before_session_id":null}`, ``},
		{"session.transfer_window", `{"session_id":"session:01900000-0000-7000-8000-000000000000","to_session_id":5}`, `netapi: decoding args for "session.transfer_window": json: cannot unmarshal number into Go value of type string`},
	} {
		got := ""
		if perr := checkSessionArg(tc.method, readFields(json.RawMessage(tc.payload))); perr != nil {
			got = perr.Message
			if perr.Code != "bad_request" {
				t.Errorf("%s %s: code %s", tc.method, tc.payload, perr.Code)
			}
		}
		if got != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.method, tc.payload, got, tc.want)
		}
	}
}

// covers: TREE-ID-002
func TestCanonicalSession(t *testing.T) {
	in := json.RawMessage(`{"session_id":"session:{01900000-0000-7000-8000-00000000ABCD}","label":"x","before_session_id":"session:01900000000070008000000000000001"}`)
	out, f := canonicalSession("session.move", in, readFields(in))
	var m map[string]string
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["session_id"] != "session:01900000-0000-7000-8000-00000000abcd" || m["label"] != "x" ||
		m["before_session_id"] != "session:01900000-0000-7000-8000-000000000001" {
		t.Errorf("canonicalSession = %v", m)
	}
	if string(f["session_id"]) != `"session:01900000-0000-7000-8000-00000000abcd"` {
		t.Errorf("fields not updated: %s", f["session_id"])
	}
	// Another method's field of the same name is left alone.
	other := json.RawMessage(`{"before_session_id":"session:01900000000070008000000000000001"}`)
	if got, _ := canonicalSession("session.view", other, readFields(other)); string(got) != string(other) {
		t.Errorf("rewrote another method's field: %s", got)
	}
	same := json.RawMessage(`{"session_id":"foo"}`)
	if got, _ := canonicalSession("session.view", same, readFields(same)); string(got) != string(same) {
		t.Error("a malformed ID was rewritten")
	}
}

// The method lists of TREE-ID-002 name methods the server knows, so that a
// misspelt name cannot silently lose its check.
//
// covers: TREE-ID-002
func TestSessionArgListsKnown(t *testing.T) {
	for m := range ownSessionArg {
		if !knownMethods[m] {
			t.Errorf("ownSessionArg: unknown method %q", m)
		}
	}
	for m := range sessionArgRules {
		if !knownMethods[m] {
			t.Errorf("sessionArgRules: unknown method %q", m)
		}
	}
	for m := range otherSessionFields {
		if _, ok := sessionArgRules[m]; !ok {
			t.Errorf("otherSessionFields: %q has no rule", m)
		}
	}
}

// covers: TREE-M-REQUIRED-001
func TestCheckRequired(t *testing.T) {
	f := readFields([]byte(`{"session_id":"x","block_id":null}`))
	if perr := checkRequired("session.describe_block", f); perr != nil {
		t.Errorf("null block_id counts as present: %v", perr)
	}
	perr := checkRequired("session.move_block", readFields([]byte(`{}`)))
	if perr == nil || perr.Message != `validating input: validating root: required: missing properties: ["block_id" "anchor_block_id"]` {
		t.Errorf("move_block: %v", perr)
	}
	for _, m := range []string{"session.transfer_window", "session.attach_all", "target.complete", "block.event", "session.view"} {
		if perr := checkRequired(m, readFields([]byte(`{}`))); perr != nil {
			t.Errorf("%s: %v", m, perr)
		}
	}
}
