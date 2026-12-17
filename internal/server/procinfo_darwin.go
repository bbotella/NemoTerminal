// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func fillProc(p *ProcInfo) {
	if kp, err := unix.SysctlKinfoProc("kern.proc.pid", p.PID); err == nil {
		p.UserID = int(kp.Eproc.Ucred.Uid)
		p.Name = unix.ByteSliceToString(kp.Proc.P_comm[:])
	}
	// kern.procargs2: argc (int32), exec path, NUL padding, argv...
	if raw, err := unix.SysctlRaw("kern.procargs2", p.PID); err == nil && len(raw) > 4 {
		argc := int(binary.LittleEndian.Uint32(raw[:4]))
		rest := raw[4:]
		if i := bytes.IndexByte(rest, 0); i >= 0 {
			p.Path = string(rest[:i])
			rest = bytes.TrimLeft(rest[i:], "\x00")
			if argc > 0 {
				if j := bytes.IndexByte(rest, 0); j >= 0 {
					p.Argv0 = string(rest[:j])
				}
			}
		}
		p.InvokedPath = p.Path
	}
	p.Cwd = darwinCwd(p.PID)
}

// darwinCwd asks lsof for the working directory; macOS only exposes it
// through libproc, which needs cgo.
func darwinCwd(pid int) string {
	out, err := exec.Command("/usr/sbin/lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n") {
			return line[1:]
		}
	}
	return ""
}

// procName is a process's name alone, without the cwd lookup fillProc
// pays for with lsof; status and title events need only this.
func procName(pid int) string {
	// A process that has already exited (a zombie) has no name: it is no
	// longer anyone's owner (STATUS-EVT-001).
	if kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid); err == nil && kp.Proc.P_stat != 5 /* SZOMB */ {
		return unix.ByteSliceToString(kp.Proc.P_comm[:])
	}
	return ""
}
