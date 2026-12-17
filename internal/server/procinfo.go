// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"os/user"
	"strconv"

	"golang.org/x/sys/unix"
)

// ProcInfo describes a process (TERM-PROCESS-001).
type ProcInfo struct {
	PID         int    `json:"pid"`
	UserID      int    `json:"user_id"`
	User        string `json:"user"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	InvokedPath string `json:"invoked_path"`
	Argv0       string `json:"argv0"`
	Cwd         string `json:"cwd"`
}

func procInfo(pid int, argv0Hint string) *ProcInfo {
	p := &ProcInfo{PID: pid}
	fillProc(p)
	if p.Argv0 == "" {
		p.Argv0 = argv0Hint
	}
	if u, err := user.LookupId(strconv.Itoa(p.UserID)); err == nil {
		p.User = u.Username
	}
	return p
}

// foregroundPgrp returns the foreground process group of the PTY, or 0.
func foregroundPgrp(ptmx *os.File) int {
	if ptmx == nil {
		return 0
	}
	pg, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPGRP)
	if err != nil {
		return 0
	}
	return pg
}
