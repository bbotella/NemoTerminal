// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// gateCaller answers "test.wait" only once its gate is opened, and
// "test.now" at once.
type gateCaller struct {
	gate    chan struct{}
	entered chan struct{}
}

func (g *gateCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if method == "test.wait" {
		g.entered <- struct{}{}
		select {
		case <-g.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return json.RawMessage(`{"method":"` + method + `"}`), nil
}

type runOut struct {
	res RunResult
	err error
	at  time.Duration
}

// runAsync starts an action and returns a channel with its outcome.
func runAsync(c *Config, start time.Time, req RunRequest) <-chan runOut {
	ch := make(chan runOut, 1)
	go func() {
		res, err := c.RunAction(context.Background(), req)
		ch <- runOut{res, err, time.Since(start)}
	}()
	return ch
}

// covers: LUA-ACTION-005
func TestActionsRunWhileOneWaits(t *testing.T) {
	c := load(t, `
rex.action{ name = "slow", title = "S", run = function()
  local r = rex.exec{ "sleep", "2" }
  return r.ok and "slept"
end }
rex.action{ name = "quick", title = "Q", run = function() return "done" end }
rex.action{ name = "quickexec", title = "QE", run = function()
  local ok, v = pcall(function() return rex.exec{ "true" }.ok end)
  return ok and v and "ran"
end }
`)
	start := time.Now()
	slow := runAsync(c, start, RunRequest{Name: "slow"})
	time.Sleep(200 * time.Millisecond) // let slow reach its wait
	for _, name := range []string{"quick", "quickexec"} {
		res, err := c.RunAction(context.Background(), RunRequest{Name: name})
		if err != nil || !res.HasResult {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		if d := time.Since(start); d > 1500*time.Millisecond {
			t.Errorf("%s finished after %v, behind the sleeping action", name, d)
		}
	}
	out := <-slow
	if out.err != nil || out.res.Result != "slept" || out.at < 2*time.Second {
		t.Errorf("slow: %v %+v after %v", out.err, out.res, out.at)
	}
}

// covers: LUA-ACTION-005
func TestActionsInterleave(t *testing.T) {
	c := load(t, `
log = {}
rex.action{ name = "a", title = "A", run = function(ctx)
  table.insert(log, "a1:" .. ctx.session_id)
  rex.client.queue("qa")
  local r = rex.call("test.wait")
  table.insert(log, "a2:" .. ctx.session_id .. ":" .. r.method)
  return ctx.session_id
end }
rex.action{ name = "b", title = "B", run = function(ctx)
  table.insert(log, "b1:" .. ctx.session_id)
  rex.client.queue("qb")
  local ok, r = pcall(rex.call, "test.now")
  table.insert(log, "b2:" .. ctx.session_id .. ":" .. r.method)
  return ctx.session_id
end }
rex.action{ name = "log", title = "L", run = function() return log end }
`)
	g := &gateCaller{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	start := time.Now()
	a := runAsync(c, start, RunRequest{Name: "a", Ctx: ActionContext{SessionID: "sa"}, Caller: g})
	<-g.entered
	b, err := c.RunAction(context.Background(), RunRequest{Name: "b", Ctx: ActionContext{SessionID: "sb"}, Caller: g})
	if err != nil || b.Result != "sb" || !reflect.DeepEqual(b.ClientActions, []ClientAction{{Action: "qb"}}) {
		t.Fatalf("b: %v %+v", err, b)
	}
	close(g.gate)
	out := <-a
	if out.err != nil || out.res.Result != "sa" || !reflect.DeepEqual(out.res.ClientActions, []ClientAction{{Action: "qa"}}) {
		t.Fatalf("a: %v %+v", out.err, out.res)
	}
	l, err := c.RunAction(context.Background(), RunRequest{Name: "log"})
	want := []any{"a1:sa", "b1:sb", "b2:sb:test.now", "a2:sa:test.wait"}
	if err != nil || !reflect.DeepEqual(l.Result, want) {
		t.Errorf("log: %v %#v, want %#v", err, l.Result, want)
	}
}

// covers: LUA-ACTION-004, LUA-ACTION-005
func TestActionTimeoutStopsOnlyThatRun(t *testing.T) {
	path := writeConfig(t, map[string]string{"init.lua": `
rex.action{ name = "hang", title = "H", run = function() rex.exec{ "sleep", "10" } end }
rex.action{ name = "nap", title = "N", run = function() return rex.exec{ "sleep", "0.3" }.ok and "napped" end }
`})
	c := LoadConfig(path, LoadOptions{ActionTimeout: time.Second})
	defer c.Close()
	start := time.Now()
	hang := runAsync(c, start, RunRequest{Name: "hang"})
	time.Sleep(100 * time.Millisecond)
	naps := make([]<-chan runOut, 3)
	for i := range naps {
		naps[i] = runAsync(c, start, RunRequest{Name: "nap"})
	}
	for i, ch := range naps {
		if out := <-ch; out.err != nil || out.res.Result != "napped" {
			t.Errorf("nap %d: %v %+v", i, out.err, out.res)
		}
	}
	out := <-hang
	if out.err == nil || !strings.Contains(out.err.Error(), `action "hang" took longer than 1s`) || out.at > 5*time.Second {
		t.Errorf("hang: %v after %v", out.err, out.at)
	}
}

// covers: LUA-ACTION-001, LUA-ACTION-005
func TestActionErrorDoesNotDisturbOthers(t *testing.T) {
	c := load(t, `
rex.action{ name = "bad", title = "B", run = function()
  rex.exec{ "sleep", "0.2" }
  error("broken")
end }
rex.action{ name = "good", title = "G", run = function(ctx, args)
  rex.exec{ "sleep", "0.4" }
  return args.n * 2
end }
`)
	start := time.Now()
	var wg sync.WaitGroup
	var goods []runOut
	var mu sync.Mutex
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := c.RunAction(context.Background(), RunRequest{Name: "good", Args: map[string]any{"n": 21}})
			mu.Lock()
			goods = append(goods, runOut{res: res, err: err})
			mu.Unlock()
		}()
	}
	_, err := c.RunAction(context.Background(), RunRequest{Name: "bad"})
	if err == nil || err.Error() != "init.lua:4: broken" {
		t.Errorf("bad: %v", err)
	}
	wg.Wait()
	for _, g := range goods {
		if g.err != nil || fmt.Sprint(g.res.Result) != "42" {
			t.Errorf("good: %v %#v", g.err, g.res.Result)
		}
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("runs took %v: they did not overlap", d)
	}
}

// covers: LUA-ACTION-005
func TestCloseWaitsForWaitingRuns(t *testing.T) {
	c := load(t, `
rex.action{ name = "wait", title = "W", run = function()
  local r = rex.call("test.wait")
  return "after"
end }
`)
	g := &gateCaller{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	start := time.Now()
	out := runAsync(c, start, RunRequest{Name: "wait", Caller: g})
	<-g.entered // the run now waits without the state
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	select {
	case o := <-out:
		if o.err == nil {
			t.Errorf("a run cancelled by Close succeeded: %+v", o.res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting run did not end after Close")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
}

// stubbornCaller waits on its gate even after its context is cancelled, so a
// run stays in flight while Close waits for it.
type stubbornCaller struct{ gateCaller }

func (g *stubbornCaller) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if method == "test.wait" {
		g.entered <- struct{}{}
		<-g.gate
	}
	return json.RawMessage(`{}`), nil
}

// TestNoRunStartsWhileClosing checks that once Close has begun, a new run
// is refused instead of starting on a state about to be closed.
//
// covers: LUA-ACTION-005
func TestNoRunStartsWhileClosing(t *testing.T) {
	c := load(t, `
rex.action{ name = "wait", title = "W", run = function() rex.call("test.wait") return "after" end }
rex.action{ name = "quick", title = "Q", run = function() return "ran" end }
`)
	g := &stubbornCaller{gateCaller{gate: make(chan struct{}), entered: make(chan struct{}, 1)}}
	out := runAsync(c, time.Now(), RunRequest{Name: "wait", Caller: g})
	<-g.entered
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	// Close has cancelled the waiting run and now waits for it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		closing := c.closing
		c.mu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close never began")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if res, err := c.RunAction(context.Background(), RunRequest{Name: "quick", Caller: g}); err != ErrNoAction {
		t.Errorf("a run started while closing: %+v, %v", res, err)
	}
	close(g.gate)
	<-out
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
}
