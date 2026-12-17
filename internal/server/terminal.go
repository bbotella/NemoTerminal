// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bbotella/NemoTerminal/internal/osc/resume"
	"github.com/bbotella/NemoTerminal/internal/vt"
	"github.com/creack/pty"
)

// TerminalOptions are the options of a terminal block (spec/api block
// creator flavors).
type TerminalOptions struct {
	Command []string          `json:"command,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Exit    *struct {
		OnCompletion *bool `json:"on_completion,omitempty"`
	} `json:"exit,omitempty"`
}

// ExitInfo describes how the program ended (TERM-EXIT-001).
type ExitInfo struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
}

// termBlock runs one program on a PTY and keeps its terminal state.
type termBlock struct {
	srv   *Server
	block *Block
	cmd   *exec.Cmd
	ptmx  *os.File
	vt    vt.Terminal
	token string // OSC7577_TOKEN of this pane

	closeOnExit bool

	mu         sync.Mutex
	lastExit   *ExitInfo
	exited     bool
	readerDone chan struct{}
	writeMu    sync.Mutex
}

// startTerminal spawns the block's program (TERM-SPAWN-001, TERM-ENV-001).
// Called with s.mu held; it must not emit events itself.
func (s *Server) startTerminal(b *Block, sess *Session, opts TerminalOptions) error {
	t := &termBlock{srv: s, block: b, closeOnExit: true, readerDone: make(chan struct{})}
	if opts.Exit != nil && opts.Exit.OnCompletion != nil {
		t.closeOnExit = *opts.Exit.OnCompletion
	}
	argv := opts.Command
	login := false
	if len(argv) == 0 {
		sh := os.Getenv("SHELL")
		if sh == "" {
			sh = "/bin/sh"
		}
		argv = []string{sh}
		login = true
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("starting %q: %w", argv[0], err)
	}
	cmd := exec.Command(path, argv[1:]...)
	if login {
		// A login shell, as a terminal starts it: argv[0] begins with "-".
		cmd.Args[0] = "-" + baseName(argv[0])
	} else {
		cmd.Args[0] = argv[0]
	}
	cmd.Dir = opts.Cwd
	if cmd.Dir == "" {
		cmd.Dir, _ = os.UserHomeDir()
	}
	if t.token, err = resume.NewToken(); err != nil {
		return err
	}
	cmd.Env = s.childEnv(b, sess, opts.Env, t.token)
	t.vt = vt.New(vt.Options{
		Cols: 80, Rows: 24,
		Replies: replyWriter{t},
	})
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		t.vt.Close()
		return fmt.Errorf("starting %q: %w", argv[0], err)
	}
	t.cmd, t.ptmx = cmd, ptmx
	b.term = t
	go t.readLoop()
	go t.waitLoop()
	return nil
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// childEnv builds the program's environment (TERM-ENV-001).
func (s *Server) childEnv(b *Block, sess *Session, extra map[string]string, token string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "REX_") || strings.HasPrefix(k, "NEMO_") ||
			k == "TMUX" || k == "TMUX_PANE" || k == "TERM" || k == "COLORTERM" ||
			k == resume.EnvToken {
			continue
		}
		env = append(env, kv)
	}
	ep := s.endpoint.String()
	env = append(env,
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"REX_BLOCK="+b.ID, "NEMO_BLOCK="+b.ID,
		"REX_SESSION="+sess.ID, "NEMO_SESSION="+sess.ID,
		"REX_SERVER="+ep, "NEMO_SERVER="+ep,
		resume.EnvToken+"="+token,
	)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// replyWriter sends emulator replies back to the program.
type replyWriter struct{ t *termBlock }

func (r replyWriter) Write(p []byte) (int, error) { return r.t.write(p) }

func (t *termBlock) write(p []byte) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.ptmx == nil {
		return 0, errors.New("terminal not running")
	}
	return t.ptmx.Write(p)
}

func (t *termBlock) readLoop() {
	defer close(t.readerDone)
	buf := make([]byte, 32*1024)
	for {
		n, err := t.ptmx.Read(buf)
		if n > 0 {
			_, _ = t.vt.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// waitLoop reports the exit after the last output has been read
// (TERM-EXIT-001).
func (t *termBlock) waitLoop() {
	err := t.cmd.Wait()
	info := &ExitInfo{}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			info.ExitCode = -1
		} else {
			info.ExitCode = ee.ExitCode()
		}
		info.Error = err.Error()
	default:
		info.ExitCode = -1
		info.Error = err.Error()
	}
	// Background jobs can keep the PTY open; give the reader a moment to
	// drain what the program wrote, then stop waiting.
	select {
	case <-t.readerDone:
	case <-time.After(500 * time.Millisecond):
	}
	t.mu.Lock()
	t.exited = true
	t.lastExit = info
	t.mu.Unlock()
	t.srv.onChildExit(t.block, info)
}

// kill ends the program's process group with SIGHUP, then releases the PTY.
func (t *termBlock) kill() {
	if t == nil || t.cmd == nil || t.cmd.Process == nil {
		return
	}
	t.mu.Lock()
	exited := t.exited
	t.mu.Unlock()
	if !exited {
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGHUP)
	}
	t.writeMu.Lock()
	if t.ptmx != nil {
		_ = t.ptmx.Close()
	}
	t.writeMu.Unlock()
	go t.vt.Close()
}

// resize implements TERM-RESIZE-001: emulator first, then the PTY.
func (t *termBlock) resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	t.vt.Resize(cols, rows)
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.ptmx != nil {
		_ = pty.Setsize(t.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	}
}
