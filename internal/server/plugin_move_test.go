// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// covers: PLUG-MOVE-001
func TestPanelTransferAndRestart(t *testing.T) {
	dir := t.TempDir()
	init := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(init, []byte(`rex.plugin{name="tracker",module="tracker"}`), 0600); err != nil {
		t.Fatal(err)
	}
	write := func(key string) {
		src := fmt.Sprintf(`rex.block_type{name="org.test.tracker",title="Tracker",
 methods={visit={title="Visit",keys={%q},run=function(self)
 local v,e=rex.session.view{}
 if not v then error(e)end
 self.state.visits=(self.state.visits or 0)+1
 return {label=v.label,n=self.state.visits}
 end}},draw=function(self,f)f:print(1,1,"tracker")end}`, key)
		if e := os.WriteFile(filepath.Join(dir, "tracker.lua"), []byte(src), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("d")
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = init })
	c := dial(t, ts)
	a := c.createSession("first", &layout{Block: &blockSpec{Flavor: "org.test.tracker"}})
	dst := c.createSession("second", nil)
	w, b := a.InitialWindows[0].WindowID, a.InitialWindows[0].BlockIDs[0]
	first, second := a.SessionID, dst.SessionID
	labels := map[string]string{first: "first", second: "second"}
	check := func(s string, n int) {
		t.Helper()
		var got struct {
			Label string
			N     int
		}
		c.bm(s, b, "visit", o(), &got)
		if got.Label != labels[s] || got.N != n {
			t.Fatalf("visit %d in %s got %+v", n, labels[s], got)
		}
	}
	check(first, 1)
	for i := 2; i <= 14; i++ {
		c.call("session.transfer_window", o("session_id", first, "to_session_id", second, "window_id", w), nil)
		if i == 8 {
			write("j")
			c.call("server.plugin_restart", o("name", "tracker"), nil)
			var got struct{ Actions []panelShortcut }
			c.bm(second, b, "shortcuts", o(), &got)
			if len(got.Actions) < 1 || len(got.Actions[0].Keys) < 1 || got.Actions[0].Keys[0] != "j" {
				t.Fatalf("stale keys: %+v", got)
			}
		}
		check(second, i)
		first, second = second, first
	}
}
