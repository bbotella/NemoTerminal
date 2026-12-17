// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"bytes"
	"errors"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// processTable lists every process with its parent, controlling terminal and
// start time.
func processTable() ([]procEntry, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]procEntry, 0, len(kps))
	for _, kp := range kps {
		tty := int64(kp.Eproc.Tdev)
		if kp.Eproc.Tdev == -1 {
			tty = -1
		}
		st := kp.Proc.P_starttime
		out = append(out, procEntry{pid: int(kp.Proc.P_pid), ppid: int(kp.Eproc.Ppid), tty: tty,
			start: int64(st.Sec)*1_000_000 + int64(st.Usec)})
	}
	return out, nil
}

// listListeners finds the listening TCP sockets of pids. macOS exposes
// sockets per process only through libproc, which needs cgo, so lsof is
// asked, as for the cwd (procinfo_darwin.go).
func listListeners(pids []int) ([]listener, bool) {
	if len(pids) == 0 {
		return nil, false
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out, err := exec.Command("/usr/sbin/lsof", "-nP", "-a", "-iTCP", "-sTCP:LISTEN",
		"-p", strings.Join(list, ","), "-F", "ptn").Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && len(out) == 0) {
		// lsof exits 1 when it finds nothing; anything else is a failure.
		return nil, true
	}
	return parseLsof(out), false
}

// parseLsof reads lsof's -F ptn output.
func parseLsof(out []byte) []listener {
	var ls []listener
	pid, typ := 0, ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		v := line[1:]
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(v)
		case 't':
			typ = v
		case 'n':
			i := strings.LastIndexByte(v, ':')
			if i < 0 {
				continue
			}
			port, err := strconv.Atoi(v[i+1:])
			if err != nil || port < 0 || port > 65535 {
				continue
			}
			addr := strings.TrimSuffix(strings.TrimPrefix(v[:i], "["), "]")
			if addr == "*" {
				addr = "0.0.0.0"
				if typ == "IPv6" {
					addr = "::"
				}
			}
			ls = append(ls, listener{pid: pid, address: normalizeAddress(addr), port: port})
		}
	}
	return ls
}
