// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"bytes"
	"encoding/json"
	"testing"
)

// FuzzControlMessage decodes untrusted bytes as the server and clients do
// (into Message, Hello and Welcome). Decoding must never panic, and one
// encode/decode pass must reach a fixed point.
//
// covers: PROTO-HELLO-001, PROTO-HELLO-002, PROTO-REQ-001, PROTO-REQ-002, PROTO-REQ-003, PROTO-REQ-004, PROTO-EVT-001
func FuzzControlMessage(f *testing.F) {
	for _, s := range []string{
		`{"type":"hello","client":{"kind":"cli","platform":"macos","name":"rex","version":"1.0.1"},"api_revision":31}`,
		`{"type":"welcome","protocol":"rex.control.v1","limits":{"max_message_bytes":1048576},"client":{"id":"client:0193","reconnect_token":"abc"},"api_revision":31,"api_server_revision":31}`,
		`{"type":"request","id":"control-1","method":"session.list"}`,
		`{"type":"request","id":"control-2","method":"session.create","payload":{"label":"x","bogus":1}}`,
		`{"type":"response","id":"control-1","seq":0,"payload":{"sessions":[]}}`,
		`{"type":"response","id":"control-1","seq":3,"error":{"code":"method_not_found","message":"netapi: no handler for method \"x\"","status":404}}`,
		`{"type":"event","seq":1,"payload":{"type":"session_event","payload":{"session_id":"s","event":{"type":"t","payload":{}}}}}`,
		`{"type":"request","payload":null,"seq":null,"error":null}`,
		`{"seq":1e300}`, `{"seq":-1,"api_revision":-5}`, `[]`, `null`, `"\ud800"`, `{"type":"\xff"}`, ``,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var m Message
		if json.Unmarshal(data, &m) == nil {
			roundTrip(t, &m, func() any { return new(Message) })
			if m.Error != nil {
				_ = m.Error.Error()
				_ = StatusOf(m.Error.Code)
			}
			_ = IDKind(m.ID)
			_ = IsID(m.ID, "client")
		}
		var h Hello
		if json.Unmarshal(data, &h) == nil {
			roundTrip(t, &h, func() any { return new(Hello) })
		}
		var w Welcome
		if json.Unmarshal(data, &w) == nil {
			roundTrip(t, &w, func() any { return new(Welcome) })
		}
	})
}

// roundTrip encodes v, decodes it into a fresh value and encodes again; the
// two encodings must be identical.
func roundTrip(t *testing.T, v any, fresh func() any) {
	t.Helper()
	b1, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("re-encoding a decoded value: %v (%#v)", err, v)
	}
	v2 := fresh()
	if err := json.Unmarshal(b1, v2); err != nil {
		t.Fatalf("decoding our own encoding %s: %v", b1, err)
	}
	b2, err := json.Marshal(v2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("round trip not stable:\n%s\n%s", b1, b2)
	}
}
