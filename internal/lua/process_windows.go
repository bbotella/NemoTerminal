// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"os/exec"
	"syscall"
)

func prepareProc(cmd *exec.Cmd)                  { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func signalProc(cmd *exec.Cmd, _ syscall.Signal) { _ = cmd.Process.Kill() }

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT", syscall.SIGKILL: "SIGKILL",
	syscall.SIGTERM: "SIGTERM", syscall.SIGPIPE: "SIGPIPE",
	syscall.SIGABRT: "SIGABRT", syscall.SIGALRM: "SIGALRM", syscall.SIGSEGV: "SIGSEGV",
}
