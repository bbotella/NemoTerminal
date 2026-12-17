// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

// sessFake plays a server for rex.exec.session: it creates the hidden
// terminal, reports its program as running for a number of looks, and
// answers pwd, process, format and blob_read.
type sessFake struct {
	mu        sync.Mutex
	calls     []string
	exitAfter int // looks at process before the program has exited; -1 never
	exitCode  int
	pwd       string
	fgCwd     string
	content   string // the whole text format returns
	page      int    // when > 0, format and blob_read return at most this much
	newErr    error
	looks     int
}

func (f *sessFake) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	b, _ := json.Marshal(payload)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+string(b))
	switch method {
	case "session.new_block":
		if f.newErr != nil {
			return nil, f.newErr
		}
		return json.RawMessage(`{"block_id":"block:hidden","revision":1}`), nil
	case "block.method":
		var p struct {
			Method  string         `json:"method"`
			BlockID string         `json:"block_id"`
			Args    map[string]any `json:"args"`
		}
		_ = json.Unmarshal(b, &p)
		switch p.Method {
		case "process":
			if p.BlockID != "block:hidden" {
				return json.Marshal(map[string]any{"last_exit": nil, "foreground": map[string]any{"cwd": f.fgCwd}, "child": map[string]any{"cwd": "/child"}})
			}
			f.looks++
			if f.exitAfter >= 0 && f.looks > f.exitAfter {
				return json.Marshal(map[string]any{"last_exit": map[string]any{"exit_code": f.exitCode}, "foreground": nil})
			}
			return json.Marshal(map[string]any{"last_exit": nil, "foreground": map[string]any{"cwd": f.fgCwd}, "child": map[string]any{"cwd": "/child"}})
		case "pwd":
			if f.pwd == "" {
				return json.RawMessage(`{}`), nil
			}
			return json.Marshal(map[string]any{"pwd": f.pwd})
		case "format":
			if f.page <= 0 || len(f.content) <= f.page {
				return json.Marshal(map[string]any{"content": f.content, "total": len(f.content), "eof": true})
			}
			return json.Marshal(map[string]any{"content": f.content[:f.page], "id": 7, "total": len(f.content)})
		case "blob_read":
			off := int(p.Args["offset"].(float64))
			end := min(off+f.page, len(f.content))
			return json.Marshal(map[string]any{"id": 7, "data": f.content[off:end], "total": len(f.content), "eof": end == len(f.content)})
		}
	}
	return json.RawMessage(`{}`), nil
}

func (f *sessFake) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		m, rest, _ := strings.Cut(c, " ")
		if m == "block.method" {
			var p struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal([]byte(rest), &p)
			m += ":" + p.Method
		}
		out = append(out, m)
	}
	return out
}

// newBlockOptions returns the options of the session.new_block call.
func (f *sessFake) newBlock(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if rest, ok := strings.CutPrefix(c, "session.new_block "); ok {
			var p map[string]any
			if err := json.Unmarshal([]byte(rest), &p); err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	t.Fatal("no session.new_block call")
	return nil
}

func commandOf(p map[string]any) []string {
	var out []string
	for _, a := range p["options"].(map[string]any)["command"].([]any) {
		out = append(out, a.(string))
	}
	return out
}

// covers: LUA-EXEC-003, LUA-EXEC-004, LUA-EXEC-005
func TestExecSessionRun(t *testing.T) {
	f := &sessFake{exitAfter: 2, exitCode: 3, content: "on/off\nrow 2"}
	r := runScriptT(t, `return rex.exec.session({"git", "log"}, { env = { B = "2", A = false } })`,
		ScriptOptions{Caller: f, SessionID: "session:1", BlockID: "block:me"})
	if got := resultJSON(r.res); got != `{"code":3,"ok":false,"output":"on/off\nrow 2","timed_out":false,"truncated":false}` {
		t.Fatalf("result %s (%v)", got, r.res.Err)
	}
	nb := f.newBlock(t)
	if nb["session_id"] != "session:1" || nb["flavor"] != "com.superlogical.terminal.shell" || nb["label"] != "exec.session" {
		t.Errorf("new_block %v", nb)
	}
	opts := nb["options"].(map[string]any)
	if !reflect.DeepEqual(opts["exit"], map[string]any{"on_completion": false}) || opts["interactive"] != nil || opts["cwd"] != nil || opts["ephemeral"] != true {
		t.Errorf("options %v", opts)
	}
	want := []string{"/bin/sh", "-c", sessionExecScript, "nemo-exec", "PAGER=cat", "GIT_PAGER=cat", "-A", "B=2", "--", "git", "log"}
	if got := commandOf(nb); !reflect.DeepEqual(got, want) {
		t.Errorf("command\n got  %q\n want %q", got, want)
	}
	wantM := []string{"session.new_block", "block.method:process", "block.method:process", "block.method:process", "block.method:format", "block.close"}
	if got := f.methods(); !reflect.DeepEqual(got, wantM) {
		t.Errorf("calls %q", got)
	}
	if !strings.Contains(f.calls[len(f.calls)-2], `"args":{"format":"text","max_bytes":983040,"trim":true,"unwrap":true}`) {
		t.Errorf("format call %s", f.calls[len(f.calls)-2])
	}
	if f.calls[len(f.calls)-1] != `block.close {"block_id":"block:hidden","session_id":"session:1"}` {
		t.Errorf("close %s", f.calls[len(f.calls)-1])
	}

	// env that sets PAGER keeps it; interactive and cwd go to the terminal.
	f = &sessFake{content: "x"}
	r = runScriptT(t, `return rex.exec.session({"less"}, { env = { PAGER = "more", GIT_PAGER = false }, interactive = true, cwd = "/tmp", block = "block:other" })`,
		ScriptOptions{Caller: f, SessionID: "session:1"})
	if got := resultJSON(r.res); got != `{"code":0,"ok":true,"output":"x","timed_out":false,"truncated":false}` {
		t.Fatalf("result %s (%v)", got, r.res.Err)
	}
	nb = f.newBlock(t)
	opts = nb["options"].(map[string]any)
	if opts["interactive"] != true || opts["cwd"] != "/tmp" {
		t.Errorf("options %v", opts)
	}
	if got := commandOf(nb)[4:]; !reflect.DeepEqual(got, []string{"-GIT_PAGER", "PAGER=more", "--", "less"}) {
		t.Errorf("command tail %q", got)
	}
	if got := f.methods(); got[0] != "session.new_block" {
		t.Errorf("cwd wins over block, so no pwd lookup: %q", got)
	}
}

// covers: LUA-EXEC-004
func TestExecSessionBlockDir(t *testing.T) {
	for _, c := range []struct {
		pwd, fg, want string
	}{
		{"file://host/Users/me/my%20dir", "/fg", "/Users/me/my dir"},
		{"/plain/path", "/fg", "/plain/path"},
		{"", "/fg", "/fg"},
		{"not a path", "", "/child"},
	} {
		f := &sessFake{pwd: c.pwd, fgCwd: c.fg}
		r := runScriptT(t, `return rex.exec.session({"pwd"}, { block = rex.block("block:01a28394-bc4d-7595-bcd8-4b635317c510") }).ok`,
			ScriptOptions{Caller: f, SessionID: "session:1"})
		if resultJSON(r.res) != "true" {
			t.Fatalf("%+v: %s %v", c, resultJSON(r.res), r.res.Err)
		}
		if got := f.newBlock(t)["options"].(map[string]any)["cwd"]; got != c.want {
			t.Errorf("%+v: cwd %v", c, got)
		}
		for _, call := range f.calls {
			if strings.HasPrefix(call, "block.method") && strings.Contains(call, `"method":"pwd"`) &&
				!strings.Contains(call, `"block_id":"block:01a28394-bc4d-7595-bcd8-4b635317c510"`) {
				t.Errorf("pwd asked of the wrong block: %s", call)
			}
		}
	}
	// A block that cannot be asked means the command never ran.
	f := &sessFake{}
	r := runScriptT(t, `local r, e = rex.exec.session({"pwd"}, { block = "block:x" }) return { r == nil, e }`,
		ScriptOptions{Caller: &errOn{sessFake: f, method: "block.method", err: errors.New("block block:x not found")}, SessionID: "session:1"})
	if got := resultJSON(r.res); got != `[true,"rex.exec.session: block block:x not found"]` {
		t.Errorf("missing block: %s", got)
	}
}

// errOn fails every call of one method.
type errOn struct {
	*sessFake
	method string
	err    error
}

func (e *errOn) Call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if method == e.method {
		return nil, e.err
	}
	return e.sessFake.Call(ctx, method, payload)
}

// covers: LUA-EXEC-003, LUA-EXEC-004
func TestExecSessionTimeoutAndSize(t *testing.T) {
	f := &sessFake{exitAfter: -1, content: "partial"}
	start := time.Now()
	r := runScriptT(t, `return rex.exec.session({"sleep", "100"}, { timeout = 0.2 })`, ScriptOptions{Caller: f, SessionID: "session:1"})
	if got := resultJSON(r.res); got != `{"code":-1,"ok":false,"output":"partial","timed_out":true,"truncated":false}` {
		t.Fatalf("timeout: %s (%v)", got, r.res.Err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 3*time.Second {
		t.Errorf("timeout took %v", d)
	}
	if m := f.methods(); m[len(m)-1] != "block.close" {
		t.Errorf("not closed: %q", m)
	}

	// Paged output is read to the end; max_bytes cuts it, never inside a
	// character.
	long := strings.Repeat("abcdefghij", 5) + "é" + "tail"
	f = &sessFake{content: long, page: 16}
	r = runScriptT(t, `local a = rex.exec.session({"x"}) local b = rex.exec.session({"x"}, { max_bytes = 51 }) local c = rex.exec.session({"x"}, { max_bytes = 20 })
return { a = a.output, at = a.truncated, b = b.output, bt = b.truncated, c = c.output }`, ScriptOptions{Caller: f, SessionID: "session:1"})
	want, _ := MarshalJSON(map[string]any{"a": long, "at": false, "b": long[:50], "bt": true, "c": long[:20]}, false)
	if got := resultJSON(r.res); got != string(want) {
		t.Errorf("paging:\n got  %s\n want %s", got, want)
	}
}

// covers: LUA-EXEC-006
func TestExecSessionFailures(t *testing.T) {
	r := runScriptT(t, `local r, e = rex.exec.session({"ls"}) return { r == nil, e }`, ScriptOptions{Caller: &sessFake{}})
	if got := resultJSON(r.res); got != `[true,"rex.exec.session: there is no session to run the command in"]` {
		t.Errorf("no session: %s", got)
	}
	f := &sessFake{newErr: errors.New(`stream response "control-1" failed: session session:1 not found (status=404 code=session_not_found)`)}
	r = runScriptT(t, `local r, e = rex.exec.session({"ls"}) return { r == nil, e }`, ScriptOptions{Caller: f, SessionID: "session:1"})
	if got := resultJSON(r.res); !strings.HasPrefix(got, `[true,"rex.exec.session: stream response`) {
		t.Errorf("new_block failure: %s", got)
	}
	for src, msg := range map[string]string{
		`rex.exec.session({})`:                                "argv is empty",
		`rex.exec.session("ls")`:                              "expected an argv table",
		`rex.exec.session({"ls"}, { env = { ["A-B"] = 1 } })`: `"A-B" is not a valid environment variable name`,
	} {
		r := runScriptT(t, src, ScriptOptions{Caller: &sessFake{}, SessionID: "session:1"})
		if r.res.Err == nil || !strings.Contains(r.res.Err.Error(), msg) {
			t.Errorf("%s: %v", src, r.res.Err)
		}
	}

	// In a config: a warning while it loads, a run in an action.
	c := load(t, `local r, e = rex.exec.session({"true"})
rex.action{ name = "x", title = "X", run = function(ctx) local r, e = rex.exec.session({"echo", "hi"}) return r and r.output or e end }`)
	wantDiags(t, c.Diagnostics, "warning init.lua:1: rex.exec.session: the configuration file cannot run a command in a session while it loads")
	f = &sessFake{content: "hi"}
	res, err := c.RunAction(context.Background(), RunRequest{Name: "x", Caller: f, Ctx: ActionContext{SessionID: "session:9"}})
	if err != nil || res.Result != "hi" {
		t.Errorf("action: %v %+v", err, res)
	}
	if nb := f.newBlock(t); nb["session_id"] != "session:9" {
		t.Errorf("action session %v", nb)
	}
	res, err = c.RunAction(context.Background(), RunRequest{Name: "x", Caller: &sessFake{}})
	if err != nil || res.Result != "rex.exec.session: there is no session to run the command in" {
		t.Errorf("action without a session: %v %+v", err, res)
	}
}

// covers: LUA-EXEC-006, LUA-ACTION-004, LUA-ACTION-005
func TestExecSessionInActions(t *testing.T) {
	path := writeConfig(t, map[string]string{"init.lua": `
rex.action{ name = "wait", title = "W", run = function() local r = rex.exec.session({"sleep", "1"}, { timeout = 30 }) return r.timed_out end }
rex.action{ name = "quick", title = "Q", run = function() return "done" end }
`})
	c := LoadConfig(path, LoadOptions{ActionTimeout: 700 * time.Millisecond})
	defer c.Close()
	f := &sessFake{exitAfter: -1}
	start := time.Now()
	slow := runAsync(c, start, RunRequest{Name: "wait", Caller: f, Ctx: ActionContext{SessionID: "session:1"}})
	time.Sleep(150 * time.Millisecond)
	quick := <-runAsync(c, start, RunRequest{Name: "quick"})
	if quick.err != nil || quick.res.Result != "done" || quick.at > 600*time.Millisecond {
		t.Errorf("quick ran while exec.session waited? %v %+v after %v", quick.err, quick.res, quick.at)
	}
	out := <-slow
	if out.err == nil || !strings.Contains(out.err.Error(), "took longer than") {
		t.Errorf("the time limit applies: %v %+v", out.err, out.res)
	}
	// The hidden terminal is closed once the action is stopped.
	deadline := time.Now().Add(3 * time.Second)
	for {
		m := f.methods()
		if len(m) > 0 && m[len(m)-1] == "block.close" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal not closed: %q", m)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// covers: LUA-EXEC-006
func TestExecSessionInScripts(t *testing.T) {
	// Output callbacks of rex.exec.start keep running while it waits.
	f := &sessFake{exitAfter: 15, content: "done"}
	r := runScriptT(t, `local seen = {}
local h = rex.exec.start({"sh", "-c", "echo chunk"}, { stdout = function(d) seen[#seen+1] = d end })
local r = rex.exec.session({"x"})
return { out = r.output, seen = table.concat(seen) }`, ScriptOptions{Caller: f, SessionID: "session:1"})
	if got := resultJSON(r.res); got != `{"out":"done","seen":"chunk\n"}` {
		t.Errorf("callbacks: %s (%v)", got, r.res.Err)
	}

	// An interrupted script closes the terminal on its way out.
	f = &sessFake{exitAfter: -1}
	s := NewScript(ScriptOptions{Caller: f, SessionID: "session:1", Events: make(chan clientcore.Event)})
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	res := s.Run(ctx, "-e", `rex.exec.session({"sleep", "100"}, { timeout = 60 })`)
	if res.Code != 130 {
		t.Errorf("interrupted: %+v", res)
	}
	if m := f.methods(); m[len(m)-1] != "block.close" {
		t.Errorf("not closed: %q", m)
	}
}
