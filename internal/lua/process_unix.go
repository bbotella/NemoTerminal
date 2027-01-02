// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package lua

import (
	"os/exec"
	"syscall"
)

func prepareProc(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func signalProc(cmd *exec.Cmd, signal syscall.Signal) {
	if attr := cmd.SysProcAttr; attr != nil && attr.Setpgid {
		if err := syscall.Kill(-cmd.Process.Pid, signal); err == nil {
			return
		}
	}
	_ = cmd.Process.Signal(signal)
}

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT", syscall.SIGKILL: "SIGKILL",
	syscall.SIGTERM: "SIGTERM", syscall.SIGUSR1: "SIGUSR1", syscall.SIGUSR2: "SIGUSR2", syscall.SIGPIPE: "SIGPIPE",
	syscall.SIGABRT: "SIGABRT", syscall.SIGALRM: "SIGALRM", syscall.SIGSEGV: "SIGSEGV",
}
