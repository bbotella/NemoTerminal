// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// covers: PLUG-IDLE-001
func TestTimerStatePersists(t *testing.T) {
	dir := shortDir(t)
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	init := write("init.lua", `rex.plugin{name="timer",module="timer"}`)
	write("timer.lua", `rex.block_type{name="org.example.timer",title="Timer",
 create=function(self)
   if not self.state.n then
     self.state.n=1
     self:after(.8,function(self)self.state.n=987654 end)
   end
 end,
 methods={read={run=function(self)return {n=self.state.n}end}},
 draw=function(self,f)f:print(1,1,"N",self.state.n)end}`)
	cfg := func(c *Config) {
		c.Listen = filepath.Join(dir, "sock")
		c.StateDir = filepath.Join(dir, "state")
		c.Restore = true
		c.ConfigPath = init
	}
	ts := startServer(t, cfg)
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "60")).SessionID
	var made struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "org.example.timer"), &made)
	read := func(c *evConn) int {
		var res struct{ N int }
		c.call("block.method", o("session_id", s, "block_id", made.ID, "method", "read"), &res)
		return res.N
	}
	// covers: PLUG-CREATE-001
	// Do not open the terminal or make a method call until the timer has run.
	waitFor(t, 5*time.Second, "timer saved without subsequent input", func() bool {
		data, _ := os.ReadFile(filepath.Join(ts.srv.snapDir, "snapshot.json"))
		return strings.Contains(string(data), "987654")
	})
	if read(c) != 987654 {
		t.Fatal("the first method call reset the live state")
	}
	ts.srv.Stop()
	_ = ts.waitDone(t, 6*time.Second)
	next := startServer(t, cfg)
	again := dial(t, next)
	again.attach(s)
	if read(again) != 987654 {
		t.Fatal("lost timer state after restart")
	}
}
