// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/creack/pty"
	"golang.org/x/term"
)

// lockedBuf collects output from a goroutine.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// waitFor polls ok until it holds or d passes.
func attachWaitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", d, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// attachSession creates a session whose one block runs script, and waits
// for marker on its screen.
func attachSession(t *testing.T, c *clientcore.Conn, script, marker string) (sid, bid string) {
	t.Helper()
	var cr struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	ghCall(t, c, "session.create", map[string]any{"label": "att", "initial_windows": []any{map[string]any{
		"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "options": map[string]any{"command": []string{"/bin/sh", "-c", script}}}},
	}}}, &cr)
	sid, bid = cr.SessionID, cr.InitialWindows[0].BlockIDs[0]
	ghCall(t, c, "session.attach", map[string]any{"session_id": sid}, nil) // TREE-ATTACH-001
	attachWaitFor(t, 5*time.Second, "the block's first output", func() bool { return strings.Contains(blockText(t, c, sid, bid), marker) })
	return sid, bid
}

func blockText(t *testing.T, c *clientcore.Conn, sid, bid string) string {
	t.Helper()
	var out struct {
		Content string `json:"content"`
	}
	ghCall(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "format", "args": map[string]any{"format": "text", "trim": true}}, &out)
	return out.Content
}

func blockSize(t *testing.T, c *clientcore.Conn, sid, bid string) (int, int) {
	t.Helper()
	var out struct {
		Columns int `json:"columns"`
		Rows    int `json:"rows"`
	}
	ghCall(t, c, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "size"}, &out)
	return out.Columns, out.Rows
}

// blockRunning reports whether the block still exists with a live child.
func blockRunning(t *testing.T, c *clientcore.Conn, sid, bid string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var p struct {
		LastExit any `json:"last_exit"`
		Child    *struct {
			PID int `json:"pid"`
		} `json:"child"`
	}
	err := c.Call(ctx, "block.method", map[string]any{"session_id": sid, "block_id": bid, "method": "process"}, &p)
	return err == nil && p.LastExit == nil && p.Child != nil && p.Child.PID > 0
}

// runAttach runs "nemo attach" in-process with stdin and stdout replaced
// (attach reads os.Stdin and sizes from os.Stdout), and returns its result
// channel. The files are restored once attach returns.
func runAttach(t *testing.T, g *globals, stdin, stdout *os.File, sid, bid string) <-chan error {
	t.Helper()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdin, stdout
	done := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		<-finished
		os.Stdin, os.Stdout = oldIn, oldOut
	})
	// newRoot resets g's fields to the flag defaults, so the endpoint is
	// passed as a flag; --autostart=false makes sure no server is ever
	// started on the default socket.
	ep := g.server
	if ep == "" {
		t.Fatal("no test server endpoint")
	}
	root := newRoot(g)
	root.SetArgs([]string{"-S", ep, "--autostart=false", "--timeout", "5s", "attach", "-s", sid, "-b", bid})
	go func() {
		err := root.Execute()
		os.Stdin, os.Stdout = oldIn, oldOut
		close(finished)
		done <- err
	}()
	return done
}

func waitAttach(t *testing.T, done <-chan error, d time.Duration) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatalf("attach still running %v later", d)
		return nil
	}
}

// openPTY returns a pseudo-terminal of the given size, standing in for the
// user's terminal, and collects everything written to it.
func openPTY(t *testing.T, cols, rows int) (master, tty *os.File, screen *lockedBuf) {
	t.Helper()
	master, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo-terminal available: %v", err)
	}
	if err := pty.Setsize(master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		t.Fatal(err)
	}
	screen = &lockedBuf{}
	go func() { _, _ = io.Copy(screen, master) }()
	t.Cleanup(func() {
		tty.Close()
		master.Close()
	})
	return master, tty, screen
}

// covers: ATTACH-OPEN-001, ATTACH-DETACH-001, ARCH-ATTACH-001
func TestAttachOpenAndDetach(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := attachSession(t, c, "echo BEFORE-ATTACH; exec cat", "BEFORE-ATTACH")
	master, tty, screen := openPTY(t, 101, 31)
	before, err := term.GetState(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	done := runAttach(t, g, tty, tty, sid, bid)

	// The snapshot is painted: the earlier output shows in the terminal.
	attachWaitFor(t, 5*time.Second, "the snapshot in the terminal", func() bool { return strings.Contains(screen.String(), "BEFORE-ATTACH") })
	// The terminal's size was sent.
	attachWaitFor(t, 5*time.Second, "the block to take the terminal's size", func() bool {
		cols, rows := blockSize(t, c, sid, bid)
		return cols == 101 && rows == 31
	})
	// The terminal is in raw mode: a byte with no newline goes to the
	// block at once (the block's own line discipline echoes it).
	during, err := term.GetState(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(before, during) {
		t.Error("attach did not change the terminal mode")
	}
	if _, err := master.Write([]byte("rawbyte")); err != nil {
		t.Fatal(err)
	}
	attachWaitFor(t, 5*time.Second, "input typed without a newline to reach the block", func() bool {
		return strings.Contains(blockText(t, c, sid, bid), "rawbyte")
	})

	// Ctrl-]: the bytes before it in the same read are sent, those after
	// it are not, and attach exits 0.
	if _, err := master.Write([]byte("-before-detach\x1dAFTER-DETACH\n")); err != nil {
		t.Fatal(err)
	}
	if err := waitAttach(t, done, 5*time.Second); err != nil {
		t.Fatalf("attach after Ctrl-] = %v, want success (exit 0)", err)
	}
	attachWaitFor(t, 5*time.Second, "the bytes typed before Ctrl-] to reach the block", func() bool {
		return strings.Contains(blockText(t, c, sid, bid), "rawbyte-before-detach")
	})
	// The user's terminal gets its modes back.
	attachWaitFor(t, 5*time.Second, "the terminal's modes reset", func() bool {
		return strings.Contains(screen.String(), leaveTerminal)
	})
	if strings.Contains(blockText(t, c, sid, bid), "AFTER-DETACH") {
		t.Error("bytes typed after Ctrl-] reached the block")
	}
	// The terminal mode is restored.
	after, err := term.GetState(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Error("the terminal mode was not restored after detaching")
	}
	// The block keeps running.
	if !blockRunning(t, c, sid, bid) {
		t.Fatal("detaching ended the block")
	}
}

// covers: ATTACH-DETACH-001, ARCH-ATTACH-001
func TestAttachEndOfInput(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := attachSession(t, c, "echo READY-EOF; exec cat", "READY-EOF")
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer outR.Close()
	defer outW.Close()
	screen := &lockedBuf{}
	go func() { _, _ = io.Copy(screen, outR) }()

	done := runAttach(t, g, inR, outW, sid, bid)
	attachWaitFor(t, 5*time.Second, "the snapshot", func() bool { return strings.Contains(screen.String(), "READY-EOF") })
	if _, err := inW.Write([]byte("last-line\n")); err != nil {
		t.Fatal(err)
	}
	inW.Close() // end of input
	if err := waitAttach(t, done, 5*time.Second); err != nil {
		t.Fatalf("attach at end of input = %v, want success", err)
	}
	attachWaitFor(t, 5*time.Second, "input sent before end of input", func() bool {
		return strings.Contains(blockText(t, c, sid, bid), "last-line")
	})
	if !blockRunning(t, c, sid, bid) {
		t.Fatal("end of input ended the block")
	}
}

// TestAttachHelperProcess is not a test: TestAttachSIGHUP runs the test
// binary again with NT_ATTACH_HELPER set, to have "nemo attach" in a process
// of its own that can get SIGHUP.
func TestAttachHelperProcess(t *testing.T) {
	if os.Getenv("NT_ATTACH_HELPER") != "1" {
		return
	}
	args := strings.Split(os.Getenv("NT_ATTACH_ARGS"), "\x1f")
	os.Exit(Main(args))
}

// covers: ATTACH-DETACH-001, ARCH-ATTACH-001, ATTACH-HUP-001
func TestAttachSIGHUP(t *testing.T) {
	g, c := ghosttyServer(t)
	sid, bid := attachSession(t, c, "echo READY-HUP; exec cat", "READY-HUP")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAttachHelperProcess$")
	cmd.Env = append(os.Environ(), "NT_ATTACH_HELPER=1",
		"NT_ATTACH_ARGS="+strings.Join([]string{"-S", g.server, "--autostart=false", "attach", "-s", sid, "-b", bid}, "\x1f"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	screen := &lockedBuf{}
	cmd.Stdout, cmd.Stderr = screen, screen
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-waited
	})
	attachWaitFor(t, 20*time.Second, "the attach process to paint the snapshot", func() bool { return strings.Contains(screen.String(), "READY-HUP") })
	if _, err := stdin.Write([]byte("hup-input\n")); err != nil {
		t.Fatal(err)
	}
	attachWaitFor(t, 5*time.Second, "input through the attach process", func() bool {
		return strings.Contains(blockText(t, c, sid, bid), "hup-input")
	})
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waited:
		waited <- nil // for the cleanup
	case <-time.After(10 * time.Second):
		t.Fatal("attach did not end on SIGHUP")
	}
	// The block keeps running.
	time.Sleep(100 * time.Millisecond)
	if !blockRunning(t, c, sid, bid) {
		t.Fatal("SIGHUP to attach ended the block")
	}
	// It left cleanly: the server does not keep it as a lost client.
	var cl struct {
		Clients []struct {
			State string `json:"connection_state"`
		} `json:"clients"`
	}
	if err := c.Call(context.Background(), "client.list", map[string]any{}, &cl); err != nil {
		t.Fatal(err)
	}
	for _, x := range cl.Clients {
		if x.State == "lost" {
			t.Fatal("the attach that got SIGHUP is kept as a lost client")
		}
	}
}
