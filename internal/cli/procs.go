// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"runtime"
)

// serverProcs is how many threads at most run the server's Go code at
// once, unless GOMAXPROCS says otherwise. The server's work comes in
// small pieces: a request, a read from a terminal, a frame to a client.
// With a thread for every core, idle threads keep waking to look for
// such pieces and contend for the scheduler, which costs more CPU than
// the pieces themselves. Four threads served 16 busy clients a third
// faster, and 32 busy terminals with half the CPU, at the same speed.
const serverProcs = 4

// capProcs applies serverProcs, leaving a GOMAXPROCS from the
// environment alone.
func capProcs() {
	if os.Getenv("GOMAXPROCS") != "" {
		return
	}
	if runtime.GOMAXPROCS(0) > serverProcs {
		runtime.GOMAXPROCS(serverProcs)
	}
}
