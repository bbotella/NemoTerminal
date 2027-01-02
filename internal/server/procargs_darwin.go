// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/binary"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// procLaunch keeps only argv and PATH from the kernel's launch record.
func procLaunch(pid int) ([]string, []string) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return nil, []string{}
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	defer clear(raw)
	if argc < 1 || argc > len(raw)-4 {
		return nil, []string{}
	}
	rest := raw[4:]
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return nil, []string{}
	}
	program := string(rest[:i])
	rest = bytes.TrimLeft(rest[i:], "\x00")
	argv := make([]string, 0, argc)
	for len(argv) < argc {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return nil, []string{}
		}
		argv = append(argv, string(rest[:j]))
		rest = rest[j+1:]
	}
	path := launchPath(rest)
	// macOS may report only argv for a platform binary. Keep its known
	// file eligible, with the same identity check as a PATH result.
	if len(path) == 0 && len(rest) == 0 && filepath.IsAbs(program) {
		path = []string{filepath.Dir(program)}
	}
	return argv, path
}

// procParent returns a process's parent pid, or 0.
func procParent(pid int) int {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	return int(kp.Eproc.Ppid)
}
