// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// execSessionLua defines the actions these tests run.
const execSessionLua = `
rex.action{ name = "run", title = "Run", run = function(ctx, args)
  local opts = args.opts or {}
  if args.block then opts.block = rex.block(args.block) end
  local r, e = rex.exec.session(args.argv, opts)
  if r == nil then return { err = e } end
  return r
end }
rex.action{ name = "handle", title = "Handle", run = function(ctx, args)
  local b, e = rex.block(args.q, args.creator)
  if b == nil then return { err = e } end
  local w, we = b:write{ data = args.data or "" }
  local p, pe = b:pwd{}
  return { id = b.id, session_id = b.session_id, wrote = w ~= nil, we = we, pwd = p, pe = pe }
end }
`

// fakeHome makes a HOME whose login and interactive startup files, for sh,
// bash and zsh, print a message of the day and set variables, and a bin
// directory that only the login files put on PATH. The test's environment
// points HOME, ENV and ZDOTDIR at it, so no real startup file is read.
func fakeHome(t *testing.T, shell string) string {
	t.Helper()
	home := t.TempDir()
	login := `echo "MOTD: welcome to the test host"
export PATH="$HOME/bin:$PATH"
export FROM_PROFILE=profile OVERRIDE=profile DROPME=profile
`
	rc := `echo "RC: an interactive greeting"
export FROM_RC=rc
`
	files := map[string]string{
		".profile":      login,
		".zprofile":     login,
		".bash_profile": login + "case $- in *i*) . \"$HOME/.bashrc\" ;; esac\n",
		".bashrc":       rc,
		".zshrc":        rc,
		".shrc":         rc,
		"bin/tool": `#!/bin/sh
printf 'cwd=%s profile=%s rc=%s override=%s drop=%s pager=%s/%s\n' "$(pwd -P)" "$FROM_PROFILE" "${FROM_RC-}" "$OVERRIDE" "${DROPME-unset}" "$PAGER" "$GIT_PAGER"
`,
	}
	for name, src := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("SHELL", shell)
	t.Setenv("ENV", filepath.Join(home, ".shrc"))
	t.Setenv("ZDOTDIR", home)
	return home
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type execResult struct {
	Code      int    `json:"code"`
	Output    string `json:"output"`
	TimedOut  bool   `json:"timed_out"`
	Truncated bool   `json:"truncated"`
	OK        bool   `json:"ok"`
	Err       string `json:"err"`
}

func runAction(t *testing.T, c *evConn, sessionID, action string, args map[string]any, out any) {
	t.Helper()
	var reply struct {
		Result json.RawMessage `json:"result"`
	}
	c.call("client.action", map[string]any{"action": action, "session_id": sessionID, "args": args}, &reply)
	if err := json.Unmarshal(reply.Result, out); err != nil {
		t.Fatalf("%s: %v in %s", action, err, reply.Result)
	}
}

// covers: LUA-EXEC-003, LUA-EXEC-004, LUA-EXEC-005
func TestExecSessionShells(t *testing.T) {
	for _, shell := range []string{"/bin/sh", "/bin/bash", "/bin/zsh"} {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			if _, err := os.Stat(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			home := realPath(t, fakeHome(t, shell))
			ts, _ := startConfigServer(t, execSessionLua)
			c := dial(t, ts)
			sess := c.createSession("work", cmdBlock("sleep", "30"))
			sid := sess.SessionID

			// The login files run (PATH, variables), but what they print
			// is not part of the output.
			var r execResult
			runAction(t, c, sid, "run", map[string]any{"argv": []string{"tool"}}, &r)
			want := "cwd=" + home + " profile=profile rc= override=profile drop=profile pager=cat/cat"
			if r.Output != want || r.Code != 0 || !r.OK || r.TimedOut || r.Truncated {
				t.Errorf("login run: %+v\nwant output %q", r, want)
			}

			// env wins over the startup files; false removes a variable;
			// setting PAGER keeps it; cwd is where the command starts.
			dir := realPath(t, t.TempDir())
			runAction(t, c, sid, "run", map[string]any{"argv": []string{"tool"}, "opts": map[string]any{
				"cwd": dir, "env": map[string]any{"OVERRIDE": "lua", "DROPME": false, "PAGER": "less"}}}, &r)
			want = "cwd=" + dir + " profile=profile rc= override=lua drop=unset pager=less/cat"
			if r.Output != want || !r.OK {
				t.Errorf("env run: %+v\nwant output %q", r, want)
			}

			// interactive also reads the interactive files, whose output
			// is left out too.
			runAction(t, c, sid, "run", map[string]any{"argv": []string{"tool"}, "opts": map[string]any{"interactive": true}}, &r)
			want = "cwd=" + home + " profile=profile rc=rc override=profile drop=profile pager=cat/cat"
			if r.Output != want || !r.OK {
				t.Errorf("interactive run: %+v\nwant output %q", r, want)
			}

			// The exit status, standard error and several lines come back.
			runAction(t, c, sid, "run", map[string]any{"argv": []string{"sh", "-c", "echo one; echo two >&2; printf '\\033[31mred\\033[0m\\n'; exit 4"}}, &r)
			if r.Output != "one\ntwo\nred" || r.Code != 4 || r.OK {
				t.Errorf("status run: %+v", r)
			}
		})
	}
}

// covers: LUA-EXEC-004, LUA-BLOCK-001
func TestExecSessionBlockOption(t *testing.T) {
	fakeHome(t, "/bin/sh")
	ts, _ := startConfigServer(t, execSessionLua)
	c := dial(t, ts)
	dir := realPath(t, t.TempDir())
	sess := c.createSession("work", &layout{Block: &blockSpec{Label: "editor", Options: map[string]any{"command": []string{"sleep", "30"}, "cwd": dir}}})
	sid := sess.SessionID
	c.childPID(sid, sess.InitialWindows[0].BlockIDs[0], "sleep")
	var r execResult
	runAction(t, c, sid, "run", map[string]any{"argv": []string{"pwd", "-P"}, "block": "editor"}, &r)
	if r.Output != dir || !r.OK {
		t.Errorf("block dir: %+v, want %q", r, dir)
	}
	// cwd wins over block.
	other := realPath(t, t.TempDir())
	runAction(t, c, sid, "run", map[string]any{"argv": []string{"pwd", "-P"}, "block": "editor", "opts": map[string]any{"cwd": other}}, &r)
	if r.Output != other {
		t.Errorf("cwd and block: %+v, want %q", r, other)
	}
	// A pane that reported its directory (OSC 7) is believed.
	reported := realPath(t, t.TempDir())
	sess2 := c.createSession("osc", &layout{Block: &blockSpec{Label: "reporter", Options: map[string]any{
		"command": []string{"sh", "-c", "printf '\\033]7;file://localhost" + reported + "\\033\\\\'; sleep 30"}}}})
	for deadline := time.Now().Add(3 * time.Second); ; {
		var p map[string]any
		c.call("block.method", map[string]any{"session_id": sess2.SessionID, "block_id": sess2.InitialWindows[0].BlockIDs[0], "method": "pwd"}, &p)
		if p["pwd"] != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the directory report did not arrive")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runAction(t, c, sess2.SessionID, "run", map[string]any{"argv": []string{"pwd", "-P"}, "block": "reporter"}, &r)
	if r.Output != reported {
		t.Errorf("reported dir: %+v, want %q", r, reported)
	}
}

// covers: LUA-EXEC-006, TREE-DETACHED-001, TREE-DETACHED-003
func TestExecSessionHiddenTerminal(t *testing.T) {
	fakeHome(t, "/bin/sh")
	ts, _ := startConfigServer(t, execSessionLua)
	c := dial(t, ts)
	sess := c.createSession("work", cmdBlock("sleep", "30"))
	sid := sess.SessionID
	watcher := dial(t, ts)
	watcher.call("session.attach", map[string]any{"session_id": sid}, nil)
	var before struct {
		Revision int64 `json:"revision"`
	}
	c.call("session.view", map[string]any{"session_id": sid}, &before)

	var r execResult
	runAction(t, c, sid, "run", map[string]any{"argv": []string{"echo", "hi"}}, &r)
	if r.Output != "hi" || !r.OK {
		t.Fatalf("run: %+v", r)
	}
	evs := watcher.until(5*time.Second, isType("block_closed"))
	var hidden string
	for _, e := range evs {
		if e.Type == "block_created" {
			hidden = e.field("block_id")
		}
		if e.Type == "session_view_changed" {
			t.Errorf("the view changed: %s", e.Raw)
		}
	}
	got := types(evs)
	if hidden == "" || !subsequence(got, []string{"block_created", "block_event:child_exited", "block_closed"}) {
		t.Errorf("events %q", got)
	}
	var after struct {
		Revision int64 `json:"revision"`
	}
	c.call("session.view", map[string]any{"session_id": sid}, &after)
	if after.Revision != before.Revision {
		t.Errorf("revision %d → %d", before.Revision, after.Revision)
	}
	var blocks struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &blocks)
	if len(blocks.Blocks) != 1 || blocks.Blocks[0].BlockID == hidden {
		t.Errorf("blocks after the run: %+v", blocks)
	}

	// While it runs, the terminal is a detached block that lists show.
	done := make(chan execResult, 1)
	go func() {
		var reply struct {
			Result execResult `json:"result"`
		}
		_ = c.Call(t.Context(), "client.action", map[string]any{"action": "run", "session_id": sid,
			"args": map[string]any{"argv": []string{"sleep", "30"}, "opts": map[string]any{"timeout": 1}}}, &reply)
		done <- reply.Result
	}()
	var placement string
	deadline := time.Now().Add(3 * time.Second)
	for placement == "" && time.Now().Before(deadline) {
		var bl struct {
			Blocks []struct {
				Label     string `json:"label"`
				Placement string `json:"placement"`
			} `json:"blocks"`
		}
		watcher.call("session.list_blocks", map[string]any{"session_id": sid}, &bl)
		for _, b := range bl.Blocks {
			if b.Label == "exec.session" {
				placement = b.Placement
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if placement != "detached" {
		t.Errorf("hidden terminal placement %q", placement)
	}
	// The server knows it as ephemeral, so snapshots leave it out.
	ts.srv.mu.Lock()
	for _, sess := range ts.srv.sessions {
		for _, b := range sess.Detached {
			if b.Label == "exec.session" && !b.ephemeral {
				t.Errorf("hidden terminal %s is not marked ephemeral", b.ID)
			}
		}
	}
	ts.srv.mu.Unlock()
	select {
	case r := <-done:
		if !r.TimedOut || r.Code != -1 || r.OK {
			t.Errorf("timeout run: %+v", r)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the timed-out run did not return")
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &blocks)
	if len(blocks.Blocks) != 1 {
		t.Errorf("the timed-out terminal stayed: %+v", blocks)
	}
}

// covers: LUA-EXEC-006
func TestExecSessionClosedUnderIt(t *testing.T) {
	fakeHome(t, "/bin/sh")
	ts, _ := startConfigServer(t, execSessionLua)
	c := dial(t, ts)
	sess := c.createSession("work", cmdBlock("sleep", "30"))
	sid := sess.SessionID
	other := dial(t, ts)
	other.attach(sid)
	done := make(chan execResult, 1)
	go func() {
		var reply struct {
			Result execResult `json:"result"`
		}
		_ = c.Call(t.Context(), "client.action", map[string]any{"action": "run", "session_id": sid,
			"args": map[string]any{"argv": []string{"sleep", "30"}}}, &reply)
		done <- reply.Result
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var bl struct {
			Blocks []struct {
				BlockID string `json:"block_id"`
				Label   string `json:"label"`
			} `json:"blocks"`
		}
		other.call("session.list_blocks", map[string]any{"session_id": sid}, &bl)
		i := slices.IndexFunc(bl.Blocks, func(b struct {
			BlockID string `json:"block_id"`
			Label   string `json:"label"`
		}) bool {
			return b.Label == "exec.session"
		})
		if i >= 0 {
			other.call("block.close", map[string]any{"session_id": sid, "block_id": bl.Blocks[i].BlockID}, nil)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no hidden terminal appeared")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case r := <-done:
		if r.Code != -1 || r.OK || r.TimedOut || r.Err != "" {
			t.Errorf("closed under it: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not end when its terminal was closed")
	}
}

// covers: LUA-CALL-003
func TestCreatorMethods(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	sess := c.createSession("work", cmdBlock("sleep", "30"))
	sid, bid := sess.SessionID, sess.InitialWindows[0].BlockIDs[0]
	var size map[string]any
	c.call("com.superlogical.terminal.size", map[string]any{"session_id": sid, "block_id": bid}, &size)
	if size["columns"] != float64(80) {
		t.Errorf("size %v", size)
	}
	var pwd map[string]any
	c.call("com.superlogical.terminal.pwd", map[string]any{"session_id": sid, "block_id": bid, "args": map[string]any{}}, &pwd)
	if len(pwd) != 0 {
		t.Errorf("pwd %v", pwd)
	}
	for _, tc := range []struct {
		method  string
		payload map[string]any
		code    string
		msg     string
	}{
		{"com.superlogical.terminal.pwd", map[string]any{"session_id": sid}, "bad_request", "block_id is required"},
		{"com.superlogical.terminal.nosuch", map[string]any{"session_id": sid, "block_id": bid}, "method_not_found", `method not found: "nosuch"`},
		{"com.superlogical.fs.upload_begin", map[string]any{"session_id": sid, "block_id": bid}, "conflict",
			"com.superlogical.fs.upload_begin is for com.superlogical.fs blocks, but block " + bid + " is a com.superlogical.terminal block"},
		{"com.superlogical.nosuch.pwd", map[string]any{"session_id": sid, "block_id": bid}, "method_not_found", `netapi: no handler for method "com.superlogical.nosuch.pwd"`},
		{"com.superlogical.terminal.write", map[string]any{"session_id": sid, "block_id": bid, "args": map[string]any{"data": 5}}, "bad_request", ""},
	} {
		pe := c.callErr(tc.method, tc.payload)
		if pe.Code != tc.code || tc.msg != "" && pe.Message != tc.msg {
			t.Errorf("%s %v: got %s %q, want %s %q", tc.method, tc.payload, pe.Code, pe.Message, tc.code, tc.msg)
		}
	}
}

// covers: LUA-BLOCK-001, LUA-BLOCK-002
func TestBlockHandleOnServer(t *testing.T) {
	fakeHome(t, "/bin/sh")
	ts, _ := startConfigServer(t, execSessionLua)
	c := dial(t, ts)
	sess := c.createSession("work", &layout{Block: &blockSpec{Label: "tests", Options: map[string]any{"command": []string{"cat"}}}})
	sid, bid := sess.SessionID, sess.InitialWindows[0].BlockIDs[0]
	var out struct {
		ID        string         `json:"id"`
		SessionID string         `json:"session_id"`
		Wrote     bool           `json:"wrote"`
		We        string         `json:"we"`
		Pwd       map[string]any `json:"pwd"`
		Pe        string         `json:"pe"`
		Err       string         `json:"err"`
	}
	runAction(t, c, sid, "handle", map[string]any{"q": "tests", "data": "typed\n"}, &out)
	if out.ID != bid || out.SessionID != sid || !out.Wrote || out.Pwd == nil {
		t.Errorf("handle: %+v", out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(c.capture(sid, bid), "typed") {
		if time.Now().After(deadline) {
			t.Fatalf("write did not arrive: %q", c.capture(sid, bid))
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A typed handle on the wrong kind of block fails every call.
	runAction(t, c, sid, "handle", map[string]any{"q": "tests", "creator": "com.superlogical.fs"}, &out)
	if out.Wrote || out.We == "" || out.Pe == "" {
		t.Errorf("typed handle: %+v", out)
	}
	runAction(t, c, sid, "handle", map[string]any{"q": "nope"}, &out)
	if !strings.HasPrefix(out.Err, `block target "nope" not found`) {
		t.Errorf("not found: %+v", out)
	}
}

// rex.exec.session runs its command whatever the login shell is: shells
// that are not POSIX are not handed the command (TERM-SHELL-001).
//
// covers: LUA-EXEC-003, TERM-SHELL-001
func TestExecSessionNonPOSIXShell(t *testing.T) {
	dir, log := fakeShells(t)
	shells := []string{filepath.Join(dir, "csh"), filepath.Join(dir, "fish")}
	if _, err := os.Stat("/bin/tcsh"); err == nil {
		shells = append(shells, "/bin/tcsh")
	}
	for _, shell := range shells {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			fakeHome(t, shell)
			ts, _ := startConfigServer(t, execSessionLua)
			c := dial(t, ts)
			sid := c.createSession("work", cmdBlock("sleep", "30")).SessionID
			for _, interactive := range []bool{false, true} {
				var r execResult
				runAction(t, c, sid, "run", map[string]any{"argv": []string{"sh", "-c", `echo "one $PAGER ${GONE-unset}"; echo two >&2; exit 4`},
					"opts": map[string]any{"interactive": interactive, "env": map[string]any{"GONE": false}}}, &r)
				if r.Output != "one cat unset\ntwo" || r.Code != 4 || r.OK || r.TimedOut {
					t.Errorf("interactive=%v: %+v", interactive, r)
				}
			}
			if b, _ := os.ReadFile(log); strings.Contains(string(b), "/csh ") {
				t.Errorf("csh was given the command: %s", b)
			}
		})
	}
}
