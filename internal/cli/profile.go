// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"syscall"
)

// startProfiles starts a CPU profile into cpu and arranges a heap profile
// into mem, when they are named; the returned func ends the CPU profile
// and writes the heap profile. SIGUSR1 also writes the heap profile, at
// once, while the server still holds its data. These are
// hidden server run flags, for measuring the server (tools/bench).
func startProfiles(cpu, mem string) (func(), error) {
	var cf *os.File
	if cpu != "" {
		f, err := os.Create(cpu)
		if err != nil {
			return nil, fmt.Errorf("cpu profile: %w", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			return nil, fmt.Errorf("cpu profile: %w", err)
		}
		cf = f
	}
	writeHeap := func() {
		if f, err := os.Create(mem); err == nil {
			runtime.GC()
			_ = pprof.Lookup("heap").WriteTo(f, 0)
			f.Close()
		}
	}
	usr1 := make(chan os.Signal, 1)
	if mem != "" {
		signal.Notify(usr1, syscall.SIGUSR1)
		go func() {
			for range usr1 {
				writeHeap()
			}
		}()
	}
	return func() {
		signal.Stop(usr1)
		if cf != nil {
			pprof.StopCPUProfile()
			cf.Close()
		}
		if mem != "" {
			writeHeap()
		}
	}, nil
}
