// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package darwinproc wraps a few public process APIs from libSystem.
// No file provider, private framework or cgo build is needed.
package darwinproc

import (
	"fmt"
	"os"
	"unsafe"

	"github.com/ebitengine/purego"
)

func lookup(name string, dst any) error {
	p, e := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if e != nil {
		return e
	}
	purego.RegisterFunc(dst, p)
	return nil
}

// EnableDownloads lets programs in terminals read on-demand files even
// if the launcher's policy prevents materialization. Only server run
// calls this, before any terminals, including restored ones, are started.
func EnableDownloads() error {
	const on = 2 // IOPOL_MATERIALIZE_DATALESS_FILES_ON
	return materialize(on)
}

func materialize(value int32) error {
	const (
		dataless = 3 // IOPOL_TYPE_VFS_MATERIALIZE_DATALESS_FILES
		process  = 0 // IOPOL_SCOPE_PROCESS
	)
	var set func(int32, int32, int32) int32
	if e := lookup("setiopolicy_np", &set); e != nil {
		return e
	}
	if set(dataless, process, value) != 0 {
		return fmt.Errorf("setiopolicy_np rejected the materialization request")
	}
	return nil
}

// Stats are for this process only. Memory sizes are in bytes.
type Stats struct {
	Virtual, Resident uint64
	Threads           int32
	Footprint, Peak   uint64
}

// Fixed ABI layouts from sys/proc_info.h (proc_taskinfo) and
// sys/resource.h (rusage_info_v4). Omitted fields are padding of the
// corresponding width. The versioned rusage call takes no buffer size.
type taskInfo struct {
	Virtual, Resident uint64
	_                 [4]uint64
	_                 [9]int32
	Threads           int32
	_                 [2]int32
}

type usageInfoV4 struct {
	_         [16]byte
	_         [7]uint64
	Footprint uint64
	_         [20]uint64
	Peak      uint64
	_         [6]uint64
}

// Current omits measurements unavailable on an older operating system.
func Current() Stats {
	const (
		taskFlavor = 4 // PROC_PIDTASKINFO
		version    = 4 // RUSAGE_INFO_V4
	)
	pid := int32(os.Getpid())
	var st Stats
	var pidInfo func(int32, int32, uint64, *taskInfo, int32) int32
	if lookup("proc_pidinfo", &pidInfo) == nil {
		var v taskInfo
		size := int32(unsafe.Sizeof(v))
		if pidInfo(pid, taskFlavor, 0, &v, size) == size {
			st.Virtual, st.Resident, st.Threads = v.Virtual, v.Resident, v.Threads
		}
	}
	var usage func(int32, int32, *usageInfoV4) int32
	if lookup("proc_pid_rusage", &usage) == nil {
		var v usageInfoV4
		if usage(pid, version, &v) == 0 {
			st.Footprint, st.Peak = v.Footprint, v.Peak
		}
	}
	return st
}
