// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep only what the server actually launched. Do not fetch a process's
// private environment, or infer a trusted argument vector from display text.
type launchInfo struct {
	args, dirs []string
	cwd        string
}

var consoleLaunches sync.Map

func (d *terminalDevice) remember(args, env []string, cwd string) {
	entry := launchInfo{args: append([]string(nil), args...), cwd: cwd}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			entry.dirs = filepath.SplitList(v)
		}
	}
	consoleLaunches.Store(d.pid, entry)
}

func procLaunch(pid int) ([]string, []string) {
	if value, ok := consoleLaunches.Load(pid); ok {
		entry := value.(launchInfo)
		return entry.args, entry.dirs
	}
	// No argument list is available for a shell's grandchild.
	if path := imagePath(pid); path != "" {
		return []string{path}, nil
	}
	return nil, nil
}

func imagePath(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func procName(pid int) string {
	if name := imagePath(pid); name != "" {
		return filepath.Base(name)
	}
	return ""
}

func fillProc(p *ProcInfo) {
	p.UserID = os.Getuid()
	p.Path = imagePath(p.PID)
	p.InvokedPath = p.Path
	if p.Path != "" {
		p.Name = filepath.Base(p.Path)
	}
	if value, ok := consoleLaunches.Load(p.PID); ok {
		entry := value.(launchInfo)
		p.Cwd = entry.cwd
		if len(entry.args) > 0 {
			p.Argv0 = entry.args[0]
		}
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.PID))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return
	}
	defer token.Close()
	if u, err := token.GetTokenUser(); err == nil {
		name, domain, _, err := u.User.Sid.LookupAccount("")
		if err == nil {
			p.User = domain + `\` + name
		}
	}
}

func procParent(pid int) int {
	rows, _ := processTable()
	for _, r := range rows {
		if r.pid == pid {
			return r.ppid
		}
	}
	return 0
}

func processTable() ([]procEntry, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var rows []procEntry
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID != 0 {
			rows = append(rows, procEntry{pid: int(entry.ProcessID), ppid: int(entry.ParentProcessID), tty: -1})
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return rows, nil
}

func snapshotCwds(_ []snapshotPane) map[int]string { return nil }

// ConPTY does not expose a POSIX foreground process group. Prefer the
// deepest active descendant of the pane's program, using a bounded walk.
func foregroundPgrp(dev *terminalDevice) int {
	if dev == nil {
		return 0
	}
	root := dev.pid
	rows, err := processTable()
	if err != nil {
		return root
	}
	parent := make(map[int]int, len(rows))
	for _, r := range rows {
		parent[r.pid] = r.ppid
	}
	best, depth := root, 0
	for _, r := range rows {
		pid := r.pid
		for i := 1; i <= 64 && pid > 0; i++ {
			pid = parent[pid]
			if pid == root {
				if i > depth {
					best, depth = r.pid, i
				}
				break
			}
		}
	}
	return best
}

func termiosFlags(int) (bool, bool, bool, error) {
	return false, false, false, errors.New("ConPTY does not expose the attached application's console mode")
}
