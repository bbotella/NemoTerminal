// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// covers: LUA-RETIRE-001
func TestReloadReleasesLocks(t *testing.T) {
	key := t.TempDir()
	body := fmt.Sprintf(`local handle
 rex.action{name="acquire",title="Acquire",run=function()
  local l,e=rex.lock(%q)
  if l then handle=l;return "held" end
  return e
 end}`, key)
	ts, path := startConfigServer(t, body)
	c := dial(t, ts)
	reload := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		c.call("server.config_reload", o(), nil)
	}
	acquire := func() string {
		t.Helper()
		var r struct{ Result string }
		c.call("client.action", o("action", "acquire"), &r)
		return r.Result
	}
	if acquire() != "held" || acquire() != "busy" {
		t.Fatal("first generation")
	}
	reload("error('leave old config active')")
	if acquire() != "busy" {
		t.Fatal("failed reload cleared the active lock")
	}
	reload(body)
	for until := time.Now().Add(2 * time.Second); acquire() != "held"; {
		if time.Now().After(until) {
			t.Fatal("retired generation still holds lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	failedKey := key + "-fail"
	reload(fmt.Sprintf(`local lock=rex.lock(%q);error("never installed")`, failedKey))
	reload(fmt.Sprintf(`rex.action{name="acquire",title="Next",run=function()local lock,e=rex.lock(%q);return lock and "held" or e end}`, failedKey))
	for until := time.Now().Add(2 * time.Second); acquire() != "held"; {
		if time.Now().After(until) {
			t.Fatal("failed configuration still holds lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
