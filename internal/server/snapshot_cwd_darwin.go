// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// snapshotCwds amortizes lsof startup over the foreground processes of
// this snapshot only. No directory survives into the next snapshot.
// The caller checks the foreground group again and falls back to the
// existing per-pane lookup on a change, missing PID or lookup failure.
func snapshotCwds(panes []snapshotPane) map[int]string {
	if len(panes) < 2 {
		return nil
	}
	dirs := make(map[int]string, len(panes))
	var pids []int
	for _, p := range panes {
		pid := p.t.foreground()
		if pid <= 0 {
			continue
		}
		if _, ok := dirs[pid]; !ok {
			dirs[pid] = ""
			pids = append(pids, pid)
		}
	}
	if len(pids) < 2 {
		return nil
	}
	for len(pids) > 0 {
		n := min(len(pids), 128)
		readSnapshotCwds(pids[:n], dirs)
		pids = pids[n:]
	}
	return dirs
}

func readSnapshotCwds(pids []int, dirs map[int]string) {
	args := make([]string, len(pids))
	for i, pid := range pids {
		args[i] = strconv.Itoa(pid)
	}
	// A hung lsof (a stale network mount) must not stall the save; what it
	// printed is still used, and a pane it missed falls back to its own lookup.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/sbin/lsof", "-a", "-p", strings.Join(args, ","), "-d", "cwd", "-FpnDi0").Output()
	parseSnapshotCwds(out, dirs)
}

// In -F0 output, NUL terminates each field and a newline separates
// field sets. A path need not consist of a single line.
func parseSnapshotCwds(out []byte, dirs map[int]string) {
	var dev, ino uint64
	pid := 0
	cwd := false
	for {
		field, tail, ok := bytes.Cut(out, []byte{0})
		if !ok {
			return
		}
		out = tail
		field = bytes.TrimPrefix(field, []byte{'\n'})
		if len(field) < 1 {
			continue
		}
		switch field[0] {
		case 'p':
			pid, _ = strconv.Atoi(string(field[1:]))
			cwd = false
		case 'f':
			cwd = string(field[1:]) == "cwd"
			dev, ino = 0, 0
		case 'D':
			dev, _ = strconv.ParseUint(string(field[1:]), 0, 64)
		case 'i':
			ino, _ = strconv.ParseUint(string(field[1:]), 10, 64)
		case 'n':
			if _, wanted := dirs[pid]; wanted && cwd && len(field) > 1 && field[1] == '/' {
				dirs[pid] = lsofCwd(string(field[1:]), dev, ino)
			}
		}
	}
}

// NUL separates fields but lsof still prints escapes in the name field.
// A caret may be literal or part of a control code. Only accept an
// ambiguous name if it identifies the directory lsof actually reported.
func lsofCwd(name string, dev, ino uint64) string {
	if !strings.ContainsAny(name, "\\^") {
		return name
	}
	path := decodeLsofName(name, false)
	if !strings.Contains(name, "^") {
		return path
	}
	if ino == 0 {
		return ""
	}
	for _, candidate := range []string{path, decodeLsofName(name, true)} {
		var st unix.Stat_t
		if candidate != "" && unix.Stat(candidate, &st) == nil &&
			uint64(uint32(st.Dev)) == dev && st.Ino == ino {
			return candidate
		}
	}
	return ""
}

// Decode once, preserving e.g. a literal backslash followed by 'n'.
// Hex escapes represent individual bytes, including bytes of UTF-8.
func decodeLsofName(s string, controls bool) string {
	var out strings.Builder
	out.Grow(len(s))
	for len(s) != 0 {
		switch {
		case controls && s[0] == '^' && len(s) > 1 && s[1] > '@' && s[1] <= '_':
			out.WriteByte(s[1] - '@')
			s = s[2:]
		case s[0] == '\\':
			if len(s) < 2 || !strings.ContainsRune("\\bfrntx", rune(s[1])) {
				return ""
			}
			r, _, rest, err := strconv.UnquoteChar(s, 0)
			if err != nil || r == 0 || r == '/' {
				return ""
			}
			out.WriteByte(byte(r))
			s = rest
		default:
			out.WriteByte(s[0])
			s = s[1:]
		}
	}
	return out.String()
}
