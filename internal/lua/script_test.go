// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
)

type scriptRun struct {
	res    ScriptResult
	stdout string
	stderr string
	calls  []string
}

func runScriptT(t *testing.T, src string, opts ScriptOptions, events ...string) scriptRun {
	t.Helper()
	fc, ok := opts.Caller.(*fakeCaller)
	if opts.Caller == nil {
		fc = &fakeCaller{answers: map[string]string{}, errs: map[string]error{}}
		opts.Caller = fc
	}
	ch := make(chan clientcore.Event, 64)
	for i, e := range events {
		ch <- clientcore.Event{Seq: int64(i + 1), Payload: json.RawMessage(e)}
	}
	if opts.Events == nil {
		opts.Events = ch
	}
	var out, errb bytes.Buffer
	opts.Stdout, opts.Stderr = &out, &errb
	s := NewScript(opts)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res := s.Run(ctx, "-e", src)
	r := scriptRun{res: res, stdout: out.String(), stderr: errb.String()}
	if ok || fc != nil {
		r.calls = fc.calls
	}
	return r
}

func resultJSON(r ScriptResult) string {
	if !r.HasValue {
		return "<none>"
	}
	b, _ := MarshalJSON(r.Value, false)
	return string(b)
}

// covers: LUA-SCRIPT-001, LUA-SCRIPT-002, LUA-SEC-001
func TestScriptBasics(t *testing.T) {
	r := runScriptT(t, `print("hello", rex.args.n, type(rex.args.n), rex.block_id, rex.session_id)
assert(nemo == rex)
assert(not pcall(io.popen, "ls"))
assert(not pcall(os.execute, "ls"))
rex.bind("cmd+k", "x") -- no effect in scripts
return { a = 1, t = { 1, 2, "x" } }`, ScriptOptions{Args: map[string]any{"n": json.Number("2")}})
	if r.res.Err != nil || r.stdout != "hello\t2\tnumber\tnil\tnil\n" || resultJSON(r.res) != `{"a":1,"t":[1,2,"x"]}` {
		t.Errorf("basics: %+v %q %s", r.res, r.stdout, resultJSON(r.res))
	}
	for _, c := range []struct {
		src  string
		code int
		err  string
	}{
		{`error("bad")`, 1, "-e:1: bad"},
		{`error("bad", 0)`, 1, "bad"},
		{`x(`, 1, "-e at EOF:   syntax error"},
		{`rex.stop(4)`, 4, ""},
		{`pcall(rex.stop, 3) return 1`, 3, ""},
		{`return function() end`, 1, "the script's result cannot be printed: cannot encode a function as JSON"},
	} {
		r := runScriptT(t, c.src, ScriptOptions{})
		got := ""
		if r.res.Err != nil {
			got = r.res.Err.Error()
		}
		if r.res.Code != c.code || got != c.err || (c.code != 0 && r.res.HasValue) {
			t.Errorf("%s: code %d err %q, want %d %q", c.src, r.res.Code, got, c.code, c.err)
		}
	}
	r = runScriptT(t, `return rex.client_id .. " " .. rex.block_id .. " " .. rex.session_id`, ScriptOptions{SessionID: "session:1", BlockID: "block:2", ClientID: "client:3"})
	if resultJSON(r.res) != `"client:3 block:2 session:1"` {
		t.Errorf("ids: %s", resultJSON(r.res))
	}
}

// covers: LUA-CALL-001, LUA-CALL-002
func TestScriptCalls(t *testing.T) {
	fc := &fakeCaller{answers: map[string]string{"session.list": `{"sessions":[]}`, "session.view": `{"label":"work"}`},
		errs: map[string]error{"nope.x": errors.New(`stream response "control-1" failed: netapi: no handler (status=404 code=method_not_found)`)}}
	r := runScriptT(t, `local l = rex.call("session.list")
local v = rex.session.view{}
local v2 = rex.session.view{ session_id = "session:other" }
rex.block.call("com.superlogical.terminal", "title")
rex.client.inspect{}
local n, e = rex.call("nope.x")
return { l = l, v = v.label, e = e, n = n == nil }`, ScriptOptions{Caller: fc, SessionID: "session:1", BlockID: "block:2", ClientID: "client:3"})
	if resultJSON(r.res) != `{"e":"stream response \"control-1\" failed: netapi: no handler (status=404 code=method_not_found)","l":{"sessions":{}},"n":true,"v":"work"}` {
		t.Errorf("result: %s %v", resultJSON(r.res), r.res.Err)
	}
	want := []string{
		`session.list null`,
		`session.view {"session_id":"session:1"}`,
		`session.view {"session_id":"session:other"}`,
		`com.superlogical.terminal.title {"args":{},"block_id":"block:2","session_id":"session:1"}`,
		`client.inspect {"client_id":"client:3"}`,
		`nope.x null`,
	}
	if strings.Join(fc.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(fc.calls, "\n"), strings.Join(want, "\n"))
	}
}

// covers: LUA-LAYOUT-001, LUA-JSON-001
func TestLayoutAndJSON(t *testing.T) {
	r := runScriptT(t, `return rex.layout.horizontal(0.3, rex.layout.block{flavor="x"}, rex.layout.vertical(0.5, rex.layout.block{}, rex.layout.block{options={command={"htop"}}}))`, ScriptOptions{})
	if resultJSON(r.res) != `{"split":{"after":{"split":{"after":{"block":{"options":{"command":["htop"]}}},"before":{"block":{}},"direction":"vertical","ratio":0.5}},"before":{"block":{"flavor":"x"}},"direction":"horizontal","ratio":0.3}}` {
		t.Errorf("layout: %s", resultJSON(r.res))
	}
	r = runScriptT(t, `local t = rex.json.decode('{"z":[1,null,2],"n":null,"o":{}}')
return { enc = rex.json.encode({ b = true, a = { 1, 2 }, e = {}, s = { [2] = "x" }, f = 1.5 }), z = t.z, n = t.n == nil, ind = rex.json.encode({a=1}, {indent=true}) }`, ScriptOptions{})
	want := `{"enc":"{\"a\":[1,2],\"b\":true,\"e\":{},\"f\":1.5,\"s\":{\"2\":\"x\"}}","ind":"{\n  \"a\": 1\n}","n":true,"z":[1,2]}`
	if resultJSON(r.res) != want {
		t.Errorf("json:\n%s\nwant\n%s", resultJSON(r.res), want)
	}
}

func sessionEvent(sid, typ, payload string) string {
	return fmt.Sprintf(`{"type":"session_event","payload":{"session_id":%q,"event":{"type":%q,"payload":%s}}}`, sid, typ, payload)
}

func blockEvent(sid, bid, name, payload string) string {
	return sessionEvent(sid, "block_event", fmt.Sprintf(`{"block_id":%q,"creator_name":"com.superlogical.terminal","name":%q,"payload":%s}`, bid, name, payload))
}

// covers: LUA-EVT-001, LUA-EVT-002, LUA-WAIT-001
func TestEventsAndWait(t *testing.T) {
	r := runScriptT(t, `
rex.on("window_created", function(ctx, ev) print("on", rex.json.encode(ctx), rex.json.encode(ev)) end)
rex.on("terminal.child_exited", function(ctx, ev) print("exit", rex.json.encode(ctx), rex.json.encode(ev)); rex.stop(0) end)
local ev, ctx = rex.wait("block_created", nil, 5)
print("wait", rex.json.encode(ev), rex.json.encode(ctx))
local ev2 = rex.wait("session_view_changed", function(ev, ctx) return ev.revision == 3 end, 5)
print("wait2", ev2.revision)
local ev3, why = rex.wait("never", { x = 1 }, 0.05)
print("wait3", ev3, why)
`, ScriptOptions{SessionID: "s:1", SessionLabel: "build"},
		sessionEvent("s:other", "block_created", `{"block_id":"b:0"}`),
		sessionEvent("s:1", "block_created", `{"block_id":"b:1"}`),
		sessionEvent("s:1", "window_created", `{"window_id":"w:1","label":"W"}`),
		sessionEvent("s:1", "session_view_changed", `{"revision":2}`),
		sessionEvent("s:1", "session_view_changed", `{"revision":3}`),
		blockEvent("s:1", "b:1", "child_exited", `{"exit_code":3,"error":"exit status 3"}`),
	)
	want := `wait	{"block_id":"b:1","payload":{"block_id":"b:1"},"session_id":"s:1","source":"session","type":"block_created"}	{"session_id":"s:1"}
wait2	3
wait3	nil	timeout
on	{"session_id":"s:1"}	{"label":"W","payload":{"label":"W","window_id":"w:1"},"session_id":"s:1","source":"session","type":"window_created","window_id":"w:1"}
exit	{"block_id":"b:1","session_id":"s:1"}	{"block_id":"b:1","creator_name":"com.superlogical.terminal","error":"exit status 3","exit_code":3,"name":"child_exited","payload":{"error":"exit status 3","exit_code":3},"session_id":"s:1","source":"session","type":"block_event"}
`
	if r.stdout != want || r.res.Code != 0 || r.res.Err != nil {
		t.Errorf("stdout:\n%s\nwant:\n%s\nres %+v", r.stdout, want, r.res)
	}
	if r.stderr != "listening: 2 handlers, session build; Ctrl-C to stop\n" {
		t.Errorf("stderr = %q", r.stderr)
	}
}

// covers: LUA-EVT-001, LUA-EVT-003
func TestHandlerScopeAndErrors(t *testing.T) {
	// Without a session the script hears every session and server events,
	// subscribing with session.attach_all.
	r := runScriptT(t, `rex.on("session_created", function(ctx, ev) print(ev.session.label, ev.source, next(ctx)) end)
rex.on("bell", function() error("boom") end)
rex.on("terminal.bell", function(_, ev) print("bell", ev.block_id) end)
rex.on("session_destroyed", function() rex.stop(7) end)`, ScriptOptions{},
		`{"type":"session_created","payload":{"session":{"session_id":"s:2","label":"tmpx"}}}`,
		blockEvent("s:2", "b:2", "bell", `{}`),
		`{"type":"session_destroyed","payload":{"session_id":"s:2"}}`,
	)
	if r.stdout != "tmpx\tserver\tnil\nbell\tb:2\n" || r.res.Code != 7 {
		t.Errorf("stdout %q code %d", r.stdout, r.res.Code)
	}
	if r.stderr != "listening: 4 handlers, every session; Ctrl-C to stop\n" {
		t.Errorf("stderr %q", r.stderr)
	}
	if len(r.calls) < 2 || r.calls[0] != `session.attach_all {"event_scope":"all"}` ||
		r.calls[1] != `session.attach {"session_id":"s:2"}` {
		t.Errorf("calls %q, want attach_all, then attach to the new session", r.calls)
	}
	// Handler errors are reported; --fail-fast stops at the first.
	r = runScriptT(t, `rex.on("block_created", function() error("hboom") end)
rex.after(0.2, function() rex.stop() end)`, ScriptOptions{SessionID: "s:1", FailFast: true},
		sessionEvent("s:1", "block_created", `{"block_id":"b:1"}`))
	if r.res.Code != 1 || !strings.Contains(r.stderr, "Error: -e:1: hboom") {
		t.Errorf("fail-fast: %+v %q", r.res, r.stderr)
	}
	// The script ends when its session is destroyed.
	r = runScriptT(t, `rex.on("block_created", function() end)`, ScriptOptions{SessionID: "s:1"},
		`{"type":"session_destroyed","payload":{"session_id":"s:1"}}`)
	if want := []string{`session.attach_all {"event_scope":"all"}`, `session.attach {"session_id":"s:1"}`}; !slices.Equal(r.calls, want) {
		t.Errorf("scoped calls %q, want %q", r.calls, want)
	}
	if r.res.Code != 0 || r.res.Err != nil {
		t.Errorf("destroyed: %+v", r.res)
	}
	// --for bounds listening.
	start := time.Now()
	r = runScriptT(t, `rex.on("x", function() end)`, ScriptOptions{SessionID: "s:1", For: 100 * time.Millisecond})
	if r.res.Code != 0 || time.Since(start) > 3*time.Second {
		t.Errorf("--for: %+v", r.res)
	}
	r = runScriptT(t, `rex.after(0, function() rex.on("x", function() end) end)`, ScriptOptions{})
	if !strings.Contains(r.stderr, "rex.on: handlers can only be added while the script's top level runs") {
		t.Errorf("late rex.on: %q", r.stderr)
	}
}

// covers: LUA-TIMER-001
func TestTimers(t *testing.T) {
	r := runScriptT(t, `local n = 0
local t = rex.every(0.02, function(ctx) n = n + 1; if n == 3 then print("ctx", ctx.origin, ctx.session_id); rex.stop(5) end end)
print(type(t), t:active())
rex.after(0.01, function(ctx) print("after", ctx.origin) end)
local c = rex.after(0.01, function() print("never") end)
c:cancel()
print(c:active())`, ScriptOptions{SessionID: "s:1"})
	if r.stdout != "userdata\ttrue\nfalse\nafter\ttimer\nctx\ttimer\ts:1\n" || r.res.Code != 5 {
		t.Errorf("stdout %q code %d", r.stdout, r.res.Code)
	}
	if r.stderr != "running: 2 timers; Ctrl-C to stop\n" {
		t.Errorf("stderr %q", r.stderr)
	}
	r = runScriptT(t, `rex.after(0.01, function() error("tboom") end)
rex.after(0.05, function() print("still") end)`, ScriptOptions{})
	if r.res.Code != 0 || r.stdout != "still\n" || !strings.Contains(r.stderr, "Error: -e:1: tboom") {
		t.Errorf("timer error: %+v %q %q", r.res, r.stdout, r.stderr)
	}
	r = runScriptT(t, `pcall(function() for i = 1, 2000 do rex.after(100, function() end) end end) print("after")`, ScriptOptions{})
	if r.res.Code != 1 || r.stdout != "" || r.res.Err == nil || !strings.Contains(r.res.Err.Error(), "1024") {
		t.Errorf("timer limit: %+v %q", r.res, r.stdout)
	}
}

// covers: LUA-EXEC-001, LUA-EXEC-002, LUA-EXEC-006
func TestExec(t *testing.T) {
	r := runScriptT(t, `local a = rex.exec({"sh","-c","echo hi; echo err >&2; exit 3"})
local b = rex.exec({"sh","-c","echo $FOO-$HOME; cat"}, { env = { FOO = "x", HOME = false }, stdin = "in", cwd = "/" })
local c = rex.exec({"sleep","5"}, { timeout = 0.1 })
local d, e = rex.exec({"/nonexistent/prog"})
local f = rex.exec{ "pwd" }
return { a = a, b = b.stdout, c = c, d = d == nil, e = e, f = f.ok }`, ScriptOptions{})
	want := `{"a":{"code":3,"ok":false,"stderr":"err\n","stdout":"hi\n"},"b":"x-\nin","c":{"code":-1,"ok":false,"signal":"SIGTERM","stderr":"","stdout":"","timed_out":true},"d":true,"e":"/nonexistent/prog: fork/exec /nonexistent/prog: no such file or directory","f":true}`
	if resultJSON(r.res) != want {
		t.Errorf("exec:\n%s\nwant\n%s (%v)", resultJSON(r.res), want, r.res.Err)
	}
	r = runScriptT(t, `local chunks = {}
local h = rex.exec.start({"cat"}, { stdin = true, stdout = function(d) chunks[#chunks+1] = d end })
assert(h.pid > 0 and h:running())
h:write("abc")
h:close_stdin()
local res = h:wait(5)
local s = rex.exec.start({"sleep","10"})
local none, why = s:wait(0.05)
s:kill()
local res2 = s:wait(5)
local x, xe = rex.exec.session({"ls"})
return { out = table.concat(chunks), code = res.code, why = why, sig = res2.signal, xe = xe }`, ScriptOptions{})
	want = `{"code":0,"out":"abc","sig":"SIGTERM","why":"timeout","xe":"rex.exec.session: there is no session to run the command in"}`
	if resultJSON(r.res) != want {
		t.Errorf("exec.start:\n%s\nwant\n%s (%v)", resultJSON(r.res), want, r.res.Err)
	}
}

// covers: LUA-DO-003, LUA-ACTION-003
func TestScriptActionsAndInvoke(t *testing.T) {
	fc := &fakeCaller{answers: map[string]string{"client.action": `{"result":{"x":1},"client_actions":[]}`}, errs: map[string]error{}}
	var out bytes.Buffer
	s := NewScript(ScriptOptions{Caller: fc, Events: make(chan clientcore.Event), Stdout: &out, SessionID: "s:1"})
	defer s.Close()
	res := s.Run(context.Background(), "t.lua", `rex.action{ name = "dev", title = "Dev", run = function(ctx, args) return { file = args.file, origin = ctx.origin, srv = rex.invoke("remote", { a = 1 }) } end }`)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	res = s.RunAction(context.Background(), "dev", map[string]any{"file": "app.log"})
	if resultJSON(res) != `{"file":"app.log","origin":"api","srv":{"x":1}}` {
		t.Errorf("action: %s %v", resultJSON(res), res.Err)
	}
	if len(fc.calls) != 1 || fc.calls[0] != `client.action {"action":"remote","args":{"a":1},"origin":"script","session_id":"s:1"}` {
		t.Errorf("calls %q", fc.calls)
	}
	if res := s.RunAction(context.Background(), "nope", nil); res.Err == nil {
		t.Error("unknown action ran")
	}
	r := runScriptT(t, `rex.client.queue("pane.zoom")`, ScriptOptions{})
	if r.res.Err == nil || !strings.Contains(r.res.Err.Error(), "no client is targeted") {
		t.Errorf("queue without client: %+v", r.res)
	}
	r = runScriptT(t, `rex.client.queue("pane.zoom", { a = 1 })`, ScriptOptions{ClientID: "client:9"})
	if r.res.Err != nil || r.calls[0] != `client.perform {"action":"pane.zoom","args":{"a":1},"client_id":"client:9"}` {
		t.Errorf("queue: %+v %q", r.res, r.calls)
	}
	r = runScriptT(t, `return { rex.ui.input{ title = "x" } }`, ScriptOptions{})
	if resultJSON(r.res) != `{"2":"unsupported"}` {
		t.Errorf("ui: %s", resultJSON(r.res))
	}
}

// covers: ARCH-BOUNDARY-001
func TestImportsStayOutOfServer(t *testing.T) {
	pkg, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range pkg.Imports {
		if strings.HasPrefix(imp, "github.com/bbotella/NemoTerminal/") &&
			imp != "github.com/bbotella/NemoTerminal/pkg/proto" && imp != "github.com/bbotella/NemoTerminal/pkg/clientcore" {
			t.Errorf("internal/lua imports %s; it may import only pkg/proto and pkg/clientcore", imp)
		}
	}
}
