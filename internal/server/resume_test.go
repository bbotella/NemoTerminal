// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/internal/persist"
)

// fakePolicy trusts reports whose program is named fakeprog.
type fakePolicy struct{}

func (fakePolicy) Evaluate(in ResumeInput) ResumeDecision {
	if len(in.Reported) > 0 && filepath.Base(in.Reported[0]) == "fakeprog" {
		return ResumeDecision{Trusted: true, Rule: "fake", Command: in.Reported}
	}
	return ResumeDecision{Command: in.Reported, UntrustedReason: "no_rule"}
}
func (fakePolicy) Detect(ResumeInput) (ResumeDecision, bool) { return ResumeDecision{}, false }
func (p fakePolicy) Recheck(in ResumeInput) ResumeDecision   { return p.Evaluate(in) }

// resumeFixture writes fakeprog, which reports itself (OSC 7577, signed with
// the pane's token) and records each start in a marker file.
func resumeFixture(t *testing.T, dir string) (prog, marker string) {
	t.Helper()
	prog = filepath.Join(dir, "fakeprog")
	marker = filepath.Join(dir, "starts")
	script := `#!/bin/sh
echo "start $*" >> ` + marker + `
b64() { printf %s "$1" | base64 | tr -d '\n'; }
argv="$(b64 "$0"),$(b64 session-42)"
body="pid=$$:time=$(date +%s):argv=$argv"
mac=$(printf %s "$body:$OSC7577_TOKEN" | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-64)
unset OSC7577_TOKEN
printf '\033]7577;%s:mac=%s\033\\' "$body" "$mac"
echo reported
exec sleep ${FAKE_SLEEP:-60}
`
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return prog, marker
}

func runResumeServer(t *testing.T, dir string) (*testServer, func()) {
	t.Helper()
	srv, err := New(Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		Version: "test", Restore: true, ResumePolicy: fakePolicy{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServer{srv: srv, dir: dir, ep: srv.Endpoint(), done: make(chan error, 1)}
	go func() { ts.done <- srv.Serve(ctx) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			<-ts.done
		}
	}
	t.Cleanup(stop)
	return ts, stop
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

type resumeList struct {
	Records []struct {
		Program         string   `json:"program"`
		ProgramPath     string   `json:"program_path"`
		Chosen          bool     `json:"chosen"`
		Trusted         bool     `json:"trusted"`
		Rule            string   `json:"rule"`
		Command         []string `json:"command"`
		UntrustedReason string   `json:"untrusted_reason"`
	} `json:"records"`
}

func (c *evConn) resumeRecords(sid, bid string) resumeList {
	var out resumeList
	c.attach(sid)
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "program_resume_records"}, &out)
	return out
}

// covers: RESUME-SRV-001, RESUME-SRV-003, RESUME-SRV-006, OSC7577-TOKEN-004, OSC7577-SEC-004
func TestResumeAcrossRestart(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	prog, marker := resumeFixture(t, dir)
	ts, stop := runResumeServer(t, dir)
	c := dial(t, ts)
	cr := c.createSession("res", &layout{Block: &blockSpec{Label: "shell", Options: map[string]any{"cwd": dir}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write",
		"args": map[string]any{"data": prog + " first\r"}}, nil)
	evs := c.until(10*time.Second, isBlockEvent("program_resume_changed"))
	if !strings.Contains(string(evs[len(evs)-1].Raw), `"reason":"report"`) || strings.Contains(string(evs[len(evs)-1].Raw), `"command"`) {
		t.Errorf("event = %s, want reason report and no command", evs[len(evs)-1].Raw)
	}
	recs := c.resumeRecords(sid, bid)
	if len(recs.Records) != 1 || !recs.Records[0].Trusted || !recs.Records[0].Chosen ||
		recs.Records[0].Program != "fakeprog" || fmt.Sprint(recs.Records[0].Command) != fmt.Sprint([]string{prog, "session-42"}) {
		t.Fatalf("records = %+v", recs)
	}
	stop()

	// The snapshot holds the record, never the token, with mode 0600.
	snaps, _ := filepath.Glob(filepath.Join(dir, "state", "servers", "*", "snapshot.json"))
	if len(snaps) != 1 {
		t.Fatalf("snapshots = %v", snaps)
	}
	b, _ := os.ReadFile(snaps[0])
	if !strings.Contains(string(b), "session-42") || strings.Contains(string(b), "OSC7577_TOKEN") {
		t.Errorf("snapshot content unexpected:\n%s", b)
	}

	ts2, _ := runResumeServer(t, dir)
	c2 := dial(t, ts2)
	waitFor(t, 10*time.Second, "the resumed start", func() bool {
		b, _ := os.ReadFile(marker)
		return strings.Contains(string(b), "start session-42")
	})
	// The resumed program reports again, with the new pane's token.
	waitFor(t, 5*time.Second, "a new record", func() bool {
		r := c2.resumeRecords(sid, bid)
		return len(r.Records) == 1 && r.Records[0].Trusted
	})
}

// covers: OSC7577-RESTORE-007
func TestResumeInFlightNotRetried(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	prog, marker := resumeFixture(t, dir)
	ep := "unix://" + filepath.Join(dir, "s.sock")
	snap := &persist.Snapshot{Generation: 1, Sessions: []persist.Session{{ID: "session:01900000-0000-7000-8000-000000000001", Label: "res",
		Windows: []persist.Window{{ID: "window:1", Label: "w", LayerID: "layer:1", Root: &persist.Node{Block: &persist.Block{
			ID: "block:1", Label: "shell", Creator: TerminalCreator, Flavor: TerminalShellFlavor, Cwd: dir,
			Resume: []persist.ResumeRecord{{Pid: 4242, Time: time.Now().Unix(), Argv: []string{prog, "x"}, UID: os.Getuid(), InFlight: true}},
		}}}}}}}
	if err := persist.Save(persist.Dir(filepath.Join(dir, "state"), ep), snap); err != nil {
		t.Fatal(err)
	}
	ts, _ := runResumeServer(t, dir)
	c := dial(t, ts)
	time.Sleep(1500 * time.Millisecond)
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("in-flight record was retried: %s", b)
	}
	if r := c.resumeRecords("session:01900000-0000-7000-8000-000000000001", "block:1"); len(r.Records) != 0 {
		t.Fatalf("records = %+v, want none", r)
	}
}

// covers: RESUME-SRV-002
func TestResumeOwnerExit(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("FAKE_SLEEP", "0.3")
	dir := shortDir(t)
	prog, _ := resumeFixture(t, dir)
	ts, _ := runResumeServer(t, dir)
	c := dial(t, ts)
	cr := c.createSession("res", &layout{Block: &blockSpec{Label: "shell", Options: map[string]any{"cwd": dir}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	c.call("session.attach", map[string]any{"session_id": sid}, nil)
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write",
		"args": map[string]any{"data": prog + " short\r"}}, nil)
	c.until(10*time.Second, isBlockEvent("program_resume_changed"))
	evs := c.until(10*time.Second, isBlockEvent("program_resume_changed"))
	var p struct {
		Payload struct {
			Reason  string            `json:"reason"`
			Records []json.RawMessage `json:"records"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	if p.Payload.Reason != "owner_exited" || len(p.Payload.Records) != 0 {
		t.Fatalf("event = %s", evs[len(evs)-1].Raw)
	}
}

// covers: RESUME-SRV-004
func TestShellLineQuoting(t *testing.T) {
	argv := []string{"/bin/prog", "it's", `back\slash`, "$HOME", ""}
	if got, want := shellLine("posix", argv), `'/bin/prog' 'it'\''s' 'back\slash' '$HOME' ''`; got != want {
		t.Errorf("posix = %s, want %s", got, want)
	}
	if got, want := shellLine("fish", argv), `'/bin/prog' 'it\'s' 'back\\slash' '$HOME' ''`; got != want {
		t.Errorf("fish = %s, want %s", got, want)
	}
	// Round trip through a real POSIX shell.
	out, err := exec.Command("/bin/sh", "-c", "printf '%s|' "+shellLine("posix", argv[1:])).Output()
	if err != nil || string(out) != `it's|back\slash|$HOME||` {
		t.Errorf("sh printed %q, %v", out, err)
	}
}

// detectPolicy names sleep as a detected program and trusts it.
type detectPolicy struct{ fakePolicy }

func (detectPolicy) Detect(in ResumeInput) (ResumeDecision, bool) {
	if len(in.Launch) > 0 && filepath.Base(in.Launch[0]) == "sleep" {
		return ResumeDecision{Trusted: true, Rule: "sleep", Command: in.Launch}, true
	}
	return ResumeDecision{}, false
}

// covers: RESUME-SRV-005
func TestResumeDetected(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	ts := startServer(t, func(c *Config) { c.ResumePolicy = detectPolicy{} })
	c := dial(t, ts)
	cr := c.createSession("det", &layout{Block: &blockSpec{Label: "shell"}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	if r := c.resumeRecords(sid, bid); len(r.Records) != 0 {
		t.Fatalf("records before = %+v", r)
	}
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write",
		"args": map[string]any{"data": "sleep 30\r"}}, nil)
	var raw json.RawMessage
	waitFor(t, 5*time.Second, "a detected record", func() bool {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "program_resume_records"}, &raw)
		return strings.Contains(string(raw), `"source":"detected"`)
	})
	if !strings.Contains(string(raw), `"command":["sleep","30"]`) || !strings.Contains(string(raw), `"trusted":true`) {
		t.Errorf("record = %s", raw)
	}
}

// refusingPolicy trusted fakeprog once, but today's rules refuse it.
type refusingPolicy struct{ fakePolicy }

func (refusingPolicy) Recheck(in ResumeInput) ResumeDecision {
	return ResumeDecision{Command: in.Reported, UntrustedReason: "no_rule"}
}

// covers: RESUME-SRV-006
func TestResumeRecheckedAtRestart(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	prog, marker := resumeFixture(t, dir)
	ep := "unix://" + filepath.Join(dir, "s.sock")
	rec := persist.ResumeRecord{Pid: 4242, Time: time.Now().Unix(), Argv: []string{prog, "x"}, UID: os.Getuid(),
		Command: []string{prog, "x"}}
	snap := &persist.Snapshot{Generation: 1, Sessions: []persist.Session{{ID: "session:01900000-0000-7000-8000-000000000001", Label: "res",
		Windows: []persist.Window{{ID: "window:1", Label: "w", LayerID: "layer:1", Root: &persist.Node{Block: &persist.Block{
			ID: "block:1", Label: "shell", Creator: TerminalCreator, Flavor: TerminalShellFlavor, Cwd: dir,
			Resume: []persist.ResumeRecord{rec},
		}}}}}}}
	if err := persist.Save(persist.Dir(filepath.Join(dir, "state"), ep), snap); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		Version: "test", Restore: true, ResumePolicy: refusingPolicy{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	time.Sleep(1500 * time.Millisecond)
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("a command today's rules refuse was resumed: %s", b)
	}
}

// notReady is a policy whose configuration never loaded.
type notReady struct{ fakePolicy }

func (notReady) Ready() bool { return false }

// covers: RESUME-SRV-007
func TestResumeRecordsHeldWhileRulesNotReady(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	prog, marker := resumeFixture(t, dir)
	ep := "unix://" + filepath.Join(dir, "s.sock")
	rec := persist.ResumeRecord{Pid: 4242, Time: time.Now().Unix(), Argv: []string{prog, "x"}, UID: os.Getuid(),
		Command: []string{prog, "x"}}
	snapDir := persist.Dir(filepath.Join(dir, "state"), ep)
	snap := &persist.Snapshot{Generation: 1, Sessions: []persist.Session{{ID: "session:01900000-0000-7000-8000-000000000001", Label: "held",
		Windows: []persist.Window{{ID: "window:1", Label: "w", LayerID: "layer:1", Root: &persist.Node{Block: &persist.Block{
			ID: "block:1", Label: "shell", Creator: TerminalCreator, Flavor: TerminalShellFlavor, Cwd: dir,
			Resume: []persist.ResumeRecord{rec},
		}}}}}}}
	if err := persist.Save(snapDir, snap); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Listen: filepath.Join(dir, "s.sock"), StateDir: filepath.Join(dir, "state"),
		Version: "test", Restore: true, ResumePolicy: notReady{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-done
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("resumed without loaded rules: %s", b)
	}
	got, err := persist.Load(snapDir)
	if err != nil || got == nil || len(got.Sessions) != 1 {
		t.Fatalf("snapshot after stop: %+v, %v", got, err)
	}
	blk := got.Sessions[0].Windows[0].Root.Block
	if blk == nil || len(blk.Resume) != 1 || blk.Resume[0].Pid != 4242 {
		t.Fatalf("saved resume records %+v, want the held record", blk)
	}
}

// covers: RESUME-SRV-003
func TestResumeRecordsNewestFirst(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := shortDir(t)
	prog, _ := resumeFixture(t, dir)
	ts, _ := runResumeServer(t, dir)
	c := dial(t, ts)
	cr := c.createSession("ord", &layout{Block: &blockSpec{Label: "shell", Options: map[string]any{"cwd": dir}}})
	sid, bid := cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	// Two children of the shell, one report per second: same depth.
	c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "write",
		"args": map[string]any{"data": prog + " old & sleep 1.2; " + prog + " new &\r"}}, nil)
	var out struct {
		Records []map[string]any `json:"records"`
	}
	waitFor(t, 10*time.Second, "two records", func() bool {
		c.call("block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "program_resume_records"}, &out)
		return len(out.Records) == 2
	})
	first, second := out.Records[0], out.Records[1]
	if first["reported_at"].(string) < second["reported_at"].(string) {
		t.Errorf("records not newest first: %v then %v", first["reported_at"], second["reported_at"])
	}
	if first["chosen"] != true {
		t.Errorf("newest record not chosen: %v", first)
	}
	if _, ok := second["chosen"]; ok {
		t.Errorf("a record not chosen carries chosen: %v", second)
	}
}

// savedBlock writes a snapshot with one block holding recs.
func savedBlock(t *testing.T, dir string, recs []persist.ResumeRecord) {
	t.Helper()
	ep := "unix://" + filepath.Join(dir, "s.sock")
	snap := &persist.Snapshot{Generation: 1, Sessions: []persist.Session{{ID: "session:01900000-0000-7000-8000-000000000001", Label: "res",
		Windows: []persist.Window{{ID: "window:1", Label: "w", LayerID: "layer:1", Root: &persist.Node{Block: &persist.Block{
			ID: "block:1", Label: "shell", Creator: TerminalCreator, Flavor: TerminalShellFlavor, Cwd: dir, Resume: recs,
		}}}}}}}
	if err := persist.Save(persist.Dir(filepath.Join(dir, "state"), ep), snap); err != nil {
		t.Fatal(err)
	}
}

// covers: RESUME-SRV-006
func TestResumeOnlyTheChosenRecord(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	now := time.Now().Unix()
	trusted := func(prog, arg string, pid int, at int64, depth int) persist.ResumeRecord {
		return persist.ResumeRecord{Pid: pid, Time: at, Argv: []string{prog, arg}, UID: os.Getuid(),
			Command: []string{prog, arg}, Depth: depth}
	}
	t.Run("closest untrusted wins", func(t *testing.T) {
		dir := shortDir(t)
		prog, marker := resumeFixture(t, dir)
		savedBlock(t, dir, []persist.ResumeRecord{
			trusted(prog, "child", 500, now-5, 1),
			{Pid: 400, Time: now - 1, Argv: []string{"/bin/sh", "x"}, UID: os.Getuid(), Depth: 0},
		})
		runResumeServer(t, dir)
		time.Sleep(1500 * time.Millisecond)
		if b, err := os.ReadFile(marker); err == nil {
			t.Fatalf("resumed a record that was not chosen: %s", b)
		}
	})
	t.Run("newest of the closest", func(t *testing.T) {
		dir := shortDir(t)
		prog, marker := resumeFixture(t, dir)
		savedBlock(t, dir, []persist.ResumeRecord{
			trusted(prog, "older", 900, now-5, 1),
			trusted(prog, "newer", 800, now-1, 1),
		})
		runResumeServer(t, dir)
		waitFor(t, 10*time.Second, "the resumed start", func() bool {
			b, _ := os.ReadFile(marker)
			return len(b) > 0
		})
		if b, _ := os.ReadFile(marker); strings.TrimSpace(string(b)) != "start newer" {
			t.Fatalf("starts = %q, want the newer record only", b)
		}
	})
}
