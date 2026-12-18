// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type hostsReply struct {
	Hosts []map[string]any `json:"hosts"`
	Hash  string           `json:"hash"`
}

// Every client hears that the list changed, with its new hash; a put that
// changes nothing, and a remove of nothing, are not announced, and neither
// is a reload that leaves the list as it was.
//
// covers: HOSTS-EVENT-001
func TestHostsChanged(t *testing.T) {
	ts, path := startConfigServer(t, "")
	a, b := dial(t, ts), dial(t, ts)
	host := map[string]any{"id": "host:01900000-0000-7000-8000-000000000001", "label": "build", "endpoints": []string{"ssh://b"}}
	var put struct{ Hash string }
	a.call("hosts.put", map[string]any{"host": host}, &put)
	ev := b.until(3*time.Second, isType("hosts_changed"))
	if got := evHash(ev[len(ev)-1]); got != put.Hash {
		t.Fatalf("event hash %v, put hash %s", got, put.Hash)
	}
	a.call("hosts.put", map[string]any{"host": host}, nil)                                         // unchanged
	a.call("hosts.remove", map[string]any{"id": "host:01900000-0000-7000-8000-000000000009"}, nil) // nothing there
	a.call("server.config_reload", map[string]any{}, nil)                                          // same list
	if err := os.WriteFile(path, []byte(`rex.host{ label = "d", endpoint = "ssh://d" }`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.call("server.config_reload", map[string]any{}, nil)
	var list hostsReply
	a.call("hosts.list", map[string]any{}, &list)
	ev = b.until(3*time.Second, isType("hosts_changed"))
	for _, e := range ev[:len(ev)-1] {
		if e.Type == "hosts_changed" {
			t.Fatalf("announced a change that was none: %v", ev)
		}
	}
	if got := evHash(ev[len(ev)-1]); got != list.Hash || len(list.Hosts) != 2 {
		t.Fatalf("after reload: event hash %v, list %+v", got, list)
	}
}

// Stored hosts and removals outlive the server.
//
// covers: HOSTS-STORE-001
func TestHostsPersist(t *testing.T) {
	state := filepath.Join(shortDir(t), "state")
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "init.lua")
	if err := os.WriteFile(cfgPath, []byte(`rex.host{ label = "decl", endpoint = "ssh://d", id = "host:01900000-0000-7000-8000-0000000000aa" }`), 0o600); err != nil {
		t.Fatal(err)
	}
	mod := func(c *Config) { c.StateDir, c.ConfigPath = state, cfgPath }
	ts := startServer(t, mod)
	c := dial(t, ts)
	c.call("hosts.put", map[string]any{"host": map[string]any{"label": "kept", "endpoints": []string{"ssh://k"}, "x": []int{1}}}, nil)
	c.call("hosts.remove", map[string]any{"id": "host:01900000-0000-7000-8000-0000000000aa"}, nil)
	var before hostsReply
	c.call("hosts.list", map[string]any{}, &before)
	ts.srv.Stop()

	c2 := dial(t, startServer(t, mod))
	var after hostsReply
	c2.call("hosts.list", map[string]any{}, &after)
	if after.Hash != before.Hash || len(after.Hosts) != 1 || after.Hosts[0]["label"] != "kept" {
		t.Fatalf("before %+v\nafter %+v", before, after)
	}
}

// Without a state directory nothing can be stored; the file has a size
// limit.
//
// covers: HOSTS-PUT-004
func TestHostsLimits(t *testing.T) {
	c := dial(t, startServer(t, func(c *Config) { c.StateDir = "" }))
	var list hostsReply
	c.call("hosts.list", map[string]any{}, &list)
	host := map[string]any{"label": "x", "endpoints": []string{"ssh://x"}}
	if perr := c.callErr("hosts.put", map[string]any{"host": host}); perr == nil || perr.Code != "not_supported" {
		t.Fatalf("put without a state dir: %v", perr)
	}

	c = dial(t, startServer(t, nil))
	pad := strings.Repeat("p", 200<<10)
	var perr error
	for i := 0; i < 8 && perr == nil; i++ {
		h := map[string]any{"label": "h" + string(rune('a'+i)), "endpoints": []string{"ssh://x"}, "pad": pad}
		if e := c.callAny("hosts.put", map[string]any{"host": h}); e != nil {
			if e.Code != "too_large" {
				t.Fatalf("put %d: %v", i, e)
			}
			perr = e
		}
	}
	if perr == nil {
		t.Fatal("no limit")
	}
	var raw json.RawMessage
	c.call("hosts.list", map[string]any{}, &raw)
}

func evHash(e event) string {
	var p struct{ Hash string }
	_ = json.Unmarshal(e.Payload, &p)
	return p.Hash
}
