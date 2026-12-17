// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
	"time"
)

const keyFnLua = `
local function put(ctx, s)
  rex.call("block.method", { session_id = ctx.session_id, block_id = ctx.block_id, method = "write", args = { data = s } })
end
rex.bind("ctrl+g", function(ctx, ev)
  put(ctx, "<" .. ev.keybinding .. "|" .. ev.physical_keybinding .. "|" .. ev.type .. "|" .. ev.source .. "|" .. ev.action .. "|" .. ev.payload.key .. "|" .. tostring(ev.prefix) .. "|" .. tostring(ctx.origin) .. ">")
  return true
end)
rex.bind("ctrl+b>x", function(ctx, ev) put(ctx, "<BX:" .. table.concat(ev.prefix, ",") .. ">") return true end)
rex.bind("ctrl+b>y", function(ctx, ev) put(ctx, "<BY>") end)
rex.bind("ctrl+n", function(ctx, ev) put(ctx, "<N1>") return false end)
rex.bind("ctrl+n", function(ctx, ev) put(ctx, "<N2>") return 1 end)
rex.bind("ctrl+o", function(ctx, ev) put(ctx, "<O1>") return true end)
rex.bind("ctrl+o", function(ctx, ev) put(ctx, "<O2>") return false end)
rex.bind("ctrl+a", function(ctx, ev) put(ctx, "<A>") return true end)
rex.bind("ctrl+a", "pane.zoom")
rex.bind("[KeyQ]", function(ctx, ev) put(ctx, "<Q>") return true end)
rex.bind("ctrl+t", function() error("boom") end)
rex.bind("ctrl+w", function(ctx) return true end)
`

func keyEv(code, mods string, cp int, action string) map[string]any {
	text := ""
	if mods == "" && cp > 0 {
		text = string(rune(cp))
	}
	return map[string]any{"key": code, "mods": mods, "consumed_mods": "", "text": text,
		"unshifted_codepoint": cp, "composing": false, "action": action}
}

// covers: KEY-FN-001, KEY-FN-002, KEY-FN-003, KEY-FN-004, TERM-KEY-001
func TestClientKeyFunctions(t *testing.T) {
	ts, _ := startConfigServer(t, keyFnLua)
	c := dial(t, ts)
	cr := c.createSession("keys", cmdBlock("/bin/sh", "-c", "echo READY; exec cat"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	other := dial(t, ts)
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	waitScreen := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := c.capture(sid, bid)
			if strings.HasSuffix(got, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("screen %q does not end with %q", got, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitScreen("READY")
	key := func(k map[string]any, prefix []string, want bool) {
		t.Helper()
		req := map[string]any{"session_id": sid, "key": k}
		if prefix != nil {
			req["prefix"] = prefix
		}
		var out struct {
			Handled *bool `json:"handled"`
		}
		c.call("client.key", req, &out)
		if out.Handled == nil || *out.Handled != want {
			t.Fatalf("client.key %v %v: handled %v, want %v", k, prefix, out.Handled, want)
		}
	}
	key(keyEv("key_g", "ctrl", 'g', "press"), nil, true)
	waitScreen("<ctrl+g|ctrl+[KeyG]|key|input|press|key_g|nil|nil>")
	key(keyEv("key_g", "ctrl", 'g', "release"), nil, false) // releases never reach Lua
	key(keyEv("key_g", "ctrl", 'g', "repeat"), nil, true)
	waitScreen("<ctrl+g|ctrl+[KeyG]|key|input|repeat|key_g|nil|nil>")
	// A sequence: the prefix comes with the key; spellings are normalised.
	key(keyEv("key_x", "", 'x', "press"), []string{"Ctrl+B"}, true)
	waitScreen("<BX:ctrl+b>")
	// A function that does not return true: only the last key reaches the block.
	key(keyEv("key_y", "", 'y', "press"), []string{"ctrl+b"}, false)
	waitScreen("<BY>y")
	// A key alone does not reach functions bound to sequences.
	key(keyEv("key_x", "", 'x', "press"), nil, false)
	waitScreen("<BY>yx")
	key(keyEv("key_x", "", 'x', "press"), []string{}, false)
	waitScreen("yxx")
	// Every function on the key runs, newest first, until one returns true.
	key(keyEv("key_n", "ctrl", 'n', "press"), nil, false)
	waitScreen("<N2><N1>^N")
	key(keyEv("key_o", "ctrl", 'o', "press"), nil, true)
	waitScreen("^N<O2><O1>")
	// A function under an action binding still runs.
	key(keyEv("key_a", "ctrl", 'a', "press"), nil, true)
	waitScreen("<O1><A>")
	// A physical binding matches by position.
	key(keyEv("key_q", "", 'q', "press"), nil, true)
	waitScreen("<A><Q>")

	// Errors.
	if e := c.callErr("client.key", map[string]any{"session_id": sid, "key": keyEv("key_t", "ctrl", 't', "press")}); e == nil ||
		e.Code != "internal" || !strings.HasPrefix(e.Message, "dispatching client key to the configuration file: ") || !strings.Contains(e.Message, "boom") {
		t.Errorf("a failing function: %+v", e)
	}
	if e := c.callErr("client.key", map[string]any{"session_id": sid, "key": keyEv("key_s", "", 's', "press"), "prefix": []string{"bogus+q"}}); e == nil ||
		e.Code != "bad_request" || e.Message != `client key request: prefix[0] "bogus+q": unknown key "bogus"` {
		t.Errorf("a bad prefix: %+v", e)
	}
	if e := other.callErr("client.key", map[string]any{"session_id": sid, "key": keyEv("key_g", "ctrl", 'g', "press")}); e == nil || e.Code != "conflict" {
		t.Errorf("an unattached connection: %+v", e)
	}
	if e := c.callErr("client.key", map[string]any{"session_id": "session:01a28371-0000-7000-8000-000000000000", "key": keyEv("key_g", "ctrl", 'g', "press")}); e == nil || e.Code != "session_not_found" {
		t.Errorf("an unknown session: %+v", e)
	}
	// An unknown block: a function may still take the key; otherwise not_found.
	missing := "block:01a28371-0000-7000-8000-000000000000"
	key2 := func(k map[string]any) map[string]any {
		return map[string]any{"session_id": sid, "block_id": missing, "key": k}
	}
	var out struct {
		Handled bool `json:"handled"`
	}
	c.call("client.key", key2(keyEv("key_w", "ctrl", 'w', "press")), &out)
	if !out.Handled {
		t.Error("a function did not take a key for an unknown block")
	}
	if e := c.callErr("client.key", key2(keyEv("key_m", "", 'm', "press"))); e == nil || e.Code != "not_found" {
		t.Errorf("an unbound key for an unknown block: %+v", e)
	}
	// Functions cannot send keys themselves.
	if !notFromActions["client.key"] {
		t.Error("client.key callable from Lua")
	}
}

// covers: KEY-FN-003
func TestClientKeyFunctionTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 5 s limit")
	}
	ts, _ := startConfigServer(t, `rex.bind("ctrl+s", function() while true do end end)`)
	c := dial(t, ts)
	cr := c.createSession("keys", cmdBlock("/bin/sh", "-c", "exec cat"))
	sid := cr.SessionID
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	start := time.Now()
	e := c.callErr("client.key", map[string]any{"session_id": sid, "key": keyEv("key_s", "ctrl", 's', "press")})
	if e == nil || e.Code != "internal" || !strings.Contains(e.Message, "ran longer than 5s") {
		t.Errorf("a function that never ends: %+v", e)
	}
	if d := time.Since(start); d < 4*time.Second || d > 10*time.Second {
		t.Errorf("the limit took %v", d)
	}
}
