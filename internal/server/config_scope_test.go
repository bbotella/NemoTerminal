// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// covers: LUA-SCOPE-001
func TestConfigurationScope(t *testing.T) {
	ts, _ := startConfigServer(t, `local function see()
 for _,s in ipairs(rex.call("session.list").sessions)do
  if s.label=="other" then
   local r,e=rex.session.view{session_id=s.session_id}
   return r and r.label or e
  end
 end
 return "not found"
end
rex.action{name="see",title="See",run=see}
rex.bind("ctrl+g", function() assert(see()=="other","cross session error"); return true end)`)
	c := dial(t, ts)
	local := c.createSession("main", cmdBlock("/bin/sleep", "50")).SessionID
	other := c.createDetached("other", cmdBlock("/bin/sleep", "50")).SessionID
	assertDetached := func() {
		t.Helper()
		for name, req := range map[string]obj{
			"session.view":  o("session_id", other),
			"client.action": o("session_id", other, "action", "see"),
			"client.key":    o("session_id", other, "key", keyEv("key_g", "ctrl", 103, "press")),
		} {
			if e := c.callErr(name, req); e.Code != "conflict" {
				t.Fatalf("unattached %s: %v", name, e)
			}
		}
	}
	assertDetached()
	var answer struct{ Result string }
	c.call("client.action", o("session_id", local, "action", "see"), &answer)
	if answer.Result != "other" {
		t.Fatal(answer)
	}
	assertDetached()
	var key struct{ Handled bool }
	c.call("client.key", o("session_id", local, "key", keyEv("key_g", "ctrl", 103, "press")), &key)
	if !key.Handled {
		t.Fatal("configured key not handled")
	}
	assertDetached()
}
