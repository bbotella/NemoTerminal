// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// processExists reports whether pid names a process (a zombie counts).
func processExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// TestPTYCloseRace is a regression test: under -race it failed when a
// block is closed after the foreground poller ran.
//
// covers: TERM-CLOSE-001, TERM-PROCESS-002
func TestPTYCloseRace(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("race", cmdBlock("/bin/sh", "-c", "sleep 30"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	time.Sleep(3 * procPollInterval) // let watchProcess poll
	c.call("block.close", map[string]any{"session_id": sid, "block_id": bid}, nil)
	time.Sleep(2 * procPollInterval)
}

// covers: TERM-WRITE-002, TERM-CLOSE-001, TREE-M-CLOSE-001
func TestWriteToNonReadingProgram(t *testing.T) {
	ts := startServer(t, nil)
	c1 := dial(t, ts)
	c2 := dial(t, ts)
	// The program ignores SIGHUP and never reads; raw mode so that the
	// line discipline does not hold the input back for other reasons.
	cr := c1.createSession("stuck", cmdBlock("sh", "-c", "stty raw -echo; trap '' HUP; exec sleep 1000"))
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	pid := c1.childPID(sid, bid, "sleep")

	// list checks that another connection is answered promptly.
	list := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		start := time.Now()
		if err := c2.Call(ctx, "session.list", nil, nil); err != nil {
			t.Fatalf("session.list during %s: %v", what, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("session.list during %s took %v", what, d)
		}
	}

	type result struct {
		err error
		d   time.Duration
	}
	run := func(method string, payload any) <-chan result {
		ch := make(chan result, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			start := time.Now()
			err := c1.Call(ctx, method, payload, nil)
			ch <- result{err, time.Since(start)}
		}()
		return ch
	}

	data := strings.Repeat("0123456789abcdef", 200*1024/16)
	wr := run("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write", "args": map[string]any{"data": data}})
	var res result
wait:
	for {
		select {
		case res = <-wr:
			break wait
		case <-time.After(200 * time.Millisecond):
			list("a blocked write")
		}
	}
	var pe *proto.Error
	if !errors.As(res.err, &pe) || pe.Code != "block_unavailable" || pe.Status != 503 {
		t.Fatalf("write = %v, want block_unavailable", res.err)
	}
	if res.d > 6*time.Second {
		t.Errorf("write took %v, want about 5s", res.d)
	}
	if !strings.Contains(pe.Message, "not reading its input") {
		t.Errorf("write error message = %q", pe.Message)
	}

	// Destroy must still work: SIGHUP is ignored, so SIGKILL ends it ~1s later.
	ds := run("session.destroy", map[string]any{"session_id": sid})
	deadline := time.After(3500 * time.Millisecond)
destroy:
	for {
		select {
		case res = <-ds:
			break destroy
		case <-deadline:
			t.Fatal("session.destroy did not return within 3.5s")
		case <-time.After(200 * time.Millisecond):
			list("destroy")
		}
	}
	if res.err != nil {
		t.Fatalf("destroy: %v", res.err)
	}
	if res.d > 3*time.Second+200*time.Millisecond {
		t.Errorf("destroy took %v, want at most 3s", res.d)
	}
	waitGone(t, pid, time.Second)
}

// covers: TERM-ENV-001, OSC7577-TOKEN-004, TERM-SPAWN-001, TERM-FORMAT-001, TERM-EXIT-001, TERM-PROCESS-001
func TestChildEnvironment(t *testing.T) {
	t.Setenv("REX_LEAK", "leaked")
	t.Setenv("NEMO_LEAK", "leaked")
	t.Setenv("TMUX", "/tmp/tmux-fake,1,0")
	ts := startServer(t, func(c *Config) { c.Restore = true })
	c := dial(t, ts)
	script := `printf 'T=%s\nRB=%s\nNB=%s\nRS=%s\nSV=%s\nTERM=%s\nCT=%s\nFOO=%s\nLEAK=%s%s%s\nPWD=%s\nEND\n' ` +
		`"$OSC7577_TOKEN" "$REX_BLOCK" "$NEMO_BLOCK" "$REX_SESSION" "$REX_SERVER" "$TERM" "$COLORTERM" "$FOO" "$REX_LEAK" "$NEMO_LEAK" "$TMUX" "$(pwd -P)"`
	blk := func() *layout {
		return &layout{Block: &blockSpec{Options: map[string]any{
			"command": []string{"/bin/sh", "-c", script},
			"env": map[string]string{
				"OSC7577_TOKEN": "evil-token", "REX_BLOCK": "evil-block", "NEMO_BLOCK": "evil-block",
				"REX_SESSION": "evil-session", "REX_SERVER": "unix:///evil", "FOO": "bar",
			},
			"cwd":  "/tmp",
			"exit": map[string]any{"on_completion": false},
		}}}
	}
	cr := c.createSession("env", &layout{Split: &splitSpec{Direction: "horizontal", Before: blk(), After: blk()}})
	sid := cr.SessionID
	ids := cr.InitialWindows[0].BlockIDs
	tokens := map[string]bool{}
	for _, bid := range ids {
		var text string
		deadline := time.Now().Add(5 * time.Second)
		for {
			text = c.capture(sid, bid)
			if strings.Contains(text, "END") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("program output never appeared: %q", text)
			}
			time.Sleep(50 * time.Millisecond)
		}
		vals := map[string]string{}
		for _, line := range strings.Split(text, "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				vals[k] = v
			}
		}
		check := func(k, want string) {
			if vals[k] != want {
				t.Errorf("block %s: %s = %q, want %q", bid, k, vals[k], want)
			}
		}
		check("RB", bid)
		check("NB", bid)
		check("RS", sid)
		check("SV", ts.ep.String())
		check("TERM", "xterm-256color")
		check("CT", "truecolor")
		check("FOO", "bar")
		check("LEAK", "")
		if tok := vals["T"]; tok == "" || tok == "evil-token" {
			t.Errorf("block %s: OSC7577_TOKEN = %q, want the pane's own token", bid, tok)
		} else if tokens[tok] {
			t.Errorf("two panes share OSC7577_TOKEN %q", tok)
		} else {
			tokens[tok] = true
		}
		if p := vals["PWD"]; p != "/tmp" && p != "/private/tmp" {
			t.Errorf("block %s: cwd = %q, want /tmp", bid, p)
		}
	}

	// Kept open after the program exited, with its exit recorded.
	deadline := time.Now().Add(3 * time.Second)
	for {
		p := c.process(sid, ids[0])
		if p.LastExit != nil {
			if p.LastExit.ExitCode != 0 || p.Child != nil {
				t.Errorf("process after exit = %+v child=%v", p.LastExit, p.Child)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("last_exit never set")
		}
		time.Sleep(50 * time.Millisecond)
	}
	var lb struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	c.call("session.list_blocks", map[string]any{"session_id": sid}, &lb)
	if len(lb.Blocks) != 2 {
		t.Errorf("blocks after exit with on_completion=false = %d, want 2", len(lb.Blocks))
	}
}

// covers: TERM-SPAWN-001, TERM-PROCESS-001
func TestDefaultShellAndHome(t *testing.T) {
	ts := startServer(t, nil)
	c := dial(t, ts)
	cr := c.createSession("sh", &layout{Block: &blockSpec{}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	var p struct {
		Child *ProcInfo `json:"child"`
		Home  string    `json:"home"`
	}
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "process"}, &p)
	if p.Child == nil || p.Child.Argv0 != "-sh" {
		t.Errorf("child = %+v, want a login /bin/sh (argv0 -sh)", p.Child)
	}
	home, _ := syscallGetenv("HOME")
	if p.Home != home {
		t.Errorf("home = %q, want %q", p.Home, home)
	}
	c.call("session.destroy", map[string]any{"session_id": sid}, nil)
}

func syscallGetenv(k string) (string, bool) { return syscall.Getenv(k) }

// covers: OSC7577-TOKEN-006
func TestNoTokenWithoutRestore(t *testing.T) {
	ts := startServer(t, nil) // restore off
	c := dial(t, ts)
	cr := c.createSession("tok", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", `printf 'T=[%s]\nEND\n' "${OSC7577_TOKEN-unset}"`},
		"env":     map[string]string{"OSC7577_TOKEN": "inherited"},
		"exit":    map[string]any{"on_completion": false},
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	deadline := time.Now().Add(5 * time.Second)
	for {
		text := c.capture(sid, bid)
		if strings.Contains(text, "END") {
			if !strings.Contains(text, "T=[unset]") {
				t.Fatalf("pane environment has a token without restore: %q", text)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no output: %q", text)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestPaneTerm checks that panes get the TERM the server was started with,
// that a client cannot replace it, and that the terminal-type override
// variables reach panes while other REX_*/NEMO_* variables do not.
//
// covers: TERM-ENV-001, TI-PICK-003
func TestPaneTerm(t *testing.T) {
	t.Setenv("REX_TERM", "auto")
	t.Setenv("NEMO_TERM", "auto")
	t.Setenv("REX_OTHER", "leaked")
	ts := startServer(t, func(c *Config) { c.Term = "xterm-rex" })
	c := dial(t, ts)
	script := `printf 'TERM=%s\nCT=%s\nRT=%s\nNT=%s\nO=%s\nEND\n' "$TERM" "$COLORTERM" "$REX_TERM" "$NEMO_TERM" "$REX_OTHER"`
	cr := c.createSession("term", &layout{Block: &blockSpec{Options: map[string]any{
		"command": []string{"/bin/sh", "-c", script},
		"env":     map[string]string{"TERM": "vt100"},
		"exit":    map[string]any{"on_completion": false},
	}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	var text string
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(text, "END") {
		if time.Now().After(deadline) {
			t.Fatalf("program output never appeared: %q", text)
		}
		time.Sleep(50 * time.Millisecond)
		text = c.capture(sid, bid)
	}
	for _, want := range []string{"TERM=xterm-rex", "CT=truecolor", "RT=auto", "NT=auto", "O=\n"} {
		if !strings.Contains(text+"\n", want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}
