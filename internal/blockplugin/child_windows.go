// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockplugin

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Go does not implement ExtraFiles on Windows. The two dedicated copies
// exist only across CreateProcess and are identified by their child handles.
func startChild(cmd *exec.Cmd, in, out *os.File) error {
	self := windows.CurrentProcess()
	var handles []syscall.Handle
	for _, f := range []*os.File{in, out} {
		var h windows.Handle
		if err := windows.DuplicateHandle(self, windows.Handle(f.Fd()), self, &h, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		handles = append(handles, syscall.Handle(h))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, AdditionalInheritedHandles: handles}
	cmd.Env = append(cmd.Env, fmt.Sprintf("REX_PLUGIN_PIPES=%d,%d", handles[0], handles[1]))
	return cmd.Start()
}
func killChild(p *os.Process) { _ = p.Kill() }
