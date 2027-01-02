// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func fillProc(p *ProcInfo) {
	dir := "/proc/" + strconv.Itoa(p.PID)
	if fi, err := os.Stat(dir); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			p.UserID = int(st.Uid)
		}
	}
	if b, err := os.ReadFile(dir + "/comm"); err == nil {
		p.Name = strings.TrimSpace(string(b))
	}
	p.Path, _ = os.Readlink(dir + "/exe")
	p.InvokedPath = p.Path
	if b, err := os.ReadFile(dir + "/cmdline"); err == nil {
		if i := bytes.IndexByte(b, 0); i >= 0 {
			p.Argv0 = string(b[:i])
		}
	}
	p.Cwd, _ = os.Readlink(dir + "/cwd")
}

// procName is a process's name alone (see the darwin version).
func procName(pid int) string {
	dir := "/proc/" + strconv.Itoa(pid)
	// The program behind a symlink can have a different name from
	// comm, which also truncates long file names. Zombies have no
	// executable. Keep the comm fallback for restricted procfs mounts.
	if path, err := os.Readlink(dir + "/exe"); err == nil && path != "" {
		return filepath.Base(strings.TrimSuffix(path, " (deleted)"))
	}
	b, err := os.ReadFile(dir + "/comm")
	if err != nil {
		return ""
	}
	// A process that has already exited (a zombie) has no name: it is no
	// longer anyone's owner (STATUS-EVT-001).
	if st, err := os.ReadFile(dir + "/stat"); err == nil {
		if i := strings.LastIndexByte(string(st), ')'); i >= 0 && i+2 < len(st) && st[i+2] == 'Z' {
			return ""
		}
	}
	return strings.TrimSpace(string(b))
}

// Linux can read each cwd directly through /proc.
func snapshotCwds(_ []snapshotPane) map[int]string { return nil }
