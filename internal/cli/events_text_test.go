// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"
	"time"
)

// covers: EVT-TEXT-001
func TestEventText(t *testing.T) {
	now := time.Date(2026, 12, 17, 9, 57, 46, 0, time.Local)
	se := func(typ, payload string) string {
		return `{"type":"session_event","payload":{"session_id":"session:01-3f1e10","event":{"type":"` + typ + `","payload":` + payload + `}}}`
	}
	for _, tc := range []struct{ in, want string }{
		{se("client_connected", `{"client_id":"client:x-c64c73","principal":{"display":"uid 501"}}`),
			"09:57:46  client_connected              …3f1e10                   uid 501 client …c64c73"},
		{se("block_created", `{"block_id":"block:x-cbe7ee"}`),
			"09:57:46  block_created                 …cbe7ee                   session …3f1e10"},
		{se("block_owner_changed", `{"block_id":"block:x-cbe7ee","owner":"client:x-c64c73","reason":"create"}`),
			"09:57:46  block_owner_changed           …cbe7ee                   owner …c64c73 previous none reason create"},
		{se("session_view_changed", `{"revision":12}`),
			"09:57:46  session_view_changed          …3f1e10                   revision 12"},
		{se("session_label_changed", `{"label":"evh2"}`),
			"09:57:46  session_label_changed         …3f1e10 (evh2)            label evh2"},
		{se("window_created", `{"window_id":"window:x-0bb11d","label":"Two"}`),
			"09:57:46  window_created                …0bb11d                   label Two session …3f1e10"},
		{se("window_closed", `{"window_id":"window:x-0bb11d"}`),
			"09:57:46  window_closed                 …0bb11d                   session …3f1e10"},
		{se("window_label_changed", `{"window_id":"window:x-78fbb6","label":"Main"}`),
			"09:57:46  window_label_changed          …78fbb6                   label Main"},
		{se("active_window_changed", `{"window_id":"window:x-78fbb6"}`),
			"09:57:46  active_window_changed         …3f1e10                   window …78fbb6"},
		{se("block_event", `{"block_id":"block:x-03baef","creator_name":"com.superlogical.terminal","name":"child_exited","payload":{"exit_code":3, "error":"exit status 3"}}`),
			`09:57:46  block_event                   …03baef                   com.superlogical.terminal.child_exited {"exit_code":3,"error":"exit status 3"}`},
		{`{"type":"session_created","payload":{"session":{"session_id":"session:01-9fb6e0","label":"aa3"}}}`,
			"09:57:46  session_created               …9fb6e0 (aa3)"},
		{`{"type":"client_joined","payload":{"client":{"client_id":"client:01-864c1f","info":{"kind":"cli","name":"rex","version":"1.0.1"}}}}`,
			"09:57:46  client_joined                 …864c1f                   rex 1.0.1"},
		{`{"type":"client_left","payload":{"client_id":"client:01-864c1f"}}`,
			"09:57:46  client_left                   …864c1f"},
		{`{"type":"session_destroyed","payload":{"session_id":"session:01-3f1e10"}}`,
			"09:57:46  session_destroyed             …3f1e10"},
	} {
		if got := eventText([]byte(tc.in), now); got != tc.want {
			t.Errorf("\ngot  %q\nwant %q", got, tc.want)
		}
	}
}
