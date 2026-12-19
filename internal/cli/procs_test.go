// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"runtime"
	"testing"
)

// covers: SRV-PROCS-001
func TestCapProcs(t *testing.T) {
	was := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(was) })

	t.Setenv("GOMAXPROCS", "")
	runtime.GOMAXPROCS(serverProcs + 3)
	capProcs()
	if got := runtime.GOMAXPROCS(0); got != serverProcs {
		t.Errorf("with %d threads: GOMAXPROCS = %d after capProcs, want %d", serverProcs+3, got, serverProcs)
	}
	runtime.GOMAXPROCS(2)
	capProcs()
	if got := runtime.GOMAXPROCS(0); got != 2 {
		t.Errorf("with 2 threads: GOMAXPROCS = %d after capProcs, want 2 kept", got)
	}

	t.Setenv("GOMAXPROCS", "9")
	runtime.GOMAXPROCS(9)
	capProcs()
	if got := runtime.GOMAXPROCS(0); got != 9 {
		t.Errorf("GOMAXPROCS=9 in the environment: got %d, want 9 kept", got)
	}
}
