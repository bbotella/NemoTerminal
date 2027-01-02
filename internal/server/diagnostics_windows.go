// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func openFileLimit() (uint64, bool) { return 0, false }

var memoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func processStats() obj {
	self := windows.CurrentProcess()
	var start, end, kernel, user windows.Filetime
	var p obj
	if windows.GetProcessTimes(self, &start, &end, &kernel, &user) == nil {
		micros := func(t windows.Filetime) uint64 { return (uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime)) / 10 }
		p = o("cpu_user_us", micros(user), "cpu_system_us", micros(kernel))
	}
	var counters struct {
		Size, PageFaultCount       uint32
		PeakWorkingSet, WorkingSet uintptr
		Quotas                     [6]uintptr
	}
	counters.Size = uint32(unsafe.Sizeof(counters))
	if ok, _, _ := memoryInfo.Call(uintptr(self), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size)); ok != 0 {
		p = append(p, o("peak_rss_bytes", counters.PeakWorkingSet, "peak_memory_bytes", counters.PeakWorkingSet, "rss_bytes", counters.WorkingSet, "memory_bytes", counters.WorkingSet, "memory_kind", "rss")...)
	}
	return p
}
