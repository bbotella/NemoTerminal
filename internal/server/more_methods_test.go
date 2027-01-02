// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

type testClient struct {
	ClientID   string           `json:"client_id"`
	Info       proto.ClientInfo `json:"info"`
	State      string           `json:"connection_state"`
	SessionIDs []string         `json:"session_ids"`
}

// covers: SRV-CLIENT-001
func TestClientList(t *testing.T) {
	ts := startServer(t, nil)
	a, b := dial(t, ts), dial(t, ts)
	cr := a.createSession("c", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	a.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)

	var out struct {
		Clients []testClient `json:"clients"`
	}
	b.call("client.list", nil, &out)
	if len(out.Clients) != 2 || out.Clients[0].ClientID != a.Welcome.Client.ID || out.Clients[1].ClientID != b.Welcome.Client.ID {
		t.Fatalf("clients %+v, want a then b in connection order", out.Clients)
	}
	if got := out.Clients[0].SessionIDs; len(got) != 1 || got[0] != cr.SessionID {
		t.Errorf("attached client session_ids %v, want [%s]", got, cr.SessionID)
	}
	if out.Clients[1].SessionIDs != nil || out.Clients[1].State != "connected" {
		t.Errorf("unattached client %+v: want no session_ids and state connected", out.Clients[1])
	}

	// session_id filters without the caller attaching.
	b.call("client.list", map[string]any{"session_id": cr.SessionID}, &out)
	if len(out.Clients) != 1 || out.Clients[0].ClientID != a.Welcome.Client.ID {
		t.Errorf("session filter gave %+v, want only a", out.Clients)
	}
	b.call("client.list", map[string]any{"kinds": []string{"app"}}, &out)
	if len(out.Clients) != 0 {
		t.Errorf("kinds [app] gave %+v, want none", out.Clients)
	}
	// A session that does not exist has no clients (TREE-ID-002).
	b.call("client.list", map[string]any{"session_id": "session:01900000-0000-7000-8000-000000000000"}, &out)
	if len(out.Clients) != 0 {
		t.Errorf("unknown session gave %+v, want none", out.Clients)
	}
}

// covers: SRV-CLIENT-002
func TestClientInspect(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	var out struct {
		Client  testClient `json:"client"`
		Actions any        `json:"actions"`
	}
	a.call("client.inspect", map[string]any{"client_id": a.Welcome.Client.ID}, &out)
	if out.Client.ClientID != a.Welcome.Client.ID || out.Actions != nil {
		t.Errorf("inspect self = %+v", out)
	}
	for _, tc := range []struct {
		req  map[string]any
		code string
	}{
		{map[string]any{}, "bad_request"},
		{map[string]any{"client_id": "nope"}, "bad_request"},
		{map[string]any{"client_id": "client:00000000-0000-7000-8000-000000000000"}, "not_found"},
	} {
		if e := a.callErr("client.inspect", tc.req); e.Code != tc.code {
			t.Errorf("client.inspect %v: %v, want %s", tc.req, e, tc.code)
		}
	}
}

// covers: SRV-CLIENT-003
func TestClientSetLabel(t *testing.T) {
	ts := startServer(t, nil)
	watcher, a := dial(t, ts), dial(t, ts)
	watcher.call("session.attach_all", map[string]any{"event_scope": "all"}, nil)

	a.call("client.set_label", map[string]any{"label": "  studio  "}, nil)
	got := watcher.until(5*time.Second, func(e event) bool { return e.Type == "client_changed" })
	if last := got[len(got)-1]; !strings.Contains(string(last.Payload), `"label":"studio"`) {
		t.Errorf("client_changed %s, want the trimmed label", last.Payload)
	}
	a.call("client.set_label", map[string]any{"label": "studio"}, nil) // no change, no event
	a.call("client.set_label", map[string]any{}, nil)                  // removes it
	got = watcher.until(5*time.Second, func(e event) bool { return e.Type == "client_changed" })
	if last := got[len(got)-1]; strings.Contains(string(last.Payload), `"label"`) {
		t.Errorf("second client_changed %s: want the label gone (an unchanged label sends nothing)", last.Payload)
	}
	for _, bad := range []map[string]any{
		{"label": "a\tb"},
		{"label": strings.Repeat("x", 65)},
		{"label": "x", "client_id": a.Welcome.Client.ID},
	} {
		if e := a.callErr("client.set_label", bad); e.Code != "bad_request" {
			t.Errorf("set_label %q: %v, want bad_request", bad, e)
		}
	}

	if checkClientLabel("bad\xff") == "" {
		t.Error("invalid UTF-8 accepted as a label")
	}

	// A hello label is repaired, not refused.
	info := testInfo()
	info.Label = " " + strings.Repeat("é", 40) + " "
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := clientcore.Dial(ctx, ts.ep, info)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var out struct {
		Client testClient `json:"client"`
	}
	if err := c.Call(ctx, "client.inspect", map[string]any{"client_id": c.Welcome.Client.ID}, &out); err != nil {
		t.Fatal(err)
	}
	if l := out.Client.Info.Label; len(l) != 64 || l != strings.Repeat("é", 32) {
		t.Errorf("hello label repaired to %q (%d bytes), want 32 é in 64 bytes", l, len(l))
	}
	if r := repairHelloInfo(proto.ClientInfo{Label: "a\x01b"}); r.Label != "" {
		t.Errorf("control character label kept as %q, want it dropped", r.Label)
	}
	for in, want := range map[[2]string][2]string{
		{"cli", "macos"}: {"cli", "macos"}, {"agent", "linux"}: {"agent", "linux"}, {"app", "ios"}: {"app", "ios"},
		{"web", "android"}: {"other", "other"}, {"CLI", "Linux"}: {"other", "other"}, {"", ""}: {"", ""},
	} {
		r := repairHelloInfo(proto.ClientInfo{Kind: in[0], Platform: in[1]})
		if r.Kind != want[0] || r.Platform != want[1] {
			t.Errorf("hello kind %q platform %q repaired to %q %q, want %q %q", in[0], in[1], r.Kind, r.Platform, want[0], want[1])
		}
	}
	if b, _ := json.Marshal(repairHelloInfo(proto.ClientInfo{Label: "x"})); string(b) != `{"label":"x"}` {
		t.Errorf("empty info fields written as %s, want them left out", b)
	}
}

// covers: SRV-CREATOR-001
func TestBlockCreatorList(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	var out struct {
		Creators []struct {
			Name    string `json:"name"`
			HostID  string `json:"host_id"`
			Flavors []struct {
				Flavor  string          `json:"flavor"`
				Title   string          `json:"title"`
				Options json.RawMessage `json:"options_schema"`
			} `json:"flavors"`
			Title string `json:"title"`
			API   struct {
				Events  map[string]any `json:"events"`
				Methods map[string]any `json:"methods"`
			} `json:"api"`
		} `json:"creators"`
	}
	a.call("block_creator.list", map[string]any{}, &out)
	var names []string
	for _, cr := range out.Creators {
		names = append(names, cr.Name)
		if cr.HostID == "" || cr.Title == "" || len(cr.Flavors) == 0 || len(cr.API.Methods) == 0 {
			t.Errorf("creator %+v", cr)
		}
		for _, f := range cr.Flavors {
			if f.Title == "" || !json.Valid(f.Options) {
				t.Errorf("flavor %+v", f)
			}
		}
	}
	if strings.Join(names, " ") != AudioCreator+" "+FSCreator+" "+OnboardingCreator+" "+TerminalCreator+" "+TunnelCreator+" "+ViewerCreator {
		t.Fatalf("creators %v, want the six, sorted", names)
	}
	if out.Creators[3].API.Methods["format"] == nil || out.Creators[2].API.Events["step_changed"] == nil {
		t.Errorf("terminal methods %v, onboarding events %v", out.Creators[3].API.Methods, out.Creators[2].API.Events)
	}
	// The shell lists the options nemo acts on, not the reference's.
	var shell, mine any
	_ = json.Unmarshal(out.Creators[3].Flavors[0].Options, &shell)
	_ = json.Unmarshal([]byte(terminalOptionsSchema), &mine)
	if !reflect.DeepEqual(shell, mine) {
		t.Errorf("the shell's options schema is %s", out.Creators[3].Flavors[0].Options)
	}
}

// covers: SRV-API-002
func TestHelpBlockTypes(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	var out struct {
		BlockTypes []struct {
			Creator string   `json:"creator"`
			Flavors []string `json:"flavors"`
			Methods []struct {
				Name   string `json:"name"`
				Invoke struct {
					Method string `json:"method"`
				} `json:"invoke"`
			} `json:"methods"`
		} `json:"block_types"`
	}
	a.call("help.all", nil, &out)
	if len(out.BlockTypes) != 6 || out.BlockTypes[3].Creator != TerminalCreator || out.BlockTypes[4].Flavors[1] != TunnelListen {
		t.Fatalf("block_types %+v", out.BlockTypes)
	}
	found := false
	for _, m := range out.BlockTypes[3].Methods {
		if m.Name == "pwd" && m.Invoke.Method == TerminalCreator+".pwd" {
			found = true
		}
	}
	if !found {
		t.Errorf("pwd missing from %+v", out.BlockTypes[0].Methods)
	}
}

type resolveReply struct {
	Results []struct {
		Status string         `json:"status"`
		Reason string         `json:"reason"`
		Target map[string]any `json:"target"`
	} `json:"results"`
}

// covers: TREE-M-RESOLVE-003
func TestResolveWindowScope(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	cr := a.createSession("ws", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	a.call("session.attach", map[string]any{"session_id": cr.SessionID}, nil)
	var nw struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	a.call("session.new_window", map[string]any{"session_id": cr.SessionID, "window_label": "two",
		"layout": cmdBlock("/bin/sh", "-c", "exec sleep 600")}, &nw)

	var out resolveReply
	a.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{"", "shell"},
		"scope": map[string]any{"session": "ws", "window": "1"}}, &out)
	first := cr.InitialWindows[0].BlockIDs[0]
	for i, r := range out.Results {
		if r.Status != "resolved" || r.Target["block_id"] != first {
			t.Errorf("query %d in window 1: %+v, want block %s", i, r, first)
		}
	}
	a.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{""},
		"scope": map[string]any{"window": "two"}}, &out)
	if r := out.Results[0]; r.Status != "resolved" || r.Target["block_id"] != nw.BlockIDs[0] {
		t.Errorf("default block of window two: %+v", r)
	}
	a.call("target.resolve", map[string]any{"kinds": []string{"block"}, "queries": []string{""},
		"scope": map[string]any{"session": "ws", "window": "9"}}, &out)
	if r := out.Results[0]; r.Status != "not_found" || !strings.Contains(r.Reason, "window scope") {
		t.Errorf("missing window: %+v, want not_found with a reason", r)
	}
	if e := a.callErr("target.resolve", map[string]any{"kinds": []string{"window"}, "queries": []string{"1"},
		"scope": map[string]any{"window": "1"}}); e.Code != "bad_request" {
		t.Errorf("window kinds with a window scope: %v, want bad_request", e)
	}
}

// covers: TREE-M-RESOLVE-004
func TestResolveClients(t *testing.T) {
	ts := startServer(t, nil)
	a, b := dial(t, ts), dial(t, ts)
	b.call("client.set_label", map[string]any{"label": "Studio"}, nil)
	id := b.Welcome.Client.ID
	var out resolveReply
	a.call("target.resolve", map[string]any{"kinds": []string{"client"}, "queries": []string{"studio", id, id[len(id)-6:], id[len("client:") : len("client:")+4], ""}}, &out)
	want := []string{"resolved", "resolved", "resolved", "not_found", "not_found"}
	for i, r := range out.Results {
		if r.Status != want[i] {
			t.Errorf("query %d: %+v, want %s", i, r, want[i])
		} else if r.Status == "resolved" && (r.Target["client_id"] != id || r.Target["kind"] != "client" || r.Target["where"] != "nemo-test 0") {
			t.Errorf("query %d target %v", i, r.Target)
		}
	}
	if out.Results[4].Reason == "" {
		t.Errorf("default client with no app: want a reason")
	}
}

// covers: TREE-M-RESOLVE-007
func TestResolveRefusalsAndReasons(t *testing.T) {
	ts := startServer(t, nil)
	a := dial(t, ts)
	a.createSession("rr", cmdBlock("/bin/sh", "-c", "exec sleep 600"))
	for _, c := range []struct {
		kinds []string
		scope map[string]any
		msg   string
	}{
		{[]string{"client", "block"}, nil, "client targets cannot be resolved together with sessions, windows, or blocks"},
		{[]string{"session"}, map[string]any{}, "session target requests do not accept a scope"},
		{[]string{"block", "session"}, map[string]any{"window": "1"}, "session target requests do not accept a scope"},
		{[]string{"window", "session"}, map[string]any{"window": "1"}, "window target requests do not accept a window scope"},
		{[]string{"block", "window"}, map[string]any{"window": "1"}, "window target requests do not accept a window scope"},
	} {
		req := map[string]any{"kinds": c.kinds, "queries": []string{"x"}}
		if c.scope != nil {
			req["scope"] = c.scope
		}
		if e := a.callErr("target.resolve", req); e.Code != "bad_request" || e.Message != c.msg {
			t.Errorf("%v %v: %+v, want bad_request %q", c.kinds, c.scope, e, c.msg)
		}
	}
	for kinds, want := range map[string]string{
		"block":                "",
		"block,window":         "no block or window matched",
		"session,block":        "no session or block matched",
		"block,window,session": "no block, window, or session matched",
	} {
		var out resolveReply
		a.call("target.resolve", map[string]any{"kinds": strings.Split(kinds, ","), "queries": []string{"zzz"}}, &out)
		if r := out.Results[0]; r.Status != "not_found" || r.Reason != want {
			t.Errorf("%s: %+v, want not_found with reason %q", kinds, r, want)
		}
	}
}
