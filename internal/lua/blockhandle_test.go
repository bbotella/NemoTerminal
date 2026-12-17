// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

// handleFake answers target.resolve by query and records every call.
type handleFake struct {
	mu      sync.Mutex
	calls   []string
	creator string // what describe_block reports
}

const fullID = "block:01a28394-bc4d-7595-bcd8-4b635317c510"

func (f *handleFake) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	b, _ := json.Marshal(payload)
	f.mu.Lock()
	f.calls = append(f.calls, method+" "+string(b))
	f.mu.Unlock()
	switch method {
	case "target.resolve":
		var req struct {
			Queries []string `json:"queries"`
		}
		_ = json.Unmarshal(b, &req)
		switch req.Queries[0] {
		case "tests":
			return json.RawMessage(`{"results":[{"query":"tests","status":"resolved","target":{"kind":"block","session_id":"session:other","block_id":"block:tests","label":"tests"}}]}`), nil
		case "dup":
			return json.RawMessage(`{"results":[{"query":"dup","status":"ambiguous","reason":"2 blocks match","candidates":[]}]}`), nil
		}
		return json.RawMessage(`{"results":[{"query":"` + req.Queries[0] + `","status":"not_found","reason":"no block matches"}]}`), nil
	case "session.describe_block":
		return json.RawMessage(`{"block":{"creator_name":"` + f.creator + `"}}`), nil
	case "block.method", "com.superlogical.terminal.pwd":
		return json.RawMessage(`{"pwd":"/x"}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *handleFake) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

// covers: LUA-BLOCK-001
func TestBlockHandleResolve(t *testing.T) {
	f := &handleFake{}
	r := runScriptT(t, `local cur = rex.block()
local t = rex.block("tests")
local n, ne = rex.block("nope")
local d, de = rex.block("dup")
local full = rex.block("`+fullID+`")
local again = rex.block(t, "com.superlogical.terminal")
return { cur = { cur.id, cur.session_id }, t = { t.id, t.session_id }, n = n == nil, ne = ne, de = de,
  full = { full.id, full.session_id }, again = again.id, eq = again == t, ne2 = cur ~= t, str = tostring(t) }`,
		ScriptOptions{Caller: f, SessionID: "session:1", BlockID: "block:me"})
	want := `{"again":"block:tests","cur":["block:me","session:1"],"de":"block target \"dup\" is ambiguous: 2 blocks match","eq":true,"full":["` + fullID + `","session:1"],"n":true,"ne":"block target \"nope\" not found: no block matches","ne2":true,"str":"block:tests","t":["block:tests","session:other"]}`
	if got := resultJSON(r.res); got != want {
		t.Errorf("handles:\n got  %s\n want %s (%v)", got, want, r.res.Err)
	}
	calls := f.take()
	if len(calls) != 4 || calls[0] != `target.resolve {"kinds":["block"],"queries":["tests"],"scope":{"session":"session:1"}}` ||
		calls[3] != `target.resolve {"kinds":["block"],"queries":["`+fullID+`"]}` {
		t.Errorf("lookups %q", calls)
	}
	// Without a current block rex.block() raises; a bad argument raises.
	for src, msg := range map[string]string{
		`rex.block()`:           "there is no current block",
		`rex.block(5)`:          "expected a block ID, a label or a handle, got number",
		`rex.block("tests", 1)`: "the creator must be a string",
	} {
		r := runScriptT(t, src, ScriptOptions{Caller: f, SessionID: "session:1"})
		if r.res.Err == nil || !strings.Contains(r.res.Err.Error(), msg) {
			t.Errorf("%s: %v", src, r.res.Err)
		}
	}
}

// covers: LUA-BLOCK-002
func TestBlockHandleMethods(t *testing.T) {
	f := &handleFake{creator: "com.superlogical.terminal"}
	r := runScriptT(t, `local b = rex.block("tests")
local p = b:pwd{}
b:write{ data = "make\r" }
b:call("close", { x = 1 })
b:close()
local ev = b:event{ type = "paste", text = "hi" }
local typed = rex.block("tests", "com.superlogical.terminal")
typed:pwd()
local ok1 = pcall(function() return b.write{ data = "x" } end)
local ok2, e2 = pcall(function() b.id = "other" end)
return { p = p.pwd, ev = ev, ok1 = ok1, e2 = e2 }`, ScriptOptions{Caller: f, SessionID: "session:1"})
	if got := resultJSON(r.res); got != `{"e2":"-e:10: a block handle cannot be changed","ev":true,"ok1":false,"p":"/x"}` {
		t.Errorf("result %s (%v)", got, r.res.Err)
	}
	calls := f.take()
	want := []string{
		`target.resolve {"kinds":["block"],"queries":["tests"],"scope":{"session":"session:1"}}`,
		`block.method {"args":{},"block_id":"block:tests","method":"pwd","session_id":"session:other"}`,
		`block.method {"args":{"data":"make\r"},"block_id":"block:tests","method":"write","session_id":"session:other"}`,
		`block.method {"args":{"x":1},"block_id":"block:tests","method":"close","session_id":"session:other"}`,
		`block.close {"block_id":"block:tests","session_id":"session:other"}`,
		`block.event {"block_id":"block:tests","event":{"text":"hi","type":"paste"},"session_id":"session:other"}`,
		`target.resolve {"kinds":["block"],"queries":["tests"],"scope":{"session":"session:1"}}`,
		`com.superlogical.terminal.pwd {"args":{},"block_id":"block:tests","session_id":"session:other"}`,
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}

	// close and event check the kind of block a typed handle names.
	f = &handleFake{creator: "com.superlogical.fs"}
	r = runScriptT(t, `local b = rex.block("tests", "com.superlogical.terminal")
local c, ce = b:close()
local e, ee = b:event{ type = "paste" }
return { c == nil, ce, e == nil, ee }`, ScriptOptions{Caller: f, SessionID: "session:1"})
	msg := "block block:tests is a com.superlogical.fs block, not a com.superlogical.terminal block"
	if got := resultJSON(r.res); got != `[true,"`+msg+`",true,"`+msg+`"]` {
		t.Errorf("kind check: %s (%v)", got, r.res.Err)
	}
	for _, c := range f.take() {
		if strings.HasPrefix(c, "block.close") || strings.HasPrefix(c, "block.event") {
			t.Errorf("sent despite the wrong kind: %s", c)
		}
	}
}

// covers: LUA-BLOCK-003
func TestBlockHandleAsID(t *testing.T) {
	f := &handleFake{}
	ev := `{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"block:tests","creator_name":"com.superlogical.terminal","name":"bell","payload":{}}}}}`
	r := runScriptT(t, `local b = rex.block("tests")
rex.session.focus_block{ block_id = b }
rex.session.focus_block{ block_id = b, session_id = "session:mine" }
rex.client.inspect{ block_id = b }
rex.call("x.y", { block_id = b, list = { b } })
local got = rex.wait("terminal.bell", { block_id = b }, 2)
return { enc = rex.json.encode({ b = b }), waited = got ~= nil, ret = b }`, ScriptOptions{Caller: f, SessionID: "session:1", ClientID: "client:c"}, ev)
	if got := resultJSON(r.res); got != `{"enc":"{\"b\":\"block:tests\"}","ret":"block:tests","waited":true}` {
		t.Errorf("result %s (%v)", got, r.res.Err)
	}
	var sent []string
	for _, c := range f.take() {
		if !strings.HasPrefix(c, "target.resolve") && !strings.HasPrefix(c, "session.attach") && !strings.HasPrefix(c, "session.list") {
			sent = append(sent, c)
		}
	}
	want := []string{
		`session.focus_block {"block_id":"block:tests","session_id":"session:other"}`,
		`session.focus_block {"block_id":"block:tests","session_id":"session:mine"}`,
		`client.inspect {"block_id":"block:tests","client_id":"client:c","session_id":"session:other"}`,
		`x.y {"block_id":"block:tests","list":["block:tests"]}`,
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
}

// covers: LUA-BLOCK-004
func TestBlockHandleInConfig(t *testing.T) {
	c := load(t, `local b, e = rex.block("tests")
rex.action{ name = "h", title = "H", run = function(ctx)
  local cur = rex.block()
  local t = rex.block("tests")
  return { cur = cur.id, t = t.id, pwd = t:pwd{}.pwd }
end }
local kept
rex.action{ name = "keep", title = "K", run = function() kept = rex.block("tests") end }
rex.action{ name = "use", title = "U", run = function() return kept:pwd{}.pwd end }`)
	wantDiags(t, c.Diagnostics, "warning init.lua:1: rex.block: the configuration file cannot look up a block while it loads: there is no client in scope")
	f := &handleFake{}
	res, err := c.RunAction(context.Background(), RunRequest{Name: "h", Caller: f, Ctx: ActionContext{SessionID: "session:1", BlockID: "block:me"}})
	b, _ := json.Marshal(res.Result)
	if err != nil || string(b) != `{"cur":"block:me","pwd":"/x","t":"block:tests"}` {
		t.Errorf("action: %v %s", err, b)
	}
	// A handle kept by one run works in a later one, with that run's caller.
	if _, err := c.RunAction(context.Background(), RunRequest{Name: "keep", Caller: f, Ctx: ActionContext{SessionID: "session:1"}}); err != nil {
		t.Fatal(err)
	}
	f2 := &handleFake{}
	if res, err := c.RunAction(context.Background(), RunRequest{Name: "use", Caller: f2}); err != nil || res.Result != "/x" || len(f2.take()) != 1 {
		t.Errorf("kept handle: %v %+v", err, res)
	}
	if _, err := c.RunAction(context.Background(), RunRequest{Name: "h", Caller: f, Ctx: ActionContext{SessionID: "session:1"}}); err == nil ||
		!strings.Contains(err.Error(), "there is no current block") {
		t.Errorf("no current block: %v", err)
	}
}
