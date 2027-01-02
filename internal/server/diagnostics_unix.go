// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func openFileLimit() (uint64, bool) {
	var lim syscall.Rlimit
	err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim)
	return uint64(lim.Cur), err == nil
}
func processStats() obj {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return nil
	}
	peak := u.Maxrss
	if runtime.GOOS != "darwin" {
		peak *= 1024
	}
	p := o("cpu_user_us", u.Utime.Nano()/1000, "cpu_system_us", u.Stime.Nano()/1000, "peak_rss_bytes", peak)
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
		if tasks, e := os.ReadDir("/proc/self/task"); e == nil {
			p = append(p, kv{"threads", len(tasks)})
		}
		if data, err := os.ReadFile("/proc/self/statm"); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) > 1 {
				v, _ := strconv.ParseUint(fields[0], 10, 64)
				r, _ := strconv.ParseUint(fields[1], 10, 64)
				pg := uint64(os.Getpagesize())
				p = append(p, o("virtual_bytes", v*pg, "rss_bytes", r*pg, "memory_bytes", r*pg, "memory_kind", "rss")...)
			}
		}
	}
	if files, err := os.ReadDir(dir); err == nil {
		p = append(p, kv{"open_files", max(0, len(files)-1)})
	}
	if nativeProcessStats != nil {
		p = append(p, nativeProcessStats(peak)...)
	} else {
		p = append(p, kv{"peak_memory_bytes", peak})
	}
	return p
}

var nativeProcessStats func(int64) obj
