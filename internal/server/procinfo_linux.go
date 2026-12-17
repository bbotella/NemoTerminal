// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"os"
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
