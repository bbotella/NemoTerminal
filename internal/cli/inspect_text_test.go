// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

// covers: TREE-CLI-INSPECT-001
func TestPrintInspect(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	view := []byte(`{"revision":3,"session_id":"session:s","label":"work","active_window_id":"window:b",
		"windows":[{"window_id":"window:a","label":"A","focused_block_id":"block:1","layers":[{"blocks":[{},{}]}]},
		{"window_id":"window:b","label":"B","focused_block_id":"block:3","layers":[{"blocks":[{}]}]}]}`)
	clients := []byte(`{"clients":[{"client_id":"client:c","principal":{"display":"uid 501","transport":"unix"},"connected_at":"2026-12-17T09:59:18Z"}]}`)
	var b bytes.Buffer
	if err := printInspect(&b, view, clients, false, now); err != nil {
		t.Fatal(err)
	}
	want := `session: session:s
label: work
active-window: window:b
windows: 2
clients:
  uid 501 over unix  42s ago  client:c

WINDOW    LABEL  ACTIVE  FOCUSED BLOCK  BLOCKS
window:a  A      false   block:1        2
window:b  B      true    block:3        1
`
	if b.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	if err := printInspect(&b, view, clients, true, now); err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, b.String())
	}
	if _, ok := got["clients"]; !ok || len(got) != 6 {
		t.Errorf("json keys = %v, want the view's five plus clients", got)
	}
	for d, w := range map[time.Duration]string{0: "0s", 59 * time.Second: "59s", 5 * time.Minute: "5m", 3 * time.Hour: "3h", 72 * time.Hour: "3d"} {
		if age(d) != w {
			t.Errorf("age(%v) = %q, want %q", d, age(d), w)
		}
	}
}
