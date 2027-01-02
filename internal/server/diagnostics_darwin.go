// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import "github.com/bbotella/NemoTerminal/internal/darwinproc"

func init() {
	nativeProcessStats = func(peak int64) obj {
		st := darwinproc.Current()
		var fields obj
		if st.Threads > 0 {
			fields = append(fields, kv{"threads", st.Threads})
		}
		if st.Resident > 0 {
			fields = append(fields, o("rss_bytes", st.Resident, "virtual_bytes", st.Virtual)...)
		}
		switch {
		case st.Footprint > 0:
			fields = append(fields, o("memory_bytes", st.Footprint, "memory_kind", "phys_footprint", "peak_memory_bytes", st.Peak)...)
		case st.Resident > 0:
			fields = append(fields, o("memory_bytes", st.Resident, "memory_kind", "rss", "peak_memory_bytes", peak)...)
		}
		return fields
	}
}
