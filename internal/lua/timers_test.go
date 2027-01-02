// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type timerTest chan string

func (t timerTest) Call(_ context.Context, m string, _ any) (json.RawMessage, error) {
	select {
	case t <- m:
	default:
	}
	return json.RawMessage("{}"), nil
}

// covers: LUA-PREVIEW-001, LUA-TYPE-001
func TestTimersWaitForActivation(t *testing.T) {
	c := LoadConfigSource("init.lua", `
 local skipped=rex.after(0,function()error("cancelled timer ran")end)
 skipped:cancel()
 assert(not skipped:active())
 local timer
 timer=rex.after(0,function(ctx)
   assert(ctx.origin=="timer" and not timer:active())
   rex.call("test.started",{})
   rex.after(.06,function()rex.call("test.late",{}) end)
 end)
 assert(timer:active())`, LoadOptions{})
	defer c.Close()
	if c.Failed {
		t.Fatal(c.Diagnostics)
	}
	ch := make(timerTest, 2)
	if len(ch) != 0 {
		t.Fatal("timer at load")
	}
	c.ActivateTimers(func(string) Caller { return ch })
	select {
	case m := <-ch:
		if m != "test.started" {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("no timer", c.RuntimeDiagnostics())
	}
	c.Retire()
	select {
	case v := <-ch:
		t.Fatal("retired timer", v)
	case <-time.After(100 * time.Millisecond):
	}
}
