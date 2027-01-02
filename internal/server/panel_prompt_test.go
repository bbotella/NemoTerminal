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

// covers: PLUG-QUESTION-001
func TestPanelQuestions(t *testing.T) {
	dir := t.TempDir()
	const mod = `rex.block_type{name="test.demo.ask",title="Ask", methods={
  ask={title="Ask",keys="j",run=function(self)
   local x,e=self:pick{title="Choice",items={{id="a",title="Alpha",subtitle="Letter",detail="First"},"b","charlie"},allow_other=true}
   self.state.answer=type(x)=="table" and x.text or x or e or "cancelled without reason"
  end},
  more={title="Many",keys="m",run=function(self)
   local x=self:pick{title="Many",items={{id="one",title="Uno",selected=true},"dos"},multiple=true}
   self.state.answer=table.concat(x,"/")
  end},
  asktext={title="Text",keys="i",run=function(self)
   local x,e=self:input{title="Text",value="Test"}
   self.state.answer=x or e or "cancelled without reason"
  end},
 }, draw=function(self,f) f:print(1,1,self.state.answer or "waiting") end}`
	for name, text := range map[string]string{"demo.lua": mod, "init.lua": `rex.plugin{name="demo",module="demo"}`} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	ts := startServer(t, func(cfg *Config) { cfg.ConfigPath = filepath.Join(dir, "init.lua") })
	c := dial(t, ts)
	s := c.createSession("test", cmdBlock("/bin/sleep", "60")).SessionID
	var id struct {
		ID string `json:"block_id"`
	}
	c.call("session.new_block", o("session_id", s, "flavor", "test.demo.ask"), &id)
	ts.srv.mu.Lock()
	ses, _ := ts.srv.session(s)
	b, _ := findAnyBlock(ses, id.ID)
	ts.srv.mu.Unlock()
	p := b.term.ui
	press := func(keys ...string) {
		t.Helper()
		for _, k := range keys {
			text := ""
			if len(k) == 1 {
				text = k
			}
			if !p.stroke(nil, k, text, false) {
				t.Fatalf("unhandled key %s", k)
			}
		}
	}
	wait := func(want string, answer ...bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			p.mu.Lock()
			m := p.model.(*luaPanel)
			ready := !m.busy
			output := ""
			if ready {
				output = strings.Join(m.Draw(80, 24), " ")
			}
			if p.question != nil && len(answer) == 0 {
				output = strings.Join(p.question.rows(80, 15), " ")
			}
			p.mu.Unlock()
			if strings.Contains(output, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%q missing from %q", want, output)
			}
			time.Sleep(time.Millisecond)
		}
	}
	press("j")
	wait("Alpha")
	wait("Letter")
	wait("First")
	press("a", "down", "enter")
	wait("charlie", true)
	press("j")
	wait("Alpha")
	press("z", "x")
	wait(`Use "zx"`)
	press("enter")
	wait("zx", true)
	press("m")
	wait("1 selected")
	press("down", "tab")
	wait("2 selected")
	press("enter")
	wait("one/dos", true)
	press("i", "x", "enter")
	wait("Testx", true)
	press("i", "esc")
	wait("cancelled without reason", true)
}
