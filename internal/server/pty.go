// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

// startPTY starts cmd on a new PTY of size ws, in a session of its own with
// the PTY as its controlling terminal, and returns both of the PTY's ends:
// ptmx, which the server reads and writes, and tty, the program's side.
//
// Unlike pty.StartWithSize, it keeps the server's handle on the program's
// side open until the program has been reaped (waitLoop). pty.StartWithSize
// closes it at once, and on macOS the server's end can then read as ended
// for a moment, before the program's own handles count: the reader stopped
// there and lost all a short program wrote (seen with /bin/echo under load).
// Once the program is reaped nothing is left unread: on macOS a program
// cannot finish exiting before its output is read, and on Linux the output
// stays readable after it exits (TERM-EXIT-001).
func startPTY(cmd *exec.Cmd, ws *pty.Winsize) (ptmx, tty *os.File, err error) {
	ptmx, tty, err = pty.Open()
	if err != nil {
		return nil, nil, err
	}
	if err := pty.Setsize(ptmx, ws); err != nil {
		ptmx.Close()
		tty.Close()
		return nil, nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	if err := cmd.Start(); err != nil {
		ptmx.Close()
		tty.Close()
		return nil, nil, err
	}
	return ptmx, tty, nil
}

// closeTTY lets go of the server's handle on the program's side of the PTY.
func (t *termBlock) closeTTY() {
	t.ttyOnce.Do(func() {
		if t.tty != nil {
			_ = t.tty.Close()
		}
	})
}
