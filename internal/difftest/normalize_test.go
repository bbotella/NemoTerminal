// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package difftest

import "testing"

// covers: validation §3 (normaliser rules)
func TestNormalize(t *testing.T) {
	n := New()
	n.Replace["/tmp/work123"] = "$WORK"
	in := `{"session_id": "session:01a282d9-044f-76a7-a2c6-c26ffa776ea4", "other": "session:01a282d9-044f-76a7-a2c6-c26ffa776ea4",
"block": "block:01a282d9-0c8d-7639-8c33-ae4dd2838a0e", "at": "2026-12-17T08:13:16.676086+01:00", "pid": 4242,
"host_id": "588889f0-9169-43ad-8025-3c57ecc86295", "path": "/tmp/work123/x.sock"}
work   776ea4`
	want := `{"session_id": "<session:1>", "other": "<session:1>",
"block": "<block:1>", "at": "<time>", "pid":<pid>,
"host_id": "<uuid:1>", "path": "$WORK/x.sock"}
work   ######`
	if got := n.Normalize(in); got != want {
		t.Fatalf("Normalize:\n%s\nwant:\n%s", got, want)
	}
	// Identity carries across calls.
	if got := n.Normalize("block:01a282d9-0c8d-7639-8c33-ae4dd2838a0e"); got != "<block:1>" {
		t.Fatalf("second call = %q", got)
	}
}

func TestNormalizeTable(t *testing.T) {
	in := "#  LABEL            ID      BLOCKS\n1  Window 936cbdbf  6cbdbf  1\n2  facade  12  1\n"
	want := "#  LABEL            ID      BLOCKS\n1  Window ########  ######  1\n2  facade  12  1\n"
	if got := New().Normalize(in); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestNormalizeLetterOnlyShortID(t *testing.T) {
	got := New().Normalize("LABEL  ID\nwork   ccabeb\nfacade  facade\n\nwe added a decade\n")
	want := "LABEL  ID\nwork   ######\nfacade  facade\n\nwe added a decade\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// covers: validation §3 (version strings)
func TestNormalizeJSONVersion(t *testing.T) {
	in := `"client": {"name": "rex", "version": "1.0.1"}, {"version":"0.0.0-dev"}`
	want := `"client": {"name": "rex", "version": "<version>"}, {"version": "<version>"}`
	if got := New().Normalize(in); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
