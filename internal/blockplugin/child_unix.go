// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package blockplugin

import (
	"os"
	"os/exec"
	"syscall"
)

func startChild(cmd *exec.Cmd, in, out *os.File) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{in, out}
	cmd.Env = append(cmd.Env, "REX_PLUGIN_PIPES=3,4")
	return cmd.Start()
}
func killChild(p *os.Process) {
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		_ = p.Kill()
	}
}
