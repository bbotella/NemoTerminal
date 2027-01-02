// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// covers: CLI-BLOCK-INSPECT-001
func TestPrintBlockInspect(t *testing.T) {
	block := json.RawMessage(`{"block_id":"block:01a283e5-6ca1-77db-a501-64f1561480f6","label":"det","creator_name":"com.superlogical.terminal",
		"flavor":"com.superlogical.terminal.shell","host_id":"h-1","placement":"detached","owner":"client:01a283e5-ed66-75dc-ae0e-098be8370a12"}`)
	api := json.RawMessage(`{"events":{"title_changed":{},"bell":{}},"methods":{
		"write":{"description":"Type."},"clear":{"description":"Wipe.","actions":[{"name":"clear","title":"Clear It"}]}}}`)
	var b bytes.Buffer
	if err := printBlockInspect(&b, "session:s", block, api); err != nil {
		t.Fatal(err)
	}
	want := `block: block:01a283e5-6ca1-77db-a501-64f1561480f6
session: session:s
label: det
creator: com.superlogical.terminal
flavor: com.superlogical.terminal.shell
host: -
host_id: h-1
placement: detached
owner: …370a12
window: -
methods: 2
events: 2

ACTION    KEYS  NAME
Clear It        com.superlogical.terminal.clear

METHOD  DESCRIPTION
clear   Wipe.
write   Type.

EVENT
bell
title_changed
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// covers: CLI-LS-002
func TestWithWindows(t *testing.T) {
	if got := string(withWindows(json.RawMessage(`{"revision":0,"label":"e"}`))); got != `{"revision":0,"label":"e","windows":[]}` {
		t.Errorf("empty session view = %s", got)
	}
	in := `{"revision":1,"windows":[{"window_id":"w"}]}`
	if got := string(withWindows(json.RawMessage(in))); got != in {
		t.Errorf("view with windows changed: %s", got)
	}
}

// covers: CLI-LS-004, CLI-CTX-001
func TestPaneContext(t *testing.T) {
	for _, k := range []string{"NEMO_SERVER", "REX_SERVER", "NEMO_BLOCK", "REX_BLOCK", "NEMO_SESSION", "REX_SESSION"} {
		t.Setenv(k, "")
	}
	const u = "01a28442-9df2-7a5c-b4c1-4c1374b5c827"
	g := &globals{server: "/tmp/x/s.sock"}
	t.Setenv("REX_BLOCK", "block:"+u)
	t.Setenv("REX_SESSION", "work")
	if pc := g.paneContext(); pc != nil {
		t.Errorf("without REX_SERVER: %v", pc)
	}
	t.Setenv("REX_SERVER", "unix:///tmp/other.sock")
	if pc := g.paneContext(); pc != nil {
		t.Errorf("another server: %v", pc)
	}
	t.Setenv("REX_SERVER", "unix:///tmp/x/s.sock")
	if pc := g.paneContext(); pc["block_id"] != "block:"+u || pc["session_id"] != "" {
		t.Errorf("same server: %v, want the block only (a label is not sent)", pc)
	}
	t.Setenv("REX_SESSION", "session:"+u)
	t.Setenv("REX_BLOCK", "x")
	if pc := g.paneContext(); pc["session_id"] != "session:"+u || pc["block_id"] != "" {
		t.Errorf("session only: %v", pc)
	}
	t.Setenv("NEMO_SESSION", "session:b")
	if pc := g.paneContext(); pc != nil {
		t.Errorf("NEMO_SESSION wins, and session:b is no ID: %v", pc)
	}
	if !sameServer("/tmp/x/s.sock", "unix:///tmp/x/../x/s.sock") {
		t.Error("a bare path and a unix:// address of one socket differ")
	}
}

// covers: CLI-CTX-001
func TestPaneID(t *testing.T) {
	const u = "01a28442-9df2-7a5c-b4c1-4c1374b5c827"
	for _, tc := range []struct{ in, want string }{
		{"block:" + u, "block:" + u},
		{"block:01A284429DF27A5CB4C14C1374B5C827", "block:" + u},
		{"block:{" + u + "}", "block:" + u},
		{"block:urn:uuid:" + u, "block:" + u},
		{"block:" + u + " ", ""},
		{" block:" + u, ""},
		{"BLOCK:" + u, ""},
		{"block:0000", ""},
		{"block:01a28442-9df2-7a5c-b4c1-4c1374b5c82", ""},
		{"session:" + u, ""},
		{"shell", ""},
		{"", ""},
	} {
		if got := paneID("block", tc.in); got != tc.want {
			t.Errorf("paneID(block, %q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// covers: CLI-CLIENT-001
func TestClientPrincipalText(t *testing.T) {
	var cl clientEntry
	cl.ID, cl.State = "client:a", "lost"
	cl.Principal.Display, cl.Principal.Transport = "uid 501", "unix"
	if got := cl.principalText("client:b"); got != "uid 501 over unix (connection lost)" {
		t.Errorf("lost client: %q", got)
	}
	if got := cl.principalText("client:a"); !strings.HasSuffix(got, " (you)") {
		t.Errorf("own client: %q", got)
	}
}
